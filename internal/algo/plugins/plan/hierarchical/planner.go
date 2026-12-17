// Package hierarchical 实现分层 A* 路径规划（契约第 4 章）。
//
// 分层：
//   - 接口层：Plugin.Plan，输入 PlanInput，输出 PlanOutput；
//   - 策略层：分层 A*、电梯选择、绕行上限、可解释理由；
//   - 数据/工具层：代价模型、方位角/转弯计算、分段组装、参数读取。
//
// 关键设计：
//  1. 只读 GraphView，不复制整图、不持有图引用到返回之后；
//  2. 楼层内 A*，换层通过 ConnectorView 的大跨度转移表示，转移只在段边界；
//  3. 状态 = (站点, 上一条边)，用于转弯/掉头惩罚；启发式为欧氏下界；
//  4. 所有循环有上界（途经点、电梯、扩展节点），并尊重 ctx 取消。
package hierarchical

import (
	"context"
	"fmt"

	"github.com/qiuleping/RCS/internal/algo"
)

const (
	defMaxWaypoints   = 8
	defMaxExpansions  = 200000
	defMaxDetourRatio = 1.5
)

// Plugin 分层 A* 规划插件。
type Plugin struct{}

// New 创建插件实例。
func New() *Plugin { return &Plugin{} }

// Meta 实现 algo.Plugin。
func (p *Plugin) Meta() algo.Meta {
	return algo.Meta{Name: "plan-hierarchical-astar", Version: "1.0.0", Kind: algo.KindPathPlanner}
}

// Params 实现 algo.Plugin，字段与契约 4.6 对齐；maxExpansions 是实现内部的
// 搜索上界（契约 7.4 要求所有循环有上界），不属于契约可配置参数，故不在
// Params() 中声明。cacheTTLSec 属宿主参数，按裁定 G-10 也不在插件参数中声明。
func (p *Plugin) Params() []algo.ParamSpec {
	return []algo.ParamSpec{
		{Key: "lengthWeight", Type: "float", Default: 1.0, Min: algo.Float64(0), Max: algo.Float64(10), Title: "长度权重", HotReload: true},
		{Key: "timeWeight", Type: "float", Default: 1.0, Min: algo.Float64(0), Max: algo.Float64(10), Title: "时间权重", HotReload: true},
		{Key: "roadClassWeight", Type: "float", Default: 0.5, Min: algo.Float64(0), Max: algo.Float64(10), Title: "主干优先强度", HotReload: true},
		{Key: "congestionWeight", Type: "float", Default: 0.8, Min: algo.Float64(0), Max: algo.Float64(10), Title: "拥堵敏感度", HotReload: true},
		{Key: "turnWeight", Type: "float", Default: 0.3, Min: algo.Float64(0), Max: algo.Float64(10), Title: "转弯惩罚", HotReload: true},
		{Key: "elevatorWaitWeight", Type: "float", Default: 1.0, Min: algo.Float64(0), Max: algo.Float64(10), Title: "电梯等待权重", HotReload: true},
		{Key: "reverseWeight", Type: "float", Default: 5.0, Min: algo.Float64(0), Max: algo.Float64(20), Title: "掉头惩罚", HotReload: true},
		{Key: "maxDetourRatio", Type: "float", Default: defMaxDetourRatio, Min: algo.Float64(1), Max: algo.Float64(3), Title: "绕行上限（相对最短路）", Unit: "倍", HotReload: true},
		{Key: "maxWaypoints", Type: "int", Default: defMaxWaypoints, Min: algo.Float64(2), Max: algo.Float64(16), Title: "途经点上限", Unit: "个", HotReload: false},
	}
}

// Plan 实现 algo.PathPlannerPlugin。
func (p *Plugin) Plan(ctx context.Context, in *algo.PlanInput) (*algo.PlanOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("plan-hierarchical: 输入为空")
	}
	if in.Graph == nil {
		return nil, fmt.Errorf("plan-hierarchical: 缺少 GraphView")
	}
	maxWP := algo.ClampInt(algo.IntParam(in.Params, "maxWaypoints", defMaxWaypoints), 2, 16)
	if len(in.Waypoints) < 2 {
		return nil, fmt.Errorf("plan-hierarchical: 途经点少于 2 个")
	}
	if len(in.Waypoints) > maxWP {
		return nil, fmt.Errorf("plan-hierarchical: 途经点 %d 个超过上限 %d", len(in.Waypoints), maxWP)
	}
	// 契约 4.2：Budget 是本次规划的耗时预算；宿主另有 250ms 硬超时，
	// 这里取二者更严格者，使字段语义落地（ALG-013）。
	if in.Budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, in.Budget)
		defer cancel()
	}

	w := weightsOf(in)
	maxDetour := algo.FloatParam(in.Params, "maxDetourRatio", defMaxDetourRatio)
	maxExpand := defMaxExpansions

	// 契约 v1.2 / PH-10：全部途经点相同（含起点=终点）时返回单段零边路径，
	// 并给出 same_station 原因，不得落库空 Reasons。
	if allSameStations(in.Graph, in.Meta.MapID, in.Waypoints) {
		start := in.Waypoints[0].Station
		floor := start.FloorID
		if floor == 0 {
			if ref, ok := in.Graph.Station(start.StationID); ok {
				floor = ref.FloorID
			}
		}
		return &algo.PlanOutput{
			Segments: []algo.PlanSegment{{
				FloorID: floor, Stations: []string{start.StationID}, Edges: []string{},
			}},
			ElevatorChoices: []algo.ElevatorChoice{},
			Reasons: []algo.DecisionReason{{
				Code:    algo.PlanReasonSameStation,
				Message: "起点与终点相同，无需移动",
			}},
			Meta: map[string]any{
				"algorithm":  "hierarchical_astar",
				"legs":       0,
				"expanded":   0,
				"mapVersion": in.Meta.MapVersion,
				"maxDetour":  maxDetour,
			},
		}, nil
	}

	cm := costModel{
		w:        w,
		typeCode: in.Vehicle.TypeCode,
		maxSpeed: in.Vehicle.MaxSpeedMPS,
		graph:    in.Graph,
		dynamic:  in.Dynamic,
	}
	elevators := make(map[string]algo.ElevatorOption, len(in.Elevators))
	for _, e := range in.Elevators {
		elevators[e.ElevatorID] = e
	}

	steps := make([]pathStep, 0, 64)
	reasons := make([]algo.DecisionReason, 0, 4)
	expandedTotal := 0
	legs := 0

	for i := 0; i+1 < len(in.Waypoints); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		from := in.Waypoints[i].Station.StationID
		to := in.Waypoints[i+1].Station.StationID
		if err := ensureElevatorFor(in, from, to); err != nil {
			return nil, err
		}
		leg, err := runSearch(ctx, in, cm, elevators, from, to, maxExpand)
		if err != nil {
			return nil, err
		}
		legs++
		expandedTotal += leg.expanded

		// 绕行上限：仅在路径确实为避拥堵/走分支时复核，避免每腿双倍搜索。
		if maxDetour > 1 && (leg.hasCongestion || leg.hasBranch) {
			base := cm
			base.w = algo.PlanWeights{Length: 1}
			shortest, berr := runSearch(ctx, in, base, elevators, from, to, maxExpand)
			if berr == nil && shortest.length > 0 && leg.length > maxDetour*shortest.length {
				altW := cm
				altW.w = cm.w
				altW.w.Congestion = 0
				altW.w.RoadClass = 0
				alt, aerr := runSearch(ctx, in, altW, elevators, from, to, maxExpand)
				if aerr == nil && alt.length < leg.length && alt.length <= maxDetour*shortest.length {
					reasons = appendReason(reasons, algo.DecisionReason{
						Code:    algo.PlanReasonDetourCongestion,
						Message: fmt.Sprintf("为满足绕行上限 %.1f 倍，放弃拥堵绕行，改走较短路径", maxDetour),
						Detail:  map[string]any{"beforeM": round6(leg.length), "afterM": round6(alt.length), "shortestM": round6(shortest.length)},
					})
					leg = alt
				} else {
					// 契约 v1.3 detour_over_limit：重算后仍超限，保留代价更优者，
					// Detail 必须含 baselineLengthM/actualLengthM/maxDetourRatio。
					reasons = appendReason(reasons, algo.DecisionReason{
						Code:    algo.PlanReasonDetourOverLimit,
						Message: fmt.Sprintf("绕行 %.1f m 超过上限 %.1f 倍（基线 %.1f m），重算后仍超限，保留综合代价最优路径", leg.length, maxDetour, shortest.length),
						Detail: map[string]any{
							"baselineLengthM": round6(shortest.length),
							"actualLengthM":   round6(leg.length),
							"maxDetourRatio":  maxDetour,
						},
					})
				}
			}
		}
		if leg.hasCongestion {
			reasons = appendReason(reasons, algo.DecisionReason{
				Code:    algo.PlanReasonDetourCongestion,
				Message: fmt.Sprintf("路径经过拥堵/被占用路段，已按拥堵权重 %.1f 计入代价", w.Congestion),
			})
		}
		if len(steps) == 0 {
			steps = appendStepsChunk(steps, leg.steps)
		} else {
			steps = appendStepsChunk(steps, leg.steps[1:])
		}
	}

	segments, choices := buildSegments(steps, in.Graph)
	var totalCost, totalLen, totalEta float64
	for _, s := range segments {
		totalCost += s.Cost
		totalLen += s.LengthM
		totalEta += s.EtaSec
	}

	if mainLen, branchLen := classLengths(in.Graph, segments); mainLen > 0 {
		reasons = appendReason(reasons, algo.DecisionReason{
			Code:    algo.PlanReasonRoadClassPreferred,
			Message: fmt.Sprintf("主干优先：主干 %.1f m、分支 %.1f m，主干权重 %.1f", mainLen, branchLen, w.RoadClass),
			Detail:  map[string]any{"mainM": round6(mainLen), "branchM": round6(branchLen)},
		})
	}
	if avoided := avoidedCongestion(in, segments); avoided > 0 {
		reasons = appendReason(reasons, algo.DecisionReason{
			Code:    algo.PlanReasonDetourCongestion,
			Message: fmt.Sprintf("已避开 %d 条拥堵/被占用路段，按拥堵权重 %.1f 计入代价", avoided, w.Congestion),
			Detail:  map[string]any{"avoided": avoided},
		})
	}
	for _, ch := range choices {
		if n := availableElevators(in.Elevators, ch.FromFloor, ch.ToFloor); n > 1 {
			reasons = appendReason(reasons, algo.DecisionReason{
				Code:    algo.PlanReasonElevatorLowWait,
				Message: fmt.Sprintf("%d 部电梯可达 %dF→%dF，选择 %s（等待 %.0fs、乘梯 %.0fs）", n, ch.FromFloor, ch.ToFloor, ch.ElevatorID, ch.EstWaitSec, ch.EstRideSec),
				Detail:  map[string]any{"elevatorId": ch.ElevatorID, "candidates": n},
			})
		}
	}

	// ALG-011：契约 4.3 要求 Reasons ≥1。同站（零位移）路径没有主干/绕行/电梯
	// 可解释项，而契约 4.3 的 4 个合法 code 中没有“同站/零位移”，这里取
	// road_class_preferred 并在 message 中显式说明，避免空 Reasons。
	if len(reasons) == 0 {
		reasons = append(reasons, algo.DecisionReason{
			Code:    algo.PlanReasonRoadClassPreferred,
			Message: "起点与终点相同（同站），无需通行；主干/绕行/电梯择优均不适用",
		})
	}

	return &algo.PlanOutput{
		Segments:        segments,
		TotalCost:       round6(totalCost),
		LengthM:         round6(totalLen),
		EtaSec:          round6(totalEta),
		ElevatorChoices: choices,
		Reasons:         reasons,
		Meta: map[string]any{
			"algorithm":  "hierarchical_astar",
			"legs":       legs,
			"expanded":   expandedTotal,
			"mapVersion": in.Meta.MapVersion,
			"maxDetour":  maxDetour,
		},
	}, nil
}

func runSearch(ctx context.Context, in *algo.PlanInput, cm costModel, elevators map[string]algo.ElevatorOption, from, to string, maxExpand int) (searchResult, error) {
	s := &searcher{
		ctx:       ctx,
		cm:        cm,
		graph:     in.Graph,
		elevators: elevators,
		maxExpand: maxExpand,
		maxSpeed:  in.Vehicle.MaxSpeedMPS,
	}
	return s.run(from, to)
}

// weightsOf 权重优先级：PlanInput.Weights（>0 生效）> Params > 默认值。
func weightsOf(in *algo.PlanInput) algo.PlanWeights {
	w := algo.PlanWeights{
		Length: 1, Time: 1, RoadClass: 0.5, Congestion: 0.8,
		Turn: 0.3, ElevatorWait: 1, Reverse: 5,
	}
	if in.Weights.Length > 0 {
		w.Length = in.Weights.Length
	}
	if in.Weights.Time > 0 {
		w.Time = in.Weights.Time
	}
	if in.Weights.RoadClass > 0 {
		w.RoadClass = in.Weights.RoadClass
	}
	if in.Weights.Congestion > 0 {
		w.Congestion = in.Weights.Congestion
	}
	if in.Weights.Turn > 0 {
		w.Turn = in.Weights.Turn
	}
	if in.Weights.ElevatorWait > 0 {
		w.ElevatorWait = in.Weights.ElevatorWait
	}
	if in.Weights.Reverse > 0 {
		w.Reverse = in.Weights.Reverse
	}
	w.Length = algo.FloatParam(in.Params, "lengthWeight", w.Length)
	w.Time = algo.FloatParam(in.Params, "timeWeight", w.Time)
	w.RoadClass = algo.FloatParam(in.Params, "roadClassWeight", w.RoadClass)
	w.Congestion = algo.FloatParam(in.Params, "congestionWeight", w.Congestion)
	w.Turn = algo.FloatParam(in.Params, "turnWeight", w.Turn)
	w.ElevatorWait = algo.FloatParam(in.Params, "elevatorWaitWeight", w.ElevatorWait)
	w.Reverse = algo.FloatParam(in.Params, "reverseWeight", w.Reverse)
	return w
}

func classLengths(g algo.GraphView, segments []algo.PlanSegment) (main, branch float64) {
	for _, seg := range segments {
		for i, eid := range seg.Edges {
			for _, e := range g.EdgesFrom(seg.Stations[i]) {
				if e.EdgeID != eid {
					continue
				}
				if e.RoadClass == "main" {
					main += e.LengthM
				} else {
					branch += e.LengthM
				}
				break
			}
		}
	}
	return main, branch
}

// avoidedCongestion 统计当前动态快照中较严重拥堵、但未出现在路径上的边数。
func avoidedCongestion(in *algo.PlanInput, segments []algo.PlanSegment) int {
	if len(in.Dynamic.Congestion) == 0 {
		return 0
	}
	used := make(map[string]bool, 32)
	for _, seg := range segments {
		for _, eid := range seg.Edges {
			used[eid] = true
		}
	}
	n := 0
	for eid, c := range in.Dynamic.Congestion {
		if c >= 0.3 && !used[eid] {
			n++
		}
	}
	return n
}

// ensureElevatorFor 裁定 G-12：跨层腿在搜索前检查是否存在“有 ElevatorOption
// 且可用”的电梯；缺失视为不可用，全部不可用时返回 ErrNoPath("无可用电梯")。
func ensureElevatorFor(in *algo.PlanInput, from, to string) error {
	fromRef, ok := in.Graph.Station(from)
	if !ok {
		return nil // 由 runSearch 给出“起点站点不存在”
	}
	toRef, ok := in.Graph.Station(to)
	if !ok {
		return nil
	}
	if fromRef.FloorID == 0 || toRef.FloorID == 0 || fromRef.FloorID == toRef.FloorID {
		return nil
	}
	if usableElevatorFor(in, fromRef.FloorID, toRef.FloorID) {
		return nil
	}
	return &algo.NoPathError{
		Reason: "无可用电梯",
		Detail: map[string]string{"fromFloor": fmt.Sprint(fromRef.FloorID), "toFloor": fmt.Sprint(toRef.FloorID)},
	}
}

// usableElevatorFor 判断是否存在覆盖 from→to 且带有可用 ElevatorOption 的连接器。
func usableElevatorFor(in *algo.PlanInput, from, to int) bool {
	opts := make(map[string]algo.ElevatorOption, len(in.Elevators))
	for _, e := range in.Elevators {
		opts[e.ElevatorID] = e
	}
	for _, c := range in.Graph.Connectors() {
		if c.Type != "elevator" {
			continue
		}
		opt, ok := opts[c.ID]
		if !ok || elevatorUnavailable(opt.State) {
			continue
		}
		floors := opt.ServedFloors
		if len(floors) == 0 {
			for f := range c.Halls {
				floors = append(floors, f)
			}
		}
		if !containsInt(floors, from) || !containsInt(floors, to) {
			continue
		}
		if connectorStation(c, from) == "" || connectorStation(c, to) == "" {
			continue
		}
		return true
	}
	return false
}

func connectorStation(c algo.ConnectorView, floor int) string {
	if s := c.Halls[floor]; s != "" {
		return s
	}
	return c.Inside[floor]
}

func availableElevators(options []algo.ElevatorOption, from, to int) int {
	n := 0
	for _, e := range options {
		if elevatorUnavailable(e.State) {
			continue
		}
		if len(e.ServedFloors) == 0 || (containsInt(e.ServedFloors, from) && containsInt(e.ServedFloors, to)) {
			n++
		}
	}
	return n
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// allSameStations 判断全部途经点是否为同一站点。按契约 v1.3 以
// (mapId, stationId, floorId) 三元组判等，缺失字段回退 Meta/图快照，
// 避免跨层同名站点被误判为同站。
func allSameStations(g algo.GraphView, mapID string, wps []algo.Waypoint) bool {
	if len(wps) == 0 {
		return false
	}
	first := stationTriple(g, mapID, wps[0].Station)
	for _, wp := range wps[1:] {
		if stationTriple(g, mapID, wp.Station) != first {
			return false
		}
	}
	return true
}

type stationKey struct {
	mapID   string
	id      string
	floorID int
}

func stationTriple(g algo.GraphView, mapID string, ref algo.StationRef) stationKey {
	k := stationKey{mapID: ref.MapID, id: ref.StationID, floorID: ref.FloorID}
	if k.mapID == "" {
		k.mapID = mapID
	}
	if ref.StationID != "" {
		if st, ok := g.Station(ref.StationID); ok {
			if k.floorID == 0 {
				k.floorID = st.FloorID
			}
			if k.mapID == "" {
				k.mapID = st.MapID
			}
		}
	}
	return k
}

func appendReason(list []algo.DecisionReason, r algo.DecisionReason) []algo.DecisionReason {
	for _, x := range list {
		if x.Code == r.Code && x.Message == r.Message {
			return list
		}
	}
	if len(list) >= 10 {
		return list
	}
	return append(list, r)
}
