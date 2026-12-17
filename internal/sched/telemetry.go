package sched

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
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
		}
		if err := json.Unmarshal(mustJSON(env.Payload), &p); err != nil {
			return
		}
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt == nil {
			s.mu.Unlock()
			return
		}
		if rv, ok := rt.Vehicles[p.VehicleID]; ok {
			rv.LastSeen = time.Now()
			if p.Position.X != 0 || p.Position.Y != 0 || p.Position.StationID != "" {
				rv.Pos = p.Position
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

	case "vehicle.node_reached":
		// 分段执行回执：逐节点推进车辆位置；到达换层厅位时自动启动乘梯流程（FLR-002）。
		vid := strValue(env.Payload, "vehicleId")
		taskID := strValue(env.Payload, "taskId")
		station := strValue(env.Payload, "station")
		layer := intValue(env.Payload, "layer")
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt != nil {
			if rv, ok := rt.Vehicles[vid]; ok && station != "" {
				if st, ok := rt.Graph.Station(station); ok {
					rv.Pos.X, rv.Pos.Y, rv.Pos.Yaw = st.X, st.Y, st.Yaw
					rv.Pos.StationID, rv.Pos.FloorID, rv.Pos.AreaID = st.StationID, st.FloorID, st.AreaID
				} else if layer > 0 {
					rv.Pos.StationID, rv.Pos.FloorID = station, layer
				}
			}
		}
		s.mu.Unlock()
		if rt != nil && taskID != "" {
			s.maybeStartElevator(ctx, rt, taskID, vid, station)
		}

	case "elevator.phase":
		s.handleElevatorPhase(ctx, mapID, env.Payload)

	case "order.ack":
		orderID := strValue(env.Payload, "orderId")
		state := strValue(env.Payload, "state")
		if orderID != "" && state != "" {
			s.Store.UpdateVehicleOrderState(ctx, orderID, state, "")
		}

	case "vehicle.command":
		commandID := strValue(env.Payload, "commandId")
		vid := strValue(env.Payload, "vehicleId")
		command := strValue(env.Payload, "command")
		state := strValue(env.Payload, "state")
		if state == "" {
			state = "acked"
		}
		now := time.Now()
		_, _ = s.Store.PG.Exec(ctx, `UPDATE rcs.vehicle_command SET state=$2, finished_at=$3,
			error=NULLIF($4,'') WHERE id=$5`, vid, state, now, strValue(env.Payload, "error"), commandID)
		var cancelTaskID string
		var failList []*runtimeTask
		s.mu.Lock()
		rt := s.maps[mapID]
		if rt != nil {
			if rv, ok := rt.Vehicles[vid]; ok {
				switch command {
				case "pause":
					rv.Status = "manual"
				case "resume", "go_home":
					rv.Status = "work"
				case "stop", "clear_fault":
					rv.Status = "idle"
					rv.IdleSince = now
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
