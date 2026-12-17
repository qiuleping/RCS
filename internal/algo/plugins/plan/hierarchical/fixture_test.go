package hierarchical

import (
	"fmt"

	"github.com/qiuleping/RCS/internal/algo"
)

// testGraph 实现 algo.GraphView，供夹具与基准测试使用。
type testGraph struct {
	stations   map[string]algo.StationRef
	adj        map[string][]algo.EdgeView
	connectors []algo.ConnectorView
}

func newGraph() *testGraph {
	return &testGraph{
		stations: make(map[string]algo.StationRef),
		adj:      make(map[string][]algo.EdgeView),
	}
}

func (g *testGraph) Station(id string) (algo.StationRef, bool) {
	s, ok := g.stations[id]
	return s, ok
}

func (g *testGraph) EdgesFrom(stationID string) []algo.EdgeView {
	return g.adj[stationID]
}

func (g *testGraph) Connectors() []algo.ConnectorView {
	return g.connectors
}

func (g *testGraph) addStation(id string, floor int, x, y float64) *testGraph {
	g.stations[id] = algo.StationRef{
		MapID: "m1", StationID: id, FloorID: floor, AreaID: "A1", Type: "normal", X: x, Y: y,
	}
	return g
}

type edgeOpt struct {
	length     float64
	speed      float64
	road       string
	oneway     bool
	allowed    []string
	fromFloor  int
	costWeight float64
}

func (g *testGraph) addEdge(id, from, to string, o edgeOpt) *testGraph {
	if o.speed == 0 {
		o.speed = 1.5
	}
	if o.road == "" {
		o.road = "main"
	}
	dir := "bidirectional"
	if o.oneway {
		dir = "oneway"
	}
	e := algo.EdgeView{
		EdgeID: id, From: from, To: to, Direction: dir,
		LengthM: o.length, MaxSpeedMPS: o.speed, RoadClass: o.road,
		CostWeight: o.costWeight, AllowedTypes: o.allowed,
	}
	g.adj[from] = append(g.adj[from], e)
	if !o.oneway {
		g.adj[to] = append(g.adj[to], e)
	}
	return g
}

func (g *testGraph) addConnector(id string, halls map[int]string, floors []int) *testGraph {
	g.connectors = append(g.connectors, algo.ConnectorView{
		Type: "elevator", ID: id, Halls: halls, Inside: map[int]string{}, ServedFloors: floors,
	})
	return g
}

// simpleFloor 构造单层常规网络：S-A-B-G 为主线（略长），S-C-G 为更短分支。
// 坐标与边长保持一致，保证欧氏启发式可采纳。
func simpleFloor() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("A", 1, 10, 0)
	g.addStation("B", 1, 20, 10)
	g.addStation("G", 1, 40, 0)
	g.addStation("C", 1, 20, -8)
	g.addEdge("E-SA", "S", "A", edgeOpt{length: 10})
	g.addEdge("E-AB", "A", "B", edgeOpt{length: 14.14})
	g.addEdge("E-BG", "B", "G", edgeOpt{length: 22.36})
	g.addEdge("E-SC", "S", "C", edgeOpt{length: 21.54, road: "branch"})
	g.addEdge("E-CG", "C", "G", edgeOpt{length: 21.54, road: "branch"})
	return g
}

// overLimitGraph 构造“绕行必然超限”的单层网络：
// 主线 S-M-G 长 172.0 m（其中 E-SM 有拥堵），支线 S-B-G 长 100.5 m 但限速 0.05 m/s。
// 仅按长度搜索会选支线（基线 100.5 m），综合代价搜索会选主线（172.0 m），
// 两者均超过 maxDetourRatio=1.5 的 150.75 m 上限，用于触发 detour_over_limit。
func overLimitGraph() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("M", 1, 50, 70)
	g.addStation("G", 1, 100, 0)
	g.addStation("B", 1, 50, 5)
	g.addEdge("E-SM", "S", "M", edgeOpt{length: 86.02})
	g.addEdge("E-MG", "M", "G", edgeOpt{length: 86.02})
	g.addEdge("E-SB", "S", "B", edgeOpt{length: 50.25, speed: 0.05, road: "branch"})
	g.addEdge("E-BG", "B", "G", edgeOpt{length: 50.25, speed: 0.05, road: "branch"})
	return g
}

func planInput(g *testGraph, from, to string) *algo.PlanInput {
	return &algo.PlanInput{
		Meta:      algo.SnapshotMeta{MapID: "m1", MapVersion: 7, CycleID: "c-1", Seed: 42},
		RequestID: "plan-1",
		Reason:    algo.PlanTriggerDispatch,
		Vehicle: algo.VehicleProfile{
			VehicleID: "v-07", TypeCode: "LIFT-1500", MaxSpeedMPS: 1.5, LiftCapable: true,
		},
		Waypoints: []algo.Waypoint{
			{Station: g.stations[from], Kind: algo.WaypointStart},
			{Station: g.stations[to], Kind: algo.WaypointGoal},
		},
		Graph:     g,
		Elevators: nil,
		Params:    map[string]any{},
	}
}

func elevatorOptions(waits map[string]float64, states map[string]string) []algo.ElevatorOption {
	out := make([]algo.ElevatorOption, 0, len(waits))
	for id, w := range waits {
		state := "idle"
		if s, ok := states[id]; ok {
			state = s
		}
		out = append(out, algo.ElevatorOption{
			ElevatorID: id, ServedFloors: []int{1, 2}, State: state,
			CurrentFloor: 1, Capacity: 1, EstWaitSec: w, EstRideSec: 10,
		})
	}
	return out
}

func mustStation(t interface{ Fatalf(string, ...any) }, g *testGraph, id string) algo.StationRef {
	s, ok := g.Station(id)
	if !ok {
		t.Fatalf("站点 %s 不存在", id)
	}
	return s
}

func edgeIDs(out *algo.PlanOutput) []string {
	var ids []string
	for _, seg := range out.Segments {
		ids = append(ids, seg.Edges...)
	}
	return ids
}

func containsID(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func describe(out *algo.PlanOutput) string {
	return fmt.Sprintf("segments=%d cost=%.2f len=%.2f eta=%.2f edges=%v",
		len(out.Segments), out.TotalCost, out.LengthM, out.EtaSec, edgeIDs(out))
}
