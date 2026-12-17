package vgw

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
	"github.com/redis/go-redis/v9"
)

func streamKey(env, kind, mapID string) string { return rdb.StreamKey(env, kind, mapID) }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func mathHypot(x, y float64) float64 { return math.Sqrt(x*x + y*y) }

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
	vid, _ := env.Payload["vehicleId"].(string)
	commandID := str(env.Payload, "commandId")
	command := str(env.Payload, "command")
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
	state, errMsg := "acked", ""
	switch env.Type {
	case "vehicle.order":
		v.TaskID = str(env.Payload, "taskId")
		v.Seq = intNum(env.Payload["seq"])
		v.Target = str(env.Payload, "targetStation")
		v.Order = nil
		v.Arrived = false
		if v.Status != "charging" {
			v.Status = "work"
		}
	case "vehicle.charge":
		v.Status = "charging"
		v.ChargeTo = intNum(env.Payload["targetSoc"])
		v.Target = ""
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
		if err := applyControl(v, command); err != nil {
			state, errMsg = "failed", err.Error()
		}
	}
	g.mu.Unlock()
	if env.Type != "vehicle.control" {
		return
	}
	// 三态落库（issued 由 API 写入，此处补 acked/failed）并推送 vehicle.command。
	if err := g.Store.SetVehicleCommandState(ctx, commandID, state, errMsg); err != nil {
		g.Logger.Warn("车辆指令状态落库失败", "commandId", commandID, "err", err)
	}
	g.publishCommandEvent(ctx, mapID, vid, commandID, command, state, errMsg)
}

// applyControl 执行车辆控制指令（api-contract 4.2.5 七种动作）。
func applyControl(v *simVehicle, command string) error {
	switch command {
	case "pause":
		v.Status = "manual"
	case "resume":
		v.Status = "work"
	case "stop", "to_standby":
		v.Status = "idle"
		v.Target = ""
		v.TaskID = ""
		v.Order = nil
	case "cancel_task":
		v.Target = ""
		v.TaskID = ""
		v.Status = "work"
	case "go_home":
		v.Status = "transition"
	case "clear_fault":
		v.Status = "idle"
	case "charge", "to_charge":
		v.Status = "charging"
		v.Target = ""
		v.ChargeTo = 100
	case "manual":
		v.Status = "manual"
		v.Target = ""
	case "auto":
		v.Status = "idle"
		v.Target = ""
	default:
		return fmt.Errorf("不支持的车辆指令: %s", command)
	}
	return nil
}

// publishCommandEvent 推送指令三态（vehicle.command → WS topic vehicle.command）。
func (g *Gateway) publishCommandEvent(ctx context.Context, mapID, vehicleID, commandID, command, state, errMsg string) {
	ev := map[string]any{"eventId": "evt-" + time.Now().Format("150405.000000") + "-" + randomSuffix(),
		"type": "vehicle.command", "version": 1, "occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
		"payload": map[string]any{"commandId": commandID, "vehicleId": vehicleID, "command": command,
			"state": state, "error": errMsg}}
	raw, _ := jsonMarshal(ev)
	if err := g.RDB.XAdd(ctx, &redis.XAddArgs{Stream: streamKey(g.Cfg.Env, "ev:vehicle", mapID), MaxLen: 50000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.command"}}).Err(); err != nil {
		g.Logger.Warn("指令状态事件推送失败", "commandId", commandID, "err", err)
	}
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
