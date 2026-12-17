package algo

import (
	"errors"
	"testing"
	"time"
)

// fallbackGraph 实现 GraphView，供 fallback 测试使用。
type fallbackGraph struct {
	stations   map[string]StationRef
	adj        map[string][]EdgeView
	connectors []ConnectorView
}

func newFallbackGraph() *fallbackGraph {
	return &fallbackGraph{stations: map[string]StationRef{}, adj: map[string][]EdgeView{}}
}

func (g *fallbackGraph) Station(id string) (StationRef, bool) {
	s, ok := g.stations[id]
	return s, ok
}

func (g *fallbackGraph) EdgesFrom(id string) []EdgeView { return g.adj[id] }

func (g *fallbackGraph) Connectors() []ConnectorView { return g.connectors }

func (g *fallbackGraph) station(id string, floor int) *fallbackGraph {
	g.stations[id] = StationRef{MapID: "m1", StationID: id, FloorID: floor, Type: "normal"}
	return g
}

func (g *fallbackGraph) edge(id, from, to string, length float64) *fallbackGraph {
	e := EdgeView{EdgeID: id, From: from, To: to, Direction: "bidirectional", LengthM: length, MaxSpeedMPS: 1.5, RoadClass: "main"}
	g.adj[from] = append(g.adj[from], e)
	g.adj[to] = append(g.adj[to], e)
	return g
}

// twoFloorGraph 2 层单梯：S(1F) - H1(1F) / H2(2F) - G(2F)。
func twoFloorGraph(hall bool) *fallbackGraph {
	g := newFallbackGraph()
	g.station("S", 1).station("H1", 1).station("H2", 2).station("G", 2)
	g.edge("E-1", "S", "H1", 10).edge("E-2", "H2", "G", 10)
	c := ConnectorView{Type: "elevator", ID: "EL-1", Halls: map[int]string{}, Inside: map[int]string{}}
	if hall {
		c.Halls = map[int]string{1: "H1", 2: "H2"}
	} else {
		c.Inside = map[int]string{1: "H1", 2: "H2"}
	}
	g.connectors = []ConnectorView{c}
	return g
}

func fallbackPlanInput(g *fallbackGraph, from, to string) *PlanInput {
	return &PlanInput{
		Meta:    SnapshotMeta{MapID: "m1", MapVersion: 1, CycleID: "c-1", Now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
		Vehicle: VehicleProfile{VehicleID: "v-1", TypeCode: "LIFT-1500", MaxSpeedMPS: 1.5},
		Waypoints: []Waypoint{
			{Station: g.stations[from], Kind: WaypointStart},
			{Station: g.stations[to], Kind: WaypointGoal},
		},
		Graph: g,
	}
}

func TestFallbackPlanCrossFloorValid(t *testing.T) {
	g := twoFloorGraph(true)
	in := fallbackPlanInput(g, "S", "G")
	in.Elevators = []ElevatorOption{{ElevatorID: "EL-1", ServedFloors: []int{1, 2}, State: ElevatorStateIdle, EstWaitSec: 8, EstRideSec: 12}}
	out, err := defaultPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Segments) != 2 || len(out.ElevatorChoices) != 1 {
		t.Fatalf("跨层应输出 2 段 1 电梯选择: %+v", out.Segments)
	}
	if out.Segments[0].ExitVia != "elevator_hall" || out.Segments[1].EnterVia != "elevator_hall" {
		// 该夹具地图只建厅位（无梯内位），按 4.3.1-5 以 Halls/Inside 并集为准。
		t.Fatalf("换层标识不符合 4.3.1: %+v", out.Segments)
	}
	if out.ElevatorChoices[0].EstWaitSec != 8 || out.ElevatorChoices[0].EstRideSec != 12 {
		t.Fatalf("电梯估计应取宿主值: %+v", out.ElevatorChoices[0])
	}
	if err := ValidatePlan(in, out); err != nil {
		t.Fatalf("降级路径未通过 PH 校验: %v", err)
	}
}

func TestFallbackPlanHallsOnlyMap(t *testing.T) {
	g := twoFloorGraph(false)
	in := fallbackPlanInput(g, "S", "G")
	in.Elevators = []ElevatorOption{{ElevatorID: "EL-1", State: ElevatorStateIdle, EstWaitSec: 5, EstRideSec: 10}}
	out, err := defaultPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Segments[0].ExitVia != "elevator_inside" || out.Segments[1].EnterVia != "elevator_inside" {
		t.Fatalf("仅建梯内位地图应按 4.3.1-5 放宽: %+v", out.Segments)
	}
	if err := ValidatePlan(in, out); err != nil {
		t.Fatalf("降级路径未通过 PH 校验: %v", err)
	}
}

func TestFallbackPlanElevatorRules(t *testing.T) {
	t.Run("缺失电梯不可用", func(t *testing.T) {
		g := twoFloorGraph(true)
		in := fallbackPlanInput(g, "S", "G")
		_, err := defaultPlan(in)
		var npe *NoPathError
		if !errors.As(err, &npe) || npe.Reason != "无可用电梯" {
			t.Fatalf("期望“无可用电梯”无解，实际 %v", err)
		}
	})
	t.Run("电梯不服务目标楼层", func(t *testing.T) {
		g := twoFloorGraph(true)
		in := fallbackPlanInput(g, "S", "G")
		in.Elevators = []ElevatorOption{{ElevatorID: "EL-1", ServedFloors: []int{1, 3}, State: ElevatorStateIdle}}
		if _, err := defaultPlan(in); !IsNoPath(err) {
			t.Fatalf("不服务 2 层应无解，实际 %v", err)
		}
	})
	t.Run("电梯故障不可用", func(t *testing.T) {
		g := twoFloorGraph(true)
		in := fallbackPlanInput(g, "S", "G")
		in.Elevators = []ElevatorOption{{ElevatorID: "EL-1", State: ElevatorStateFault, EstWaitSec: 1, EstRideSec: 1}}
		if _, err := defaultPlan(in); !IsNoPath(err) {
			t.Fatalf("故障电梯应不可用，实际 %v", err)
		}
	})
}

func TestFallbackPlanSameStation(t *testing.T) {
	g := newFallbackGraph()
	g.station("S", 1)
	in := fallbackPlanInput(g, "S", "S")
	out, err := defaultPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Segments) != 1 || len(out.Segments[0].Stations) != 1 {
		t.Fatalf("同站应输出 1 段 1 站: %+v", out.Segments)
	}
	if len(out.Reasons) == 0 || out.Reasons[0].Code != PlanReasonSameStation {
		t.Fatalf("PH-10：同站应返回 same_station 原因，实际 %+v", out.Reasons)
	}
	if len(out.ElevatorChoices) != 0 || out.TotalCost != 0 || out.LengthM != 0 || out.EtaSec != 0 {
		t.Fatalf("同站路径不得有电梯/代价: %+v", out)
	}
	if err := ValidatePlan(in, out); err != nil {
		t.Fatalf("同站降级路径未通过校验: %v", err)
	}
}

func TestFallbackPlanBlockedEdge(t *testing.T) {
	g := newFallbackGraph()
	g.station("S", 1).station("G", 1)
	g.edge("E-SG", "S", "G", 10)
	in := fallbackPlanInput(g, "S", "G")
	in.Dynamic.ClosedEdges = map[string]string{"E-SG": "maintenance"}
	if _, err := defaultPlan(in); !IsNoPath(err) {
		t.Fatalf("封锁后应无解，实际 %v", err)
	}
}

func trafficInput(contenders ...AccessRequest) *TrafficInput {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	return &TrafficInput{
		Meta:       SnapshotMeta{MapID: "m1", CycleID: "c-1", Now: now},
		Contenders: contenders,
		Locks:      LockTableView{Owners: map[string][]LockHolder{}},
		Policy: TrafficPolicy{
			PriorityAgingSec: 60, MaxLeaseMs: 5000, JunctionExclusive: true,
			MaxWaitBeforeRollbackMs: 60000,
			ElevatorCapacity:        map[string]int{},
			AreaCapacity:            map[string]int{},
		},
	}
}

func TestFallbackTrafficRespectsHeldLocks(t *testing.T) {
	in := trafficInput(
		AccessRequest{VehicleID: "v-1", Priority: PriorityNormal, WaitedMs: 100,
			Requested: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}},
		AccessRequest{VehicleID: "v-2", Priority: PriorityNormal, WaitedMs: 50,
			Requested: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeExclusive}}},
	)
	in.Locks.Owners["E-1"] = []LockHolder{{VehicleID: "v-9", Mode: LockModeShared, LeaseUntil: in.Meta.Now.Add(time.Second)}}
	out := defaultTraffic(in)
	// 共享 vs 共享可共存，只有申请 exclusive 的 v-2 被拒。
	if len(out.Grants) != 1 || out.Grants[0].VehicleID != "v-1" {
		t.Fatalf("共享请求应被授权: %+v", out.Grants)
	}
	if len(out.Denials) != 1 || out.Denials[0].VehicleID != "v-2" || out.Denials[0].Reason != DenialResourceBusy {
		t.Fatalf("互斥请求应因他人持有被拒: %+v", out.Denials)
	}
	if err := ValidateTraffic(in, out); err != nil {
		t.Fatalf("降级管制输出未通过校验: %v", err)
	}
}

func TestFallbackTrafficRollbackNotRegranted(t *testing.T) {
	in := trafficInput(
		AccessRequest{VehicleID: "v-1", Priority: PriorityHigh, WaitedMs: 70000,
			Requested: []LockRef{{Type: LockTypeEdge, Key: "E-2", Mode: LockModeExclusive}},
			Held:      []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}},
		AccessRequest{VehicleID: "v-2", Priority: PriorityNormal, WaitedMs: 10,
			Requested: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}},
	)
	in.Locks.Owners["E-1"] = []LockHolder{{VehicleID: "v-1", Mode: LockModeShared, LeaseUntil: in.Meta.Now.Add(time.Second)}}
	in.Locks.Owners["E-2"] = []LockHolder{{VehicleID: "v-9", Mode: LockModeExclusive, LeaseUntil: in.Meta.Now.Add(time.Second)}}
	out := defaultTraffic(in)
	if len(out.Rollbacks) != 1 || out.Rollbacks[0].VehicleID != "v-1" {
		t.Fatalf("v-1 应回退: %+v", out.Rollbacks)
	}
	if len(out.Grants) != 0 {
		t.Fatalf("本批次释放的 E-1 不得再授权: %+v", out.Grants)
	}
	if err := ValidateTraffic(in, out); err != nil {
		t.Fatalf("降级管制输出未通过校验: %v", err)
	}
}

func TestFallbackTrafficCapacity(t *testing.T) {
	in := trafficInput(
		AccessRequest{VehicleID: "v-1", Priority: PriorityHigh, WaitedMs: 10,
			Requested: []LockRef{{Type: LockTypeElevator, Key: "EL-1", Mode: LockModeShared}}},
		AccessRequest{VehicleID: "v-2", Priority: PriorityNormal, WaitedMs: 5,
			Requested: []LockRef{{Type: LockTypeElevator, Key: "EL-1", Mode: LockModeShared}}},
	)
	in.Policy.ElevatorCapacity["EL-1"] = 1
	out := defaultTraffic(in)
	if len(out.Grants) != 1 || len(out.Denials) != 1 || out.Denials[0].Reason != DenialCapacityFull {
		t.Fatalf("容量 1 电梯应只授权 1 车: grants=%+v denials=%+v", out.Grants, out.Denials)
	}
	if err := ValidateTraffic(in, out); err != nil {
		t.Fatalf("降级管制输出未通过校验: %v", err)
	}
}

func TestFallbackDispatchFormulaAndCap(t *testing.T) {
	in := &DispatchInput{
		Meta: SnapshotMeta{Now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
		Task: TaskSnapshot{TaskID: "t-1", Priority: PriorityNormal},
	}
	for i := 0; i < 25; i++ {
		in.Candidates = append(in.Candidates, VehicleSnapshot{
			VehicleID: "v-" + string(rune('A'+i)), Battery: 30 + i, QueueLen: i % 3,
		})
	}
	out, err := defaultDispatch(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Ranked) != 20 {
		t.Fatalf("Ranked 最多 20 条，实际 %d", len(out.Ranked))
	}
	if err := ValidateDispatch(in, out); err != nil {
		t.Fatalf("降级派单未通过校验: %v", err)
	}
	// 契约 8：ETA 相同、队列与电量更优者应排在前。
	best := out.Ranked[0]
	found := false
	for _, c := range in.Candidates {
		if c.VehicleID == best.VehicleID {
			found = true
			want := -(fallbackETASec + 0.3*float64(c.QueueLen) + 0.2*float64(100-c.Battery))
			if !nearEqual(best.Score, want) {
				t.Fatalf("评分不符合契约 8 公式: got %.6f want %.6f", best.Score, want)
			}
		}
	}
	if !found {
		t.Fatalf("Ranked[0] %q 不在候选中", best.VehicleID)
	}
}

func TestFallbackChargingPassesValidation(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	mk := func(battery int, charging bool) *ChargingInput {
		return &ChargingInput{
			Meta:       SnapshotMeta{Now: now},
			Vehicle:    ChargingVehicle{VehicleID: "v-1", Battery: battery, Charging: charging, ChargerID: "r-1"},
			Thresholds: ChargeThresholds{Force: 20, Opportunity: 60, Safe: 15, Target: 95},
			Chargers:   []ChargerView{{ResourceID: "r-1", State: ChargerStateIdle, EtaFromVehicleSec: 30}},
			Policy:     ChargePolicy{NoChargerBehavior: NoChargerQueue, OpportunityEnabled: true, MaxQueueLen: 3, ReserveBattery: 5},
		}
	}
	for _, in := range []*ChargingInput{mk(18, false), mk(45, false), mk(80, false), mk(50, true), mk(96, true)} {
		out := defaultCharging(in)
		if err := ValidateCharging(in, out); err != nil {
			t.Fatalf("电量 %d/充电 %v 的降级输出未通过校验: %v", in.Vehicle.Battery, in.Vehicle.Charging, err)
		}
	}
}
