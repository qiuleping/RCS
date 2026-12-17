package sched

import (
	"context"
	"encoding/json"
	"time"

	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
	"github.com/redis/go-redis/v9"
)

type envelope struct {
	EventID string         `json:"eventId"`
	Type    string         `json:"type"`
	MapID   string         `json:"mapId"`
	Payload map[string]any `json:"payload"`
}

func (s *Scheduler) consumeTelemetry(ctx context.Context) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.maps))
	for id := range s.maps {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		go s.consumeMap(ctx, id)
	}
	<-ctx.Done()
}

func (s *Scheduler) consumeMap(ctx context.Context, mapID string) {
	key := rdb.StreamKey(s.Cfg.Env, "ev:vehicle", mapID)
	_ = s.RDB.XGroupCreateMkStream(ctx, key, "sched", "0").Err()
	for {
		res, err := s.RDB.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "sched", Consumer: s.Leader,
			Streams: []string{key, ">"}, Count: 200, Block: time.Second}).Result()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if err == redis.Nil {
				continue
			}
			s.Logger.Warn("读取车辆遥测失败", "mapId", mapID, "err", err)
			time.Sleep(time.Second)
			continue
		}
		for _, stream := range res {
			for _, msg := range stream.Messages {
				if raw, ok := msg.Values["event"].(string); ok {
					s.handleTelemetry(ctx, mapID, raw)
				}
				_ = s.RDB.XAck(ctx, key, "sched", msg.ID).Err()
			}
		}
	}
}

func (s *Scheduler) handleTelemetry(ctx context.Context, mapID, raw string) {
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return
	}
	switch env.Type {
	case "vehicle.telemetry":
		var p struct {
			VehicleID string         `json:"vehicleId"`
			Status    string         `json:"status"`
			Battery   int            `json:"battery"`
			Position  store.Position `json:"position"`
			X         float64        `json:"x"`
			Y         float64        `json:"y"`
			Yaw       float64        `json:"yaw"`
			FloorID   int            `json:"floorId"`
			AreaID    string         `json:"areaId"`
			StationID string         `json:"stationId"`
		}
		if err := json.Unmarshal(mustJSON(env.Payload), &p); err != nil {
			return
		}
		pos := p.Position
		// 兼容拍平载荷（6.3）与旧嵌套载荷。
		if p.StationID != "" || p.X != 0 || p.Y != 0 || p.FloorID != 0 {
			pos = store.Position{X: p.X, Y: p.Y, Yaw: p.Yaw, FloorID: p.FloorID, AreaID: p.AreaID, StationID: p.StationID}
		}
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt == nil {
			s.mu.Unlock()
			return
		}
		if rv, ok := rt.Vehicles[p.VehicleID]; ok {
			rv.LastSeen = time.Now()
			if pos.X != 0 || pos.Y != 0 || pos.StationID != "" {
				rv.Pos = pos
			}
			if p.Battery > 0 {
				rv.Battery = p.Battery
			}
			if p.Status != "" && rv.Status != "charging" {
				rv.Status = p.Status
			}
		}
		s.mu.Unlock()

	case "vehicle.arrived":
		taskID := strValue(env.Payload, "taskId")
		vid := strValue(env.Payload, "vehicleId")
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt != nil {
			if t, ok := rt.Tasks[taskID]; ok {
				t.ArrivedAt = time.Now()
			}
			if rv, ok := rt.Vehicles[vid]; ok {
				rv.Pos.StationID = strValue(env.Payload, "station")
				if f := intValue(env.Payload, "layer"); f > 0 {
					rv.Pos.FloorID = f
				}
			}
		}
		s.mu.Unlock()

	case "vehicle.command":
		vid := strValue(env.Payload, "vehicleId")
		command := strValue(env.Payload, "command")
		now := time.Now()
		var cancelTaskID string
		var failList []*runtimeTask
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt != nil {
			if rv, ok := rt.Vehicles[vid]; ok {
				switch command {
				case "pause", "manual":
					rv.Status = "manual"
				case "resume", "go_home":
					rv.Status = "work"
				case "stop", "clear_fault", "to_standby", "auto":
					rv.Status = "idle"
					rv.IdleSince = now
				case "to_charge", "charge":
					rv.Status = "charging"
				case "cancel_task":
					cancelTaskID = rv.TaskID
				}
			}
			if cancelTaskID != "" {
				if t, ok := rt.Tasks[cancelTaskID]; ok {
					failList = append(failList, t)
				}
			}
		}
		s.mu.Unlock()
		for _, t := range failList {
			if rt != nil {
				s.failTask(ctx, rt, t, "车辆指令取消任务")
			}
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func strValue(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func intValue(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}
