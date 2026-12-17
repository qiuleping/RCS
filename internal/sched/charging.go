package sched

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// charging 三段阈值充电策略：低电量空闲车触发充电命令并建立会话。
func (s *Scheduler) charging(ctx context.Context, rt *mapRuntime, now time.Time) {
	s.mu.Lock()
	// 完成已到期的充电会话
	for vid, cs := range rt.Charging {
		if now.Before(cs.Until) {
			continue
		}
		if rv, ok := rt.Vehicles[vid]; ok {
			rv.Status = "idle"
			rv.Battery = cs.Target
			rv.IdleSince = now
		}
		delete(rt.Charging, vid)
		go s.finishCharging(context.Background(), vid, cs, rt.Graph.MapID)
	}
	// 低电量触发
	triggered := 0
	chargers := make([]algo.ChargerView, 0, len(rt.Chargers))
	for _, ch := range rt.Chargers {
		if ch.State == "idle" {
			chargers = append(chargers, algo.ChargerView{ResourceID: ch.ID, Code: ch.Code, State: ch.State,
				ChargeType: "fast", FloorID: ch.FloorID, QueueLen: 0, EtaFromVehicleSec: 20, PowerKW: 60,
				Station: stationRef(rt.Graph, ch.StationID, ch.FloorID, ch.AreaID, 0, 0)})
		}
	}
	for vid, rv := range rt.Vehicles {
		if triggered >= 3 || len(chargers) == 0 {
			break
		}
		if rv.Status != "idle" || rv.TaskID != "" || rv.Battery >= 20 {
			continue
		}
		in := &algo.ChargingInput{Meta: algo.SnapshotMeta{MapID: rt.Graph.MapID, MapVersion: rt.Version, Now: now},
			Vehicle: algo.ChargingVehicle{VehicleID: vid, TypeCode: rv.TypeCode, Status: rv.Status, Battery: rv.Battery,
				Position: stationRef(rt.Graph, rv.Pos.StationID, rv.Pos.FloorID, rv.Pos.AreaID, rv.Pos.X, rv.Pos.Y), IdleSince: rv.IdleSince},
			Thresholds: algo.ChargeThresholds{Force: 20, Opportunity: 60, Safe: 15, Target: 95},
			Chargers:   chargers,
			Policy:     algo.ChargePolicy{OpportunityEnabled: true, MaxQueueLen: 3, PreferType: "any", ReserveBattery: 5},
			Context:    algo.ChargeContext{PendingTasksForVehicle: 0, PendingTasksInArea: 0, GlobalIdleVehicles: 1, Now: now}}
		out, err := s.Host.InvokeCharging(ctx, s.PluginCharging, in)
		if err != nil || out == nil || out.Action != "charge_now" || out.ChargerID == "" {
			continue
		}
		rv.Status = "charging"
		rt.Charging[vid] = &chargeState{ChargerID: out.ChargerID, Until: now.Add(25 * time.Second), Target: out.TargetSOC}
		triggered++
		s.sendChargeCommand(ctx, rt.Graph.MapID, vid, rv.Code, out.ChargerID, out.TargetSOC)
		go s.startCharging(context.Background(), vid, out.ChargerID, out.TargetSOC, rt.Graph.MapID)
	}
	s.mu.Unlock()
}

func (s *Scheduler) sendChargeCommand(ctx context.Context, mapID, vehicleID, code, chargerID string, target int) {
	ev := map[string]any{"eventId": "evt-" + time.Now().Format("150405.000000"), "type": "vehicle.charge", "version": 1,
		"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
		"payload": map[string]any{"vehicleId": vehicleID, "vehicleCode": code, "chargerId": chargerID, "targetSoc": target}}
	raw, _ := jsonMarshal(ev)
	_ = s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", mapID), MaxLen: 10000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.charge"}}).Err()
}

func (s *Scheduler) startCharging(ctx context.Context, vehicleID, chargerID string, target int, mapID string) {
	var chargerCode string
	_ = s.Store.PG.QueryRow(ctx, `SELECT code FROM rcs.resource WHERE id=$1`, chargerID).Scan(&chargerCode)
	var sessionID string
	_ = s.Store.PG.QueryRow(ctx, `INSERT INTO rcs.charging_session (vehicle_id,charger_id,trigger,start_soc,status)
		VALUES ($1,$2,'force',NULL,'charging') RETURNING id::text`, vehicleID, chargerID).Scan(&sessionID)
	if sessionID != "" {
		_, _ = s.Store.PG.Exec(ctx, `INSERT INTO rcs.resource_occupancy (resource_id,task_id,holder_type,holder_id,state,lease_expires_at)
			VALUES ($1,NULL,'vehicle',$2,'occupied',now()+interval '5 minutes')
			ON CONFLICT (resource_id) WHERE released_at IS NULL DO NOTHING`, chargerID, vehicleID)
	}
	s.mu.Lock()
	for _, cs := range s.maps[mapID].Charging {
		if cs.ChargerID == chargerID && cs.SessionID == "" {
			cs.SessionID = sessionID
		}
	}
	s.mu.Unlock()
	_ = s.Store.SetVehicleStatus(ctx, vehicleID, "charging", "", 0, nil)
}

func (s *Scheduler) finishCharging(ctx context.Context, vehicleID string, cs *chargeState, mapID string) {
	if cs.SessionID != "" {
		_, _ = s.Store.PG.Exec(ctx, `UPDATE rcs.charging_session SET status='done', end_soc=$2, ended_at=now(), end_reason='达到目标电量' WHERE id=$1`, cs.SessionID, cs.Target)
		_, _ = s.Store.PG.Exec(ctx, `UPDATE rcs.resource_occupancy SET released_at=now(), release_reason='充电完成' WHERE resource_id=$1 AND released_at IS NULL`, cs.ChargerID)
	}
	_ = s.Store.SetVehicleStatus(ctx, vehicleID, "idle", "", cs.Target, nil)
}
