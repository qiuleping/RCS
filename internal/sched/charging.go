package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// charging 三段阈值充电策略 + 充电桩分配/排队（CHG-001/CHG-002）。
// 计费与结算不在 v1.0 范围（scope-baseline 2.2），仅记录充电量 energy_kwh 供分配记录查询。
func (s *Scheduler) charging(ctx context.Context, rt *mapRuntime, now time.Time) {
	cfg := s.runtimeConfig()
	force, opportunity, safe, target := cfgInt(cfg, "charge.forceThreshold", 20), cfgInt(cfg, "charge.opportunityThreshold", 60),
		cfgInt(cfg, "charge.safeThreshold", 15), cfgInt(cfg, "charge.targetSOC", 95)

	s.mu.Lock()
	// 1. 结束到期待办：达到目标电量或车辆已离线/故障
	finish := make([]*chargeState, 0)
	for vid, cs := range rt.Charging {
		rv := rt.Vehicles[vid]
		offline := rv == nil || rv.Status == "offline" || rv.Status == "error"
		if cs.Queued {
			continue
		}
		if offline || now.After(cs.Until) {
			finish = append(finish, cs)
			delete(rt.Charging, vid)
		}
	}
	s.mu.Unlock()
	for _, cs := range finish {
		status, reason := "done", "达到目标电量"
		if rv := rt.Vehicles[cs.VehicleID]; rv == nil || rv.Status == "offline" {
			status, reason = "interrupted", "车辆离线"
		}
		s.finishCharging(ctx, rt, cs, status, reason)
	}

	// 2. 可用桩（未被 rt.Charging 占用且 resource 状态可用）
	busy := map[string]bool{}
	s.mu.Lock()
	for _, cs := range rt.Charging {
		busy[cs.ChargerID] = true
	}
	s.mu.Unlock()
	chargers := make([]algo.ChargerView, 0, len(rt.Chargers))
	for _, ch := range rt.Chargers {
		state := ch.State
		if busy[ch.ID] {
			state = "occupied"
		}
		if state == "disabled" || state == "offline" || state == "fault" {
			chargers = append(chargers, algo.ChargerView{ResourceID: ch.ID, Code: ch.Code, State: state,
				ChargeType: "fast", FloorID: ch.FloorID, PowerKW: 60, Station: stationRef(rt.Graph, ch.StationID, ch.FloorID, ch.AreaID, 0, 0)})
			continue
		}
		chargers = append(chargers, algo.ChargerView{ResourceID: ch.ID, Code: ch.Code, State: state,
			ChargeType: "fast", FloorID: ch.FloorID, QueueLen: countQueue(rt, ch.ID), EtaFromVehicleSec: 20, PowerKW: 60,
			Station: stationRef(rt.Graph, ch.StationID, ch.FloorID, ch.AreaID, 0, 0)})
	}
	if len(chargers) == 0 {
		return
	}

	// 3. 逐车决策
	s.mu.Lock()
	type candidate struct {
		vid string
		rv  *runtimeVehicle
	}
	var list []candidate
	for vid, rv := range rt.Vehicles {
		if rv.TaskID != "" || rv.Status == "offline" || rv.Status == "error" || rv.Status == "manual" {
			continue
		}
		if _, ok := rt.Charging[vid]; ok {
			continue
		}
		if rv.Battery <= 0 {
			continue
		}
		// 空闲车：低于机会阈值才考虑充电；强制阈值以下无条件
		if rv.Status != "idle" && rv.Status != "charging" {
			continue
		}
		if rv.Battery >= opportunity {
			continue
		}
		list = append(list, candidate{vid, rv})
	}
	s.mu.Unlock()
	if len(list) == 0 {
		return
	}
	for _, c := range list {
		rs := make([]algo.ChargerView, len(chargers))
		copy(rs, chargers)
		in := &algo.ChargingInput{Meta: algo.SnapshotMeta{MapID: rt.Graph.MapID, MapVersion: rt.Version, Now: now},
			Vehicle: algo.ChargingVehicle{VehicleID: c.vid, TypeCode: c.rv.TypeCode, Status: "idle", Battery: c.rv.Battery,
				Position: stationRef(rt.Graph, c.rv.Pos.StationID, c.rv.Pos.FloorID, c.rv.Pos.AreaID, c.rv.Pos.X, c.rv.Pos.Y),
				IdleSince: c.rv.IdleSince},
			Thresholds: algo.ChargeThresholds{Force: force, Opportunity: opportunity, Safe: safe, Target: target},
			Chargers:   rs,
			Policy: algo.ChargePolicy{NoChargerBehavior: "queue", OpportunityEnabled: true, AllowInterrupt: true,
				MaxQueueLen: 5, PreferType: "any", ReserveBattery: 5},
			Context: algo.ChargeContext{GlobalIdleVehicles: len(list), Now: now}}
		out, err := s.Host.InvokeCharging(ctx, s.PluginCharging, in)
		if err != nil || out == nil {
			continue
		}
		trigger := "opportunity"
		if c.rv.Battery <= force {
			trigger = "force"
		}
		switch out.Action {
		case "charge_now":
			cs := &chargeState{VehicleID: c.vid, ChargerID: out.ChargerID, Target: out.TargetSOC, Trigger: trigger,
				Interruptible: trigger == "opportunity" && c.rv.Battery >= safe, StartedAt: now,
				Until: now.Add(chargingDuration(c.rv.Battery, out.TargetSOC))}
			s.mu.Lock()
			c.rv.Status = "charging"
			rt.Charging[c.vid] = cs
			s.mu.Unlock()
			s.startCharging(ctx, rt, cs)
			s.sendChargeCommand(ctx, rt.Graph.MapID, c.vid, c.rv.Code, out.ChargerID, out.TargetSOC)
		case "queue":
			cs := &chargeState{VehicleID: c.vid, ChargerID: out.ChargerID, Target: out.TargetSOC, Trigger: trigger,
				Queued: true, RequestedAt: now}
			s.mu.Lock()
			if _, exists := rt.Charging[c.vid]; !exists {
				rt.Charging[c.vid] = cs
				rt.ChargeQueue = append(rt.ChargeQueue, cs)
				if c.rv.Status == "idle" {
					c.rv.Status = "idle"
				}
			}
			s.mu.Unlock()
		}
	}

	// 4. 桩释放后晋升排队会话
	s.mu.Lock()
	available := map[string]bool{}
	for _, ch := range rt.Chargers {
		if !busy[ch.ID] && ch.State != "disabled" && ch.State != "offline" && ch.State != "fault" {
			available[ch.ID] = true
		}
	}
	var promote []*chargeState
	for _, q := range rt.ChargeQueue {
		if q.Queued && available[q.ChargerID] {
			available[q.ChargerID] = false
			q.Queued = false
			q.StartedAt = now
			rv := rt.Vehicles[q.VehicleID]
			if rv != nil {
				q.Until = now.Add(chargingDuration(rv.Battery, q.Target))
				rv.Status = "charging"
			}
			promote = append(promote, q)
		}
	}
	if len(promote) > 0 {
		left := rt.ChargeQueue[:0]
		for _, q := range rt.ChargeQueue {
			if !q.Queued {
				continue
			}
			left = append(left, q)
		}
		rt.ChargeQueue = left
	}
	s.mu.Unlock()
	for _, q := range promote {
		s.startCharging(ctx, rt, q)
		rv := rt.Vehicles[q.VehicleID]
		if rv != nil {
			s.sendChargeCommand(ctx, rt.Graph.MapID, q.VehicleID, rv.Code, q.ChargerID, q.Target)
		}
	}
}

func countQueue(rt *mapRuntime, chargerID string) int {
	n := 0
	for _, q := range rt.ChargeQueue {
		if q.ChargerID == chargerID && q.Queued {
			n++
		}
	}
	return n
}

func chargingDuration(soc, target int) time.Duration {
	delta := target - soc
	if delta <= 0 {
		return 0
	}
	return time.Duration(delta) * 700 * time.Millisecond
}

// startCharging 建立充电会话并占桩（同桩唯一约束保证不双占，CH-7）。
func (s *Scheduler) startCharging(ctx context.Context, rt *mapRuntime, cs *chargeState) {
	var batteryKWh float64
	for _, ch := range rt.Chargers {
		if ch.ID == cs.ChargerID {
			if v, ok := toFloat(ch.Attrs["batteryKWh"]); ok {
				batteryKWh = v
			}
			break
		}
	}
	if batteryKWh <= 0 {
		batteryKWh = 12
	}
	cs.BatteryKWh = batteryKWh
	sessionID, err := s.Store.CreateChargingSession(ctx, cs.VehicleID, cs.ChargerID, "", cs.Trigger, cs.Target, "charging")
	if err != nil {
		s.Logger.Warn("建立充电会话失败", "vehicleId", cs.VehicleID, "err", err)
		return
	}
	cs.SessionID = sessionID
	_ = s.Store.StartChargingSession(ctx, sessionID, cs.ChargerID, cs.VehicleID)
	_, _ = s.Store.PG.Exec(ctx, `UPDATE rcs.resource SET state='occupied', updated_at=now() WHERE id=$1`, cs.ChargerID)
	_ = s.Store.SetVehicleStatus(ctx, cs.VehicleID, "charging", "", 0, nil)
}

func (s *Scheduler) sendChargeCommand(ctx context.Context, mapID, vehicleID, code, chargerID string, target int) {
	ev := map[string]any{"eventId": "evt-" + time.Now().Format("150405.000000"), "type": "vehicle.charge", "version": 1,
		"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
		"payload": map[string]any{"vehicleId": vehicleID, "vehicleCode": code, "chargerId": chargerID, "targetSoc": target}}
	raw, _ := jsonMarshal(ev)
	_ = s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", mapID), MaxLen: 10000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.charge"}}).Err()
}

// finishCharging 结束会话：记录结束电量/充电量与原因，释放桩与占用（RES-007）。
func (s *Scheduler) finishCharging(ctx context.Context, rt *mapRuntime, cs *chargeState, status, reason string) {
	endSOC := cs.Target
	if rv := rt.Vehicles[cs.VehicleID]; rv != nil {
		if rv.Battery > 0 && rv.Battery < endSOC {
			endSOC = rv.Battery
		}
		rv.Status = "idle"
		rv.IdleSince = time.Now()
	}
	if cs.SessionID != "" {
		_ = s.Store.FinishChargingSession(ctx, cs.SessionID, endSOC, status, reason, cs.BatteryKWh)
	}
	_, _ = s.Store.PG.Exec(ctx, `UPDATE rcs.resource SET state='idle', updated_at=now() WHERE id=$1 AND state='occupied'`, cs.ChargerID)
	_ = s.Store.SetVehicleStatus(ctx, cs.VehicleID, "idle", "", endSOC, nil)
	s.sendChargeStop(ctx, rt.Graph.MapID, cs.VehicleID)
	s.Logger.Info("充电会话结束", "vehicleId", cs.VehicleID, "sessionId", cs.SessionID, "status", status, "soc", endSOC)
}

func (s *Scheduler) sendChargeStop(ctx context.Context, mapID, vehicleID string) {
	ev := map[string]any{"eventId": "evt-" + time.Now().Format("150405.000000"), "type": "vehicle.charge_stop", "version": 1,
		"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID, "payload": map[string]any{"vehicleId": vehicleID}}
	raw, _ := jsonMarshal(ev)
	_ = s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", mapID), MaxLen: 10000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.charge_stop"}}).Err()
}

// interruptCharging 机会充电被任务打断（CHG-001 判据 2）。
func (s *Scheduler) interruptCharging(ctx context.Context, rt *mapRuntime, vehicleID string) bool {
	s.mu.Lock()
	cs := rt.Charging[vehicleID]
	if cs == nil || cs.Queued || !cs.Interruptible {
		s.mu.Unlock()
		return false
	}
	delete(rt.Charging, vehicleID)
	rv := rt.Vehicles[vehicleID]
	if rv != nil {
		rv.Status = "idle"
	}
	s.mu.Unlock()
	s.finishCharging(ctx, rt, cs, "interrupted", "任务到来，中断机会充电")
	return true
}

// restoreCharging 重启后按 PG 会话重建充电世界态（NFR-007）。
func (s *Scheduler) restoreCharging(ctx context.Context, rt *mapRuntime) {
	sessions, err := s.Store.ActiveChargingSessions(ctx, rt.Graph.MapID)
	if err != nil {
		return
	}
	now := time.Now()
	for _, sess := range sessions {
		cs := &chargeState{SessionID: sess.ID, ChargerID: sess.ChargerID, VehicleID: sess.VehicleID,
			Target: 95, Trigger: sess.Trigger, Queued: sess.Status == "queued", StartedAt: now,
			Until: now.Add(60 * time.Second), Interruptible: sess.Trigger == "opportunity"}
		if cs.Queued || sess.Status == "queued" {
			rt.ChargeQueue = append(rt.ChargeQueue, cs)
		}
		rt.Charging[sess.VehicleID] = cs
		if rv := rt.Vehicles[sess.VehicleID]; rv != nil && sess.Status == "charging" {
			rv.Status = "charging"
		}
	}
}

func (s *Scheduler) runtimeConfig() map[string]any {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if s.runtimeCfg == nil {
		return map[string]any{}
	}
	return s.runtimeCfg
}

func (s *Scheduler) reloadConfig(ctx context.Context) {
	cfg, err := s.Store.LoadConfig(ctx)
	if err != nil {
		return
	}
	s.cfgMu.Lock()
	s.runtimeCfg = cfg
	s.cfgMu.Unlock()
}

func cfgInt(cfg map[string]any, key string, def int) int {
	if v, ok := cfg[key]; ok {
		if f, ok := toFloat(v); ok {
			return int(f)
		}
	}
	return def
}

var _ = fmt.Sprintf
