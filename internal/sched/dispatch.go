package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/domain"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func (s *Scheduler) dispatch(ctx context.Context, rt *mapRuntime, now time.Time) {
	tasks, err := s.Store.WaitTasks(ctx, rt.Graph.MapID, 20)
	if err != nil || len(tasks) == 0 {
		return
	}
	s.mu.Lock()
	candidates := make([]algo.VehicleSnapshot, 0, 64)
	for id, v := range rt.Vehicles {
		if v.TaskID != "" || v.Status == "offline" || v.Status == "error" || v.Status == "manual" {
			continue
		}
		if v.Status == "charging" {
			// 机会充电可被任务打断（CH-5/CHG-001 判据 2）
			cs := rt.Charging[id]
			if cs == nil || cs.Queued || !cs.Interruptible {
				continue
			}
		}
		if v.Battery > 0 && v.Battery < 15 {
			continue
		}
		pos := stationRef(rt.Graph, v.Pos.StationID, v.Pos.FloorID, v.Pos.AreaID, v.Pos.X, v.Pos.Y)
		candidates = append(candidates, algo.VehicleSnapshot{VehicleID: id, Code: v.Code, TypeCode: v.TypeCode, Status: v.Status,
			Battery: v.Battery, Position: pos, Pose: [3]float64{v.Pos.X, v.Pos.Y, v.Pos.Yaw}, QueueLen: 0,
			IdleSince: v.IdleSince, Token: v.Token, Online: true, AreaID: v.Pos.AreaID, FloorID: v.Pos.FloorID})
	}
	s.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	for _, wt := range tasks {
		first := wt.Actions[0]
		last := wt.Actions[len(wt.Actions)-1]
		// 区域容量准入：目标区域满时排队并给出等待原因（REQ-ARE-002）
		if area := areaOf(rt.Graph, first.Station); area != "" && s.areaFull(rt, area) {
			s.Store.SetTaskWaitReason(ctx, wt.TaskID, "等待区域容量（"+area+"）")
			continue
		}
		s.Store.ClearTaskWaitReason(ctx, wt.TaskID)
		filtered := make([]algo.VehicleSnapshot, 0, len(candidates))
		for _, c := range candidates {
			if wt.MachineType != "" && c.TypeCode != wt.MachineType {
				continue
			}
			if wt.Token != "" && c.Token != wt.Token {
				continue
			}
			filtered = append(filtered, c)
		}
		if len(filtered) == 0 {
			continue
		}
		ts := algo.TaskSnapshot{TaskID: wt.TaskID, ExtTaskID: wt.ExtTaskID, ClientID: wt.ClientID, Priority: wt.Priority,
			Status: domain.TaskWait, MapID: wt.MapID, FirstStation: stationRef(rt.Graph, first.Station, first.Layer, "", 0, 0),
			LastStation: stationRef(rt.Graph, last.Station, last.Layer, "", 0, 0), MachineType: wt.MachineType,
			VehicleCode: wt.VehicleCode, Token: wt.Token, CreatedAt: wt.CreatedAt, WaitedMs: now.Sub(wt.CreatedAt).Milliseconds(), SceneID: wt.SceneID}
		in := &algo.DispatchInput{Meta: algo.SnapshotMeta{MapID: rt.Graph.MapID, MapVersion: rt.Version, CycleID: fmt.Sprintf("cy-%d", now.UnixNano()), Now: now},
			Task: ts, Candidates: filtered,
			Map: algo.DispatchMapView{TravelTimeFn: func(a, b algo.StationRef) (float64, bool) {
				sa, ok1 := rt.Graph.Station(a.StationID)
				sb, ok2 := rt.Graph.Station(b.StationID)
				if !ok1 || !ok2 {
					return 60, false
				}
				return space.EstimateETA(sa, sb, 1.2), true
			}},
			Load: algo.LoadView{ActiveTasksByVehicle: map[string]int{}, PendingTasksByArea: map[string]int{}, PendingByType: map[string]int{}},
			History: algo.DispatchHistory{LastAssignedAt: map[string]time.Time{}, AssignedCount1h: map[string]int{}}}
		start := time.Now()
		out, err := s.Host.InvokeDispatch(ctx, s.PluginDispatch, in)
		if err != nil || out == nil || out.VehicleID == "" {
			s.Logger.Info("派单无可用车辆", "taskId", wt.TaskID, "reason", reasonOf(out))
			continue
		}
		rv := findVehicle(rt, out.VehicleID)
		if rv == nil || rv.TaskID != "" {
			continue
		}
		if rv.Status == "charging" && !s.interruptCharging(ctx, rt, out.VehicleID) {
			continue
		}
		task, err := s.Store.TransitionTask(ctx, store.TransitionInput{TaskID: wt.TaskID, From: domain.TaskWait, To: domain.TaskDispatch,
			Source: "system", Operator: "dispatch-default/1.0.0", Reason: out.Reason, VehicleID: out.VehicleID,
			CurrentStation: first.Station, CurrentLayer: first.Layer})
		if err != nil {
			s.Logger.Warn("任务派单状态流转失败", "taskId", wt.TaskID, "err", err)
			continue
		}
		s.mu.Lock()
		rt.Vehicles[out.VehicleID].TaskID = wt.TaskID
		rt.Vehicles[out.VehicleID].Status = "work"
		rt.Vehicles[out.VehicleID].IdleSince = time.Time{}
		actions := make([]store.TaskAction, 0, len(wt.Actions))
		for i, a := range wt.Actions {
			actions = append(actions, store.TaskAction{Seq: i + 1, Type: a.Type, Station: a.Station, Layer: a.Layer, Status: "pending", Params: a.Params})
		}
		rts := &runtimeTask{Task: *task, Actions: actions, VehicleID: out.VehicleID}
		rt.Tasks[wt.TaskID] = rts
		s.mu.Unlock()
		s.Store.InsertDispatchLog(ctx, in.Meta.CycleID, wt.TaskID, out.VehicleID, "dispatch-nearest", len(filtered),
			map[string]any{"ranked": out.Ranked}, "assigned", out.Reason, int(time.Since(start).Milliseconds()))
		_ = s.Store.StartAction(ctx, wt.TaskID, 1)
		targetStatus := domain.TaskLoad
		if first.Type == "unload" {
			targetStatus = domain.TaskUnload
		}
		if moved, err := s.Store.TransitionTask(ctx, store.TransitionInput{TaskID: wt.TaskID, From: domain.TaskDispatch, To: targetStatus,
			Source: "system", Operator: "dispatch-default/1.0.0", Reason: "开始执行 " + first.Type}); err != nil {
			s.Logger.Warn("任务进入执行态失败", "taskId", wt.TaskID, "err", err)
		} else {
			s.mu.Lock()
			rts.Task = *moved
			s.mu.Unlock()
		}
		if !s.issueOrder(ctx, rt, rts, 1, actions[0], rv) {
			s.Logger.Info("派单后路径规划未就绪，等待重试", "taskId", wt.TaskID)
		}
		// 从候选集中移除已分配车辆，避免同一轮重复派单
		for i := range candidates {
			if candidates[i].VehicleID == out.VehicleID {
				candidates = append(candidates[:i], candidates[i+1:]...)
				break
			}
		}
	}
}

func reasonOf(out *algo.DispatchOutput) string {
	if out == nil {
		return "无输出"
	}
	return out.Reason
}

// areaOf 返回站点所属区域（区域容量准入用）。
func areaOf(g *space.Graph, stationID string) string {
	if st, ok := g.Station(stationID); ok {
		return st.AreaID
	}
	return ""
}

// areaFull 判断目标区域是否达到容量上限（REQ-ARE-002）。
func (s *Scheduler) areaFull(rt *mapRuntime, areaID string) bool {
	capacity := 0
	for i := range rt.Graph.Areas {
		if rt.Graph.Areas[i].AreaID == areaID {
			capacity = rt.Graph.Areas[i].Capacity
			break
		}
	}
	if capacity <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, v := range rt.Vehicles {
		if v.Pos.AreaID == areaID {
			count++
		}
	}
	return count >= capacity
}

func findVehicle(rt *mapRuntime, id string) *runtimeVehicle {
	for vid, v := range rt.Vehicles {
		if vid == id {
			return v
		}
	}
	return nil
}

func stationRef(g *space.Graph, stationID string, floor int, areaID string, x, y float64) algo.StationRef {
	if st, ok := g.Station(stationID); ok {
		return algo.StationRef{MapID: g.MapID, StationID: st.StationID, FloorID: st.FloorID, AreaID: st.AreaID, Type: st.Type, X: st.X, Y: st.Y, Yaw: st.Yaw}
	}
	return algo.StationRef{MapID: g.MapID, StationID: stationID, FloorID: floor, AreaID: areaID, X: x, Y: y}
}

func (rt *mapRuntime) veh(id string) *runtimeVehicle {
	if v, ok := rt.Vehicles[id]; ok {
		return v
	}
	// Task 中保存的是 uuid 字符串，runtime.Vehicles 也为 uuid，理论不会走到这里。
	for vid, v := range rt.Vehicles {
		if vid == id {
			return v
		}
	}
	return nil
}
