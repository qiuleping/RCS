package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// 跨层自动乘梯七阶段（FLR-002）：call → door_open → enter_done → door_close → arrive → door_open_exit → exit_done。
var elevatorPhases = []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"}

var elevatorPhaseTimeout = map[string]time.Duration{
	"call":           30 * time.Second,
	"door_open":      20 * time.Second,
	"enter_done":     20 * time.Second,
	"door_close":     20 * time.Second,
	"arrive":         45 * time.Second,
	"door_open_exit": 20 * time.Second,
	"exit_done":      20 * time.Second,
}

type tripState struct {
	TripID         string
	ElevatorID     string
	TaskID         string
	VehicleID      string
	FromFloor      int
	ToFloor        int
	Phase          string
	Status         string
	Deadline       time.Time
	Retries        int
	Resumes        int
	SuspendedUntil time.Time
	Choice         algo.ElevatorChoice
	HallStation    string
	InsideFrom     string
	InsideTo       string
	Queued         bool
}

func nextElevatorPhase(phase string) string {
	for i, p := range elevatorPhases {
		if p == phase && i+1 < len(elevatorPhases) {
			return elevatorPhases[i+1]
		}
	}
	return ""
}

func (s *Scheduler) restoreTrips(ctx context.Context, rt *mapRuntime) {
	trips, err := s.Store.ActiveElevatorTrips(ctx, rt.Graph.MapID)
	if err != nil {
		return
	}
	for _, t := range trips {
		var elev *store.ElevatorRuntime
		for i := range rt.Elevators {
			if rt.Elevators[i].ID == t.ElevatorID {
				elev = &rt.Elevators[i]
				break
			}
		}
		if elev == nil {
			continue
		}
		ts := &tripState{TripID: t.ID, ElevatorID: t.ElevatorID, TaskID: t.TaskID, VehicleID: t.VehicleID,
			FromFloor: t.FromFloor, ToFloor: t.ToFloor, Phase: t.Phase, Status: t.Status,
			HallStation: elev.HallStations[t.FromFloor], InsideFrom: elev.InsideStations[t.FromFloor],
			InsideTo: elev.InsideStations[t.ToFloor]}
		rt.Trips[t.ID] = ts
		rt.TripByVehicle[t.VehicleID] = ts
		if t.Status == "suspended" {
			ts.SuspendedUntil = time.Now().Add(60 * time.Second)
		} else {
			ts.Deadline = time.Now().Add(s.phaseTimeout(rt, ts.ElevatorID, ts.Phase))
		}
		s.Logger.Info("恢复乘梯流程", "tripId", t.ID, "phase", t.Phase, "vehicle", t.Vehicle)
	}
}

// maybeStartElevator 车辆到达换层厅位后启动乘梯流程（FLR-002）。
func (s *Scheduler) maybeStartElevator(ctx context.Context, rt *mapRuntime, taskID, vehicleID, station string) {
	if taskID == "" {
		return
	}
	s.mu.Lock()
	t := rt.Tasks[taskID]
	rv := rt.Vehicles[vehicleID]
	if t == nil || rv == nil || t.Plan == nil || len(t.Plan.ElevatorChoices) == 0 {
		s.mu.Unlock()
		return
	}
	s.tripMu.Lock()
	if rt.TripByVehicle[vehicleID] != nil {
		s.tripMu.Unlock()
		s.mu.Unlock()
		return
	}
	var choice *algo.ElevatorChoice
	for i := range t.Plan.ElevatorChoices {
		if t.Plan.ElevatorChoices[i].HallStation == station {
			choice = &t.Plan.ElevatorChoices[i]
			break
		}
	}
	if choice == nil {
		s.tripMu.Unlock()
		s.mu.Unlock()
		return
	}
	ts := s.buildTrip(rt, t, choice)
	active, capacity := s.elevatorLoad(rt, ts.ElevatorID)
	if active >= capacity {
		ts.Queued = true
		ts.Status = "queued"
		rt.ElevatorQueue = append(rt.ElevatorQueue, ts)
	}
	s.tripMu.Unlock()
	s.mu.Unlock()
	if ts.Queued {
		s.Store.SetTaskWaitReason(ctx, taskID, "等待电梯容量")
		s.Logger.Info("电梯容量已满，乘梯排队", "vehicleId", vehicleID, "elevatorId", ts.ElevatorID)
		return
	}
	s.activateTrip(ctx, rt, ts)
}

// buildTrip 依据电梯配置填充厅位/梯内位，调用方需持有 tripMu。
func (s *Scheduler) buildTrip(rt *mapRuntime, t *runtimeTask, ch *algo.ElevatorChoice) *tripState {
	ts := &tripState{ElevatorID: ch.ElevatorID, TaskID: t.Task.ID, VehicleID: t.VehicleID,
		FromFloor: ch.FromFloor, ToFloor: ch.ToFloor, Choice: *ch, Phase: "call", Status: "running",
		HallStation: ch.HallStation, InsideFrom: ch.InsideStation, InsideTo: ch.InsideStation}
	for _, e := range rt.Elevators {
		if e.ID != ch.ElevatorID {
			continue
		}
		if st := e.HallStations[ch.FromFloor]; st != "" {
			ts.HallStation = st
		}
		if st := e.InsideStations[ch.FromFloor]; st != "" {
			ts.InsideFrom = st
		}
		if st := e.InsideStations[ch.ToFloor]; st != "" {
			ts.InsideTo = st
		}
		break
	}
	return ts
}

// elevatorLoad 返回电梯当前授权数与容量；调用方需持有 tripMu。
func (s *Scheduler) elevatorLoad(rt *mapRuntime, elevatorID string) (int, int) {
	active := 0
	for _, other := range rt.Trips {
		if other.ElevatorID == elevatorID && other.Status != "done" && other.Status != "failed" {
			active++
		}
	}
	for _, q := range rt.ElevatorQueue {
		if q.ElevatorID == elevatorID && q.TripID == "" {
			active++
		}
	}
	capacity := 1
	for _, e := range rt.Elevators {
		if e.ID == elevatorID && e.Capacity > 0 {
			capacity = e.Capacity
		}
	}
	return active, capacity
}

// activateTrip 建库并下发首阶段（call）。
func (s *Scheduler) activateTrip(ctx context.Context, rt *mapRuntime, ts *tripState) {
	row, err := s.Store.CreateElevatorTrip(ctx, ts.ElevatorID, ts.TaskID, ts.VehicleID, ts.FromFloor, ts.ToFloor, ts.Phase)
	if err != nil {
		s.Logger.Warn("建立乘梯流程失败", "err", err)
		return
	}
	ts.TripID = row.ID
	ts.Queued = false
	ts.Status = "running"
	s.tripMu.Lock()
	rt.Trips[ts.TripID] = ts
	rt.TripByVehicle[ts.VehicleID] = ts
	for i, q := range rt.ElevatorQueue {
		if q == ts {
			rt.ElevatorQueue = append(rt.ElevatorQueue[:i], rt.ElevatorQueue[i+1:]...)
			break
		}
	}
	s.tripMu.Unlock()
	s.Store.ClearTaskWaitReason(ctx, ts.TaskID)
	s.sendElevatorPhase(ctx, rt, ts, ts.Phase)
	s.Logger.Info("乘梯流程开始", "tripId", ts.TripID, "vehicleId", ts.VehicleID, "elevatorId", ts.ElevatorID,
		"from", ts.FromFloor, "to", ts.ToFloor)
}

func (s *Scheduler) sendElevatorPhase(ctx context.Context, rt *mapRuntime, ts *tripState, phase string) {
	timeout := s.phaseTimeout(rt, ts.ElevatorID, phase)
	s.tripMu.Lock()
	ts.Phase = phase
	ts.Deadline = time.Now().Add(timeout)
	s.tripMu.Unlock()
	payload := map[string]any{"tripId": ts.TripID, "elevatorId": ts.ElevatorID, "vehicleId": ts.VehicleID,
		"phase": phase, "fromFloor": ts.FromFloor, "toFloor": ts.ToFloor,
		"hallStation": ts.HallStation, "insideStation": ts.InsideFrom, "station": ts.InsideTo}
	ev := map[string]any{"eventId": "evt-" + uuid.NewString(), "type": "vehicle.elevator", "version": 1,
		"occurredAt": store.NowISO(), "mapId": rt.Graph.MapID, "shardKey": rt.Graph.MapID, "payload": payload}
	raw, _ := jsonMarshal(ev)
	if err := s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", rt.Graph.MapID),
		MaxLen: 10000, Approx: true, Values: map[string]any{"event": string(raw), "type": "vehicle.elevator"}}).Err(); err != nil {
		s.Logger.Warn("电梯阶段指令下发失败", "tripId", ts.TripID, "phase", phase, "err", err)
	}
}

func (s *Scheduler) phaseTimeout(rt *mapRuntime, elevatorID, phase string) time.Duration {
	for _, e := range rt.Elevators {
		if e.ID == elevatorID {
			if v, ok := e.TimeoutConfig[phase]; ok && v > 0 {
				return time.Duration(v) * time.Second
			}
			break
		}
	}
	if d, ok := elevatorPhaseTimeout[phase]; ok {
		return d
	}
	return 20 * time.Second
}

// elevatorTick 阶段超时重试、挂起与容量排队晋升（FLR-004/FLR-005）。
func (s *Scheduler) elevatorTick(ctx context.Context, rt *mapRuntime, now time.Time) {
	s.tripMu.Lock()
	trips := make([]*tripState, 0, len(rt.Trips))
	for _, ts := range rt.Trips {
		trips = append(trips, ts)
	}
	queued := append([]*tripState(nil), rt.ElevatorQueue...)
	s.tripMu.Unlock()

	for _, ts := range trips {
		s.tripMu.Lock()
		status, phase, deadline := ts.Status, ts.Phase, ts.Deadline
		suspendedUntil, resumes := ts.SuspendedUntil, ts.Resumes
		s.tripMu.Unlock()
		if status == "suspended" {
			if suspendedUntil.IsZero() || now.Before(suspendedUntil) {
				continue
			}
			if resumes >= 1 {
				s.failTrip(ctx, rt, ts, "电梯阶段多次超时，转人工处置")
				continue
			}
			s.tripMu.Lock()
			ts.Resumes++
			ts.Status = "running"
			ts.Retries = 0
			s.tripMu.Unlock()
			s.Store.AdvanceElevatorTrip(ctx, ts.TripID, phase, "", "running", "")
			s.sendElevatorPhase(ctx, rt, ts, phase)
			continue
		}
		if deadline.IsZero() || now.Before(deadline) {
			continue
		}
		s.tripMu.Lock()
		ts.Retries++
		retries := ts.Retries
		s.tripMu.Unlock()
		if retries <= 2 {
			s.Logger.Warn("电梯阶段超时，重发阶段指令", "tripId", ts.TripID, "phase", phase, "retry", retries)
			s.sendElevatorPhase(ctx, rt, ts, phase)
			continue
		}
		s.tripMu.Lock()
		ts.Status = "suspended"
		ts.SuspendedUntil = now.Add(60 * time.Second)
		s.tripMu.Unlock()
		s.Store.AdvanceElevatorTrip(ctx, ts.TripID, phase, "", "suspended", "阶段超时: "+phase)
		s.Store.SetTaskWaitReason(ctx, ts.TaskID, "电梯阶段超时，待人工介入")
		_, _, _ = s.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "elevator_fault", MapID: rt.Graph.MapID,
			Level: "critical", ObjectType: "elevator", ObjectID: ts.ElevatorID, TaskID: ts.TaskID,
			Title: "电梯乘梯阶段超时", Detail: fmt.Sprintf("乘梯流程 %s 在阶段 %s 超时，任务已挂起待人工介入", ts.TripID, phase)})
	}

	// 容量释放后按 FIFO 晋升排队乘梯
	for _, ts := range queued {
		s.tripMu.Lock()
		if ts.TripID != "" {
			s.tripMu.Unlock()
			continue
		}
		active, capacity := s.elevatorLoad(rt, ts.ElevatorID)
		s.tripMu.Unlock()
		if active >= capacity {
			continue
		}
		s.activateTrip(ctx, rt, ts)
	}
}

func (s *Scheduler) failTrip(ctx context.Context, rt *mapRuntime, ts *tripState, reason string) {
	s.tripMu.Lock()
	delete(rt.Trips, ts.TripID)
	delete(rt.TripByVehicle, ts.VehicleID)
	for i, q := range rt.ElevatorQueue {
		if q == ts {
			rt.ElevatorQueue = append(rt.ElevatorQueue[:i], rt.ElevatorQueue[i+1:]...)
			break
		}
	}
	s.tripMu.Unlock()
	s.Store.AdvanceElevatorTrip(ctx, ts.TripID, ts.Phase, "", "failed", reason)
	s.Store.SetTaskWaitReason(ctx, ts.TaskID, reason)
	s.mu.Lock()
	task := rt.Tasks[ts.TaskID]
	s.mu.Unlock()
	if task != nil {
		s.failTask(ctx, rt, task, "电梯异常: "+reason)
	}
}

// handleElevatorPhase 处理 VGW 回执的阶段完成事件，推进七阶段。
func (s *Scheduler) handleElevatorPhase(ctx context.Context, mapID string, payload map[string]any) {
	tripID := strValue(payload, "tripId")
	phase := strValue(payload, "phase")
	if tripID == "" || phase == "" {
		return
	}
	s.mu.Lock()
	rt := s.maps[mapID]
	s.mu.Unlock()
	if rt == nil {
		return
	}
	s.tripMu.Lock()
	ts := rt.Trips[tripID]
	if ts == nil || ts.Phase != phase || ts.Status == "suspended" || ts.Status == "failed" {
		s.tripMu.Unlock()
		return
	}
	next := nextElevatorPhase(phase)
	done := next == ""
	s.tripMu.Unlock()

	if done {
		_, _ = s.Store.AdvanceElevatorTrip(ctx, tripID, phase, phase, "done", "")
		s.tripMu.Lock()
		delete(rt.Trips, tripID)
		delete(rt.TripByVehicle, ts.VehicleID)
		s.tripMu.Unlock()
		s.Store.ClearTaskWaitReason(ctx, ts.TaskID)
		s.Logger.Info("乘梯流程完成", "tripId", tripID, "vehicleId", ts.VehicleID, "from", ts.FromFloor, "to", ts.ToFloor)
		return
	}
	_, _ = s.Store.AdvanceElevatorTrip(ctx, tripID, next, phase, "running", "")
	s.tripMu.Lock()
	ts.Phase = next
	ts.Retries = 0
	ts.Status = "running"
	s.tripMu.Unlock()
	s.sendElevatorPhase(ctx, rt, ts, next)
}
