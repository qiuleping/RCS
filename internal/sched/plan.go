package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

// schedGraphView 将发布快照适配为算法宿主的只读 GraphView（契约 4.2）。
type schedGraphView struct {
	g          *space.Graph
	connectors []algo.ConnectorView
}

func newSchedGraphView(g *space.Graph, elevators []store.ElevatorRuntime) *schedGraphView {
	v := &schedGraphView{g: g}
	for _, e := range elevators {
		halls := map[int]string{}
		inside := map[int]string{}
		for floor, st := range e.HallStations {
			halls[floor] = st
		}
		for floor, st := range e.InsideStations {
			inside[floor] = st
		}
		v.connectors = append(v.connectors, algo.ConnectorView{Type: "elevator", ID: e.ID,
			Halls: halls, Inside: inside, ServedFloors: e.ServedFloors})
	}
	return v
}

func (v *schedGraphView) Station(id string) (algo.StationRef, bool) {
	st, ok := v.g.Station(id)
	if !ok {
		return algo.StationRef{}, false
	}
	return algo.StationRef{MapID: v.g.MapID, StationID: st.StationID, FloorID: st.FloorID, AreaID: st.AreaID,
		Type: st.Type, X: st.X, Y: st.Y, Yaw: st.Yaw}, true
}

func (v *schedGraphView) EdgesFrom(stationID string) []algo.EdgeView {
	edges := v.g.Adjacent(stationID)
	out := make([]algo.EdgeView, 0, len(edges))
	for _, e := range edges {
		out = append(out, algo.EdgeView{EdgeID: e.EdgeID, From: e.FromStation, To: e.ToStation, Direction: e.Direction,
			LengthM: e.LengthM, MaxSpeedMPS: e.MaxSpeed, RoadClass: e.RoadClass, CostWeight: e.CostWeight,
			AllowedTypes: e.AllowedVehicleTypes, SpeedByType: e.SpeedByType})
	}
	return out
}

func (v *schedGraphView) Connectors() []algo.ConnectorView { return v.connectors }

// planRoute 调用路径规划插件，得到分段路径与电梯选择（SCH-002、FLR-003）。
func (s *Scheduler) planRoute(ctx context.Context, rt *mapRuntime, rv *runtimeVehicle, target string,
	exclude map[string]bool, reason string) (*algo.PlanOutput, error) {
	view := newSchedGraphView(rt.Graph, rt.Elevators)
	elevators := make([]algo.ElevatorOption, 0, len(rt.Elevators))
	now := time.Now()
	for _, e := range rt.Elevators {
		if exclude[e.ID] {
			continue
		}
		wait := 12.0
		if e.CurrentFloor == rv.Pos.FloorID {
			wait = 4
		}
		if e.State == "running" || e.State == "door_open" {
			wait += 8
		}
		wait += float64(e.QueueLen) * 20
		elevators = append(elevators, algo.ElevatorOption{ElevatorID: e.ID, ServedFloors: e.ServedFloors,
			State: e.State, CurrentFloor: e.CurrentFloor, Direction: e.Direction, Capacity: e.Capacity,
			QueueLen: e.QueueLen, EstWaitSec: wait, EstRideSec: float64(absInt(e.CurrentFloor-rv.Pos.FloorID))*8 + 6})
	}
	dyn := algo.DynamicView{ClosedEdges: map[string]string{}, ClosedStations: map[string]string{},
		Congestion: map[string]float64{}, LockedBy: map[string]string{}, AreaState: rt.AreaState,
		ForbiddenTypes: map[string][]string{}}
	s.mu.Lock()
	for key, owner := range rt.Locks {
		if owner.VehicleID != rvName(rt, rv) && owner.Lease.After(now) {
			dyn.LockedBy[key] = owner.VehicleID
		}
	}
	s.mu.Unlock()
	params := s.Store.PluginParams(ctx, "path_planner")
	in := &algo.PlanInput{
		Meta:      algo.SnapshotMeta{MapID: rt.Graph.MapID, MapVersion: rt.Version, CycleID: fmt.Sprintf("plan-%d", now.UnixNano()), Now: now},
		RequestID: fmt.Sprintf("plan-%d", now.UnixNano()), Reason: reason,
		Vehicle: algo.VehicleProfile{VehicleID: rvName(rt, rv), TypeCode: rv.TypeCode, MaxSpeedMPS: rv.MaxSpeed,
			LiftCapable: rv.LiftCapable, Actions: rv.Actions},
		Waypoints: []algo.Waypoint{{Station: stationRef(rt.Graph, rv.Pos.StationID, rv.Pos.FloorID, rv.Pos.AreaID, rv.Pos.X, rv.Pos.Y), Kind: "start"},
			{Station: stationRef(rt.Graph, target, stationFloor(rt.Graph, target), "", 0, 0), Kind: "goal"}},
		Graph: view, Dynamic: dyn, Elevators: elevators,
		Weights: planWeights(params),
		Budget:  250 * time.Millisecond, Params: params,
	}
	out, err := s.Host.InvokePlan(ctx, s.PluginPlan, in)
	if err != nil {
		return nil, err
	}
	if out == nil || len(out.Segments) == 0 {
		return nil, fmt.Errorf("路径规划无输出")
	}
	return out, nil
}

func planWeights(p map[string]any) algo.PlanWeights {
	get := func(key string, def float64) float64 {
		if v, ok := p[key]; ok {
			if f, ok := toFloat(v); ok {
				return f
			}
		}
		return def
	}
	return algo.PlanWeights{Length: get("lengthWeight", 1), Time: get("timeWeight", 1),
		RoadClass: get("roadClassWeight", 0.5), Congestion: get("congestionWeight", 0.8),
		Turn: get("turnWeight", 0.3), ElevatorWait: get("elevatorWaitWeight", 1), Reverse: get("reverseWeight", 5)}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// rvName 返回车辆在锁/日志中的稳定标识（uuid）。
func rvName(rt *mapRuntime, rv *runtimeVehicle) string {
	for id, cand := range rt.Vehicles {
		if cand == rv {
			return id
		}
	}
	return ""
}
