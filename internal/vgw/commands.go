package vgw

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

func streamKey(env, kind, mapID string) string { return rdb.StreamKey(env, kind, mapID) }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func mathHypot(x, y float64) float64 { return math.Sqrt(x*x + y*y) }

func timePtr(t time.Time) *time.Time { return &t }

func nearestStation(g *space.Graph, pos store.Position) string {
	best := ""
	bestD := 1e18
	for i := range g.Stations {
		st := &g.Stations[i]
		if st.FloorID != pos.FloorID {
			continue
		}
		d := (st.X-pos.X)*(st.X-pos.X) + (st.Y-pos.Y)*(st.Y-pos.Y)
		if d < bestD {
			bestD, best = d, st.StationID
		}
	}
	return best
}

func randomInt(n int) int {
	if n <= 0 {
		return 0
	}
	return rand.Intn(n)
}

func randomSuffix() string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 6)
	for i := range b {
		b[i] = letters[rand.Intn(len(letters))]
	}
	return string(b)
}

type cmdEnvelope struct {
	EventID string         `json:"eventId"`
	Type    string         `json:"type"`
	MapID   string         `json:"mapId"`
	Payload map[string]any `json:"payload"`
}

func (g *Gateway) consume(ctx context.Context, mapID string) {
	key := streamKey(g.Cfg.Env, "cmd:vehicle", mapID)
	_ = g.RDB.XGroupCreateMkStream(ctx, key, "vgw", "0").Err()
	for {
		res, err := g.RDB.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "vgw", Consumer: g.Cfg.VGWMode + "-vgw",
			Streams: []string{key, ">"}, Count: 200, Block: time.Second}).Result()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if err == redis.Nil {
				continue
			}
			time.Sleep(time.Second)
			continue
		}
		for _, stream := range res {
			for _, msg := range stream.Messages {
				if raw, ok := msg.Values["event"].(string); ok {
					g.handleCommand(ctx, mapID, raw)
				}
				_ = g.RDB.XAck(ctx, key, "vgw", msg.ID).Err()
			}
		}
	}
}

func (g *Gateway) handleCommand(ctx context.Context, mapID, raw string) {
	var env cmdEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return
	}
	if env.Type == "vehicle.elevator" {
		g.handleElevatorCommand(ctx, mapID, env.Payload)
		return
	}
	if g.VDA != nil {
		g.VDA.routeVDACommand(ctx, mapID, env)
		return
	}
	vid, _ := env.Payload["vehicleId"].(string)
	g.mu.Lock()
	sim := g.maps[mapID]
	if sim == nil {
		g.mu.Unlock()
		return
	}
	v := sim.Vehicles[vid]
	if v == nil {
		g.mu.Unlock()
		return
	}
	ack := func(command, state, errMsg string) {
		ev := map[string]any{"eventId": "evt-" + randomSuffix(), "type": "vehicle.command", "version": 1,
			"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"commandId": str(env.Payload, "commandId"), "vehicleId": vid, "command": command,
				"state": state, "error": errMsg}}
		raw, _ := jsonMarshal(ev)
		_ = g.RDB.XAdd(ctx, &redis.XAddArgs{Stream: streamKey(g.Cfg.Env, "ev:vehicle", mapID), MaxLen: 50000, Approx: true,
			Values: map[string]any{"event": string(raw), "type": "vehicle.command"}}).Err()
	}
	switch env.Type {
	case "vehicle.order":
		v.TaskID = str(env.Payload, "taskId")
		v.Seq = intNum(env.Payload["seq"])
		v.Order = nil
		v.Route = nil
		v.RouteIdx = 0
		v.InElevator = false
		if raw, ok := env.Payload["stations"]; ok {
			b, _ := json.Marshal(raw)
			var stations []string
			if err := json.Unmarshal(b, &stations); err == nil && len(stations) > 0 {
				v.Route = stations
			}
		}
		if len(v.Route) == 0 {
			if target := str(env.Payload, "targetStation"); target != "" {
				v.Route = []string{target}
			}
		}
		if len(v.Route) > 0 {
			v.Target = v.Route[0]
		}
		v.Arrived = false
		if v.Status != "charging" {
			v.Status = "work"
		}
	case "vehicle.charge":
		v.Status = "charging"
		v.ChargeTo = intNum(env.Payload["targetSoc"])
		v.Target = ""
	case "vehicle.charge_stop":
		v.Status = "idle"
		v.ChargeTo = 0
		v.Target = ""
		v.TaskID = ""
	case "vehicle.status":
		st := str(env.Payload, "status")
		if st != "" {
			v.Status = st
			if st == "idle" {
				v.TaskID = ""
				v.Target = ""
			}
		}
	case "vehicle.control":
		command := str(env.Payload, "command")
		switch command {
		case "pause":
			v.Status = "manual"
		case "resume", "auto":
			if v.TaskID != "" {
				v.Status = "work"
			} else {
				v.Status = "idle"
			}
		case "cancel_task":
			v.Target = ""
			v.TaskID = ""
			v.Status = "idle"
		case "to_standby":
			v.Target = ""
			v.TaskID = ""
			v.Status = "idle"
		case "to_charge":
			v.Status = "charging"
			v.ChargeTo = 95
			if params, ok := env.Payload["params"].(map[string]any); ok {
				if target := intNum(params["targetSoc"]); target > 0 {
					v.ChargeTo = target
				}
			}
		case "manual":
			v.Status = "manual"
		}
		ack(command, "acked", "")
	}
	g.mu.Unlock()
}

func str(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func intNum(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}
