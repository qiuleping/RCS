package hierarchical

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/qiuleping/RCS/internal/algo"
)

// mainVsBranch 构造直连 S-D-G（40m）与绕行 S-A-G（44.7m），用于禁行用例。
func mainVsBranch() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("A", 1, 20, 10)
	g.addStation("G", 1, 40, 0)
	g.addStation("D", 1, 20, 0)
	g.addEdge("E-SA", "S", "A", edgeOpt{length: 22.36})
	g.addEdge("E-AG", "A", "G", edgeOpt{length: 22.36})
	g.addEdge("E-SD", "S", "D", edgeOpt{length: 20})
	g.addEdge("E-DG", "D", "G", edgeOpt{length: 20})
	return g
}

// congested 构造短但拥堵的直连与更长但空闲的绕行（坐标与边长一致）。
func congested() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("X", 1, 20, 0)
	g.addStation("G", 1, 21, 0)
	g.addStation("Y", 1, 10, 10)
	g.addEdge("E-SX", "S", "X", edgeOpt{length: 20})
	g.addEdge("E-XG", "X", "G", edgeOpt{length: 1})
	g.addEdge("E-SY", "S", "Y", edgeOpt{length: 14.14})
	g.addEdge("E-YG", "Y", "G", edgeOpt{length: 14.87})
	return g
}

// oneWay 构造只能 S→A→G 的单向网络，G→S 的近路为逆向单向边。
func oneWay() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("A", 1, 10, 0)
	g.addStation("G", 1, 20, 10)
	g.addEdge("E-SA", "S", "A", edgeOpt{length: 10, oneway: true})
	g.addEdge("E-AG", "A", "G", edgeOpt{length: 10})
	g.addEdge("E-GS", "G", "S", edgeOpt{length: 1, oneway: true})
	return g
}

// twoFloor 构造 2 层、每层 1 个厅位的双梯网络。
func twoFloor() *testGraph {
	g := newGraph()
	g.addStation("S", 1, 0, 0)
	g.addStation("H1-1", 1, 10, 0)
	g.addStation("H2-1", 1, 0, 10)
	g.addStation("G", 2, 10, 10)
	g.addStation("H1-2", 2, 10, 0)
	g.addStation("H2-2", 2, 0, 10)
	g.addEdge("E-S-H1", "S", "H1-1", edgeOpt{length: 10})
	g.addEdge("E-S-H2", "S", "H2-1", edgeOpt{length: 10})
	g.addEdge("E-H1-G", "H1-2", "G", edgeOpt{length: 10})
	g.addEdge("E-H2-G", "H2-2", "G", edgeOpt{length: 10})
	g.addConnector("EL-1", map[int]string{1: "H1-1", 2: "H1-2"}, []int{1, 2})
	g.addConnector("EL-2", map[int]string{1: "H2-1", 2: "H2-2"}, []int{1, 2})
	return g
}

func TestPlanFixtures(t *testing.T) {
	p := New()

	t.Run("同层最短路与主干优先", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if got := edgeIDs(out); !reflect.DeepEqual(got, []string{"E-SA", "E-AB", "E-BG"}) {
			t.Fatalf("路径边 = %v", got)
		}
		if len(out.Reasons) == 0 || out.Reasons[0].Code != algo.PlanReasonRoadClassPreferred {
			t.Fatalf("缺少主干优先理由: %+v", out.Reasons)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v（%s）", err, describe(out))
		}
	})

	t.Run("拥堵绕行", func(t *testing.T) {
		g := congested()
		in := planInput(g, "S", "G")
		in.Dynamic.Congestion = map[string]float64{"E-SX": 1.0}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if containsID(edgeIDs(out), "E-SX") {
			t.Fatalf("不应走拥堵边: %s", describe(out))
		}
		if !hasReason(out, algo.PlanReasonDetourCongestion) {
			t.Fatalf("缺少拥堵绕行理由: %+v", out.Reasons)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("封锁边改道", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		in.Dynamic.ClosedEdges = map[string]string{"E-BG": "maintenance"}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if containsID(edgeIDs(out), "E-BG") {
			t.Fatalf("不应走封锁边: %s", describe(out))
		}
		if !containsID(edgeIDs(out), "E-CG") {
			t.Fatalf("应改道分支: %s", describe(out))
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("全部路径封锁返回无解", func(t *testing.T) {
		g := newGraph()
		g.addStation("S", 1, 0, 0)
		g.addStation("G", 1, 10, 0)
		g.addEdge("E-SG", "S", "G", edgeOpt{length: 10})
		in := planInput(g, "S", "G")
		in.Dynamic.ClosedEdges = map[string]string{"E-SG": "maintenance"}
		_, err := p.Plan(context.Background(), in)
		if !algo.IsNoPath(err) {
			t.Fatalf("期望 ErrNoPath，实际 %v", err)
		}
		if !strings.Contains(err.Error(), "路径") {
			t.Fatalf("无解原因应可解释: %v", err)
		}
	})

	t.Run("单向边不得逆向", func(t *testing.T) {
		g := oneWay()
		in := planInput(g, "S", "G")
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if containsID(edgeIDs(out), "E-GS") {
			t.Fatalf("不应逆向走单向边: %s", describe(out))
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("动态禁行车型改道", func(t *testing.T) {
		g := mainVsBranch()
		in := planInput(g, "S", "G")
		in.Dynamic.ForbiddenTypes = map[string][]string{"E-SD": {"LIFT-1500"}}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if containsID(edgeIDs(out), "E-SD") {
			t.Fatalf("禁行车型仍被规划: %s", describe(out))
		}
		if !containsID(edgeIDs(out), "E-SA") {
			t.Fatalf("应改走主干: %s", describe(out))
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("静态允许车型限制", func(t *testing.T) {
		g := mainVsBranch()
		in := planInput(g, "S", "G")
		for i := range g.adj["S"] {
			if g.adj["S"][i].EdgeID == "E-SD" {
				g.adj["S"][i].AllowedTypes = []string{"FORK-1000"}
			}
		}
		for i := range g.adj["D"] {
			if g.adj["D"][i].EdgeID == "E-SD" {
				g.adj["D"][i].AllowedTypes = []string{"FORK-1000"}
			}
		}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if containsID(edgeIDs(out), "E-SD") {
			t.Fatalf("车型不可通行的边被使用: %s", describe(out))
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("跨层单梯", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 40, "EL-2": 5}, nil)
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Segments) != 2 || len(out.ElevatorChoices) != 1 {
			t.Fatalf("跨层结构错误: %s", describe(out))
		}
		if out.Segments[0].ExitVia != "elevator_hall" || out.Segments[1].EnterVia != "elevator_inside" {
			t.Fatalf("换层标识缺失: %+v", out.Segments)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("多梯选等待最低", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 40, "EL-2": 5}, nil)
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if out.ElevatorChoices[0].ElevatorID != "EL-2" {
			t.Fatalf("应选等待 5s 的 EL-2，实际 %s", out.ElevatorChoices[0].ElevatorID)
		}
		if !hasReason(out, algo.PlanReasonElevatorLowWait) {
			t.Fatalf("缺少电梯择优理由: %+v", out.Reasons)
		}
	})

	t.Run("电梯故障时切换", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 40, "EL-2": 5}, map[string]string{"EL-2": algo.ElevatorStateFault})
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if out.ElevatorChoices[0].ElevatorID != "EL-1" {
			t.Fatalf("EL-2 故障时应选 EL-1，实际 %s", out.ElevatorChoices[0].ElevatorID)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("全部电梯故障无解", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 40, "EL-2": 5},
			map[string]string{"EL-1": algo.ElevatorStateFault, "EL-2": algo.ElevatorStateOffline})
		if _, err := p.Plan(context.Background(), in); !algo.IsNoPath(err) {
			t.Fatalf("期望 ErrNoPath，实际 %v", err)
		}
	})

	t.Run("Elevators为空视为无可用电梯", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = nil
		_, err := p.Plan(context.Background(), in)
		if !algo.IsNoPath(err) {
			t.Fatalf("期望 ErrNoPath，实际 %v", err)
		}
		if !strings.Contains(err.Error(), "无可用电梯") {
			t.Fatalf("无解原因应为“无可用电梯”，实际 %v", err)
		}
	})

	t.Run("单梯缺失时改用另一部", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		// 仅提供 EL-1，EL-2 视为不可用，不得生成含缺失梯的路径
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 12}, nil)
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.ElevatorChoices) != 1 || out.ElevatorChoices[0].ElevatorID != "EL-1" {
			t.Fatalf("应改用 EL-1，实际 %+v", out.ElevatorChoices)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("同站路径输出 same_station", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "S")
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Segments) != 1 || len(out.Segments[0].Stations) != 1 || len(out.Segments[0].Edges) != 0 {
			t.Fatalf("同站应输出单段零边路径: %s", describe(out))
		}
		if len(out.ElevatorChoices) != 0 || out.TotalCost != 0 || out.LengthM != 0 || out.EtaSec != 0 {
			t.Fatalf("同站路径不得有电梯/代价: %s", describe(out))
		}
		if !hasReason(out, algo.PlanReasonSameStation) {
			t.Fatalf("PH-10：同站必须含 same_station，实际 %+v", out.Reasons)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("同名站不同楼层不算同站", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "S")
		in.Waypoints[1].Station.FloorID = 2
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if hasReason(out, algo.PlanReasonSameStation) {
			t.Fatalf("(mapId,stationId,floorId) 不同不得返回 same_station: %+v", out.Reasons)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("绕行超限输出 detour_over_limit", func(t *testing.T) {
		g := overLimitGraph()
		in := planInput(g, "S", "G")
		in.Dynamic.Congestion = map[string]float64{"E-SM": 0.2}
		in.Params["maxDetourRatio"] = 1.5
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		var r *algo.DecisionReason
		for i := range out.Reasons {
			if out.Reasons[i].Code == algo.PlanReasonDetourOverLimit {
				r = &out.Reasons[i]
			}
		}
		if r == nil {
			t.Fatalf("应输出 detour_over_limit: %+v", out.Reasons)
		}
		for _, key := range []string{"baselineLengthM", "actualLengthM", "maxDetourRatio"} {
			if _, ok := r.Detail[key]; !ok {
				t.Fatalf("Detail 缺少 %s: %+v", key, r.Detail)
			}
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("全部途经点相同输出 same_station", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "S")
		in.Waypoints = []algo.Waypoint{
			{Station: mustStation(t, g, "S"), Kind: algo.WaypointStart},
			{Station: mustStation(t, g, "S"), Kind: algo.WaypointVia},
			{Station: mustStation(t, g, "S"), Kind: algo.WaypointGoal},
		}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Segments) != 1 || len(out.Segments[0].Edges) != 0 || !hasReason(out, algo.PlanReasonSameStation) {
			t.Fatalf("多途经点同站仍应单段零边 + same_station: %s", describe(out))
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("电梯不服务目标楼层时跳过", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		// EL-2 等待更短，但 ServedFloors 不含 2 层，不能服务 1→2；
		// 应改选等待更长的 EL-1（ALG-001）。
		in.Elevators = []algo.ElevatorOption{
			{ElevatorID: "EL-1", ServedFloors: []int{1, 2}, State: algo.ElevatorStateIdle, CurrentFloor: 1, Capacity: 1, EstWaitSec: 40, EstRideSec: 10},
			{ElevatorID: "EL-2", ServedFloors: []int{1, 3}, State: algo.ElevatorStateIdle, CurrentFloor: 1, Capacity: 1, EstWaitSec: 5, EstRideSec: 10},
		}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.ElevatorChoices) != 1 || out.ElevatorChoices[0].ElevatorID != "EL-1" {
			t.Fatalf("应跳过不服务 2 层的 EL-2，实际 %+v", out.ElevatorChoices)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("全部电梯不服务目标楼层无解", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = []algo.ElevatorOption{
			{ElevatorID: "EL-1", ServedFloors: []int{1, 3}, State: algo.ElevatorStateIdle, EstWaitSec: 5, EstRideSec: 10},
			{ElevatorID: "EL-2", ServedFloors: []int{1, 3}, State: algo.ElevatorStateIdle, EstWaitSec: 5, EstRideSec: 10},
		}
		_, err := p.Plan(context.Background(), in)
		if !algo.IsNoPath(err) || !strings.Contains(err.Error(), "无可用电梯") {
			t.Fatalf("期望“无可用电梯”无解，实际 %v", err)
		}
	})

	t.Run("唯一电梯缺失无解", func(t *testing.T) {
		g := newGraph()
		g.addStation("S", 1, 0, 0)
		g.addStation("H1", 1, 10, 0)
		g.addStation("H2", 2, 10, 0)
		g.addStation("G", 2, 20, 0)
		g.addEdge("E-S-H1", "S", "H1", edgeOpt{length: 10})
		g.addEdge("E-H2-G", "H2", "G", edgeOpt{length: 10})
		g.addConnector("EL-1", map[int]string{1: "H1", 2: "H2"}, []int{1, 2})
		in := planInput(g, "S", "G")
		in.Elevators = nil
		_, err := p.Plan(context.Background(), in)
		if !algo.IsNoPath(err) || !strings.Contains(err.Error(), "无可用电梯") {
			t.Fatalf("期望“无可用电梯”无解，实际 %v", err)
		}
	})

	t.Run("参数不含宿主缓存TTL", func(t *testing.T) {
		keys := map[string]bool{}
		for _, spec := range p.Params() {
			keys[spec.Key] = true
		}
		if keys["cacheTTLSec"] {
			t.Fatal("按裁定 G-10，Params() 不得声明 cacheTTLSec")
		}
		for _, want := range []string{"lengthWeight", "timeWeight", "roadClassWeight", "congestionWeight", "turnWeight", "elevatorWaitWeight", "reverseWeight", "maxDetourRatio", "maxWaypoints"} {
			if !keys[want] {
				t.Fatalf("缺少契约参数 %s", want)
			}
		}
	})

	t.Run("多途经点顺序", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		in.Waypoints = []algo.Waypoint{
			{Station: mustStation(t, g, "S"), Kind: algo.WaypointStart},
			{Station: mustStation(t, g, "A"), Kind: algo.WaypointPick},
			{Station: mustStation(t, g, "B"), Kind: algo.WaypointDrop},
			{Station: mustStation(t, g, "G"), Kind: algo.WaypointGoal},
		}
		out, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		var path []string
		for _, s := range out.Segments {
			path = append(path, s.Stations...)
		}
		want := []string{"S", "A", "B", "G"}
		if !reflect.DeepEqual(path, want) {
			t.Fatalf("路径 = %v, 期望 %v", path, want)
		}
		if err := algo.ValidatePlan(in, out); err != nil {
			t.Fatalf("校验失败: %v", err)
		}
	})

	t.Run("途经点超过上限", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		in.Params["maxWaypoints"] = 2
		in.Waypoints = []algo.Waypoint{
			{Station: mustStation(t, g, "S"), Kind: algo.WaypointStart},
			{Station: mustStation(t, g, "A"), Kind: algo.WaypointVia},
			{Station: mustStation(t, g, "G"), Kind: algo.WaypointGoal},
		}
		if _, err := p.Plan(context.Background(), in); err == nil {
			t.Fatal("超过途经点上限应报错")
		}
	})

	t.Run("终点不存在", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		in.Waypoints[1].Station = algo.StationRef{StationID: "NOT-EXIST", FloorID: 1}
		if _, err := p.Plan(context.Background(), in); !algo.IsNoPath(err) {
			t.Fatalf("期望 ErrNoPath，实际 %v", err)
		}
	})

	t.Run("起点封锁", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		in.Dynamic.ClosedStations = map[string]string{"S": "locked"}
		if _, err := p.Plan(context.Background(), in); !algo.IsNoPath(err) {
			t.Fatalf("期望 ErrNoPath，实际 %v", err)
		}
	})

	t.Run("结果确定性", func(t *testing.T) {
		g := twoFloor()
		in := planInput(g, "S", "G")
		in.Elevators = elevatorOptions(map[string]float64{"EL-1": 40, "EL-2": 5}, nil)
		a, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		b, err := p.Plan(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("相同输入结果不一致:\n%s\n%s", describe(a), describe(b))
		}
	})

	t.Run("取消上下文返回错误", func(t *testing.T) {
		g := simpleFloor()
		in := planInput(g, "S", "G")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := p.Plan(ctx, in)
		if err == nil || errors.Is(err, context.Canceled) == false {
			t.Fatalf("期望 context.Canceled，实际 %v", err)
		}
	})
}

func TestPlanSegmentsConsistent(t *testing.T) {
	g := twoFloor()
	in := planInput(g, "S", "G")
	in.Elevators = elevatorOptions(map[string]float64{"EL-1": 12, "EL-2": 8}, nil)
	out, err := New().Plan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var sumCost, sumLen, sumEta float64
	for i, seg := range out.Segments {
		if len(seg.Edges) != len(seg.Stations)-1 {
			t.Fatalf("段 %d 站点/边数量不匹配: %+v", i, seg)
		}
		sumCost += seg.Cost
		sumLen += seg.LengthM
		sumEta += seg.EtaSec
	}
	if !closeEnough(sumCost, out.TotalCost) || !closeEnough(sumLen, out.LengthM) || !closeEnough(sumEta, out.EtaSec) {
		t.Fatalf("汇总不一致: %s", describe(out))
	}
}

func closeEnough(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= 1e-6*maxOf(1, maxOf(a, b))
}

func maxOf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func hasReason(out *algo.PlanOutput, code string) bool {
	for _, r := range out.Reasons {
		if r.Code == code {
			return true
		}
	}
	return false
}
