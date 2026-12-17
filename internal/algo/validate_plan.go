package algo

import (
	"math"
)

const costEpsilon = 1e-6

func nearEqual(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= costEpsilon*scale
}

// ValidatePlan 宿主侧校验（契约 4.4 PH-1～PH-9）。
func ValidatePlan(in *PlanInput, out *PlanOutput) error {
	if in == nil || out == nil {
		return invalid("2.5", "输入或输出为空")
	}
	if in.Graph == nil {
		return invalid("2.5", "缺少 GraphView")
	}
	if len(in.Waypoints) < 2 {
		return invalid("4.2", "Waypoints 少于 2 个")
	}
	if len(out.Segments) == 0 {
		return invalid("PH-5", "Segments 为空")
	}
	// PH-10 Reason：≥1 条且 code 在契约 4.3 白名单；全部途经点相同（按
	// (mapId, stationId, floorId) 三元组判等）时路径必须为单段零边并含
	// same_station，非全同不得含 same_station（契约 v1.3）。
	if len(out.Reasons) == 0 {
		return invalid("PH-10", "Reasons 至少 1 条")
	}
	hasSameStation := false
	for i, r := range out.Reasons {
		if !ValidPlanReason(r.Code) {
			return invalid("PH-10", "Reasons[%d] code %q 不在契约白名单内", i, r.Code)
		}
		if r.Code == PlanReasonSameStation {
			hasSameStation = true
		}
		if r.Code == PlanReasonDetourOverLimit {
			for _, key := range []string{"baselineLengthM", "actualLengthM", "maxDetourRatio"} {
				v, ok := r.Detail[key]
				if !ok {
					return invalid("PH-10", "detour_over_limit 缺少 Detail.%s", key)
				}
				if f, ok := toFloat(v); !ok || !finite(f) {
					return invalid("PH-10", "detour_over_limit 的 Detail.%s 非数值", key)
				}
			}
		}
		if err := validReason(r.Message); err != nil {
			return err
		}
	}
	allSame := sameStations(in.Graph, in.Meta.MapID, in.Waypoints)
	if allSame && !hasSameStation {
		return invalid("PH-10", "全部途经点相同但缺少 same_station 原因")
	}
	if !allSame && hasSameStation {
		return invalid("PH-10", "途经点并非全部相同，不得返回 same_station")
	}
	if allSame {
		// 4.3 same_station 结构：单段零边、无电梯选择、代价全 0。
		if len(out.Segments) != 1 {
			return invalid("PH-10", "同站路径必须为单段，实际 %d 段", len(out.Segments))
		}
		seg := out.Segments[0]
		if len(seg.Stations) != 1 || len(seg.Edges) != 0 {
			return invalid("PH-10", "同站路径必须为单站零边")
		}
		if math.Abs(seg.Cost) > costEpsilon || math.Abs(seg.EtaSec) > costEpsilon || math.Abs(seg.LengthM) > costEpsilon {
			return invalid("PH-10", "同站路径 Cost/EtaSec/LengthM 必须为 0")
		}
		if len(out.ElevatorChoices) != 0 {
			return invalid("PH-10", "同站路径不得有 ElevatorChoice")
		}
	}
	if !finite(out.TotalCost) || !finite(out.LengthM) || !finite(out.EtaSec) {
		return invalid("PH-9", "汇总数值非法")
	}

	var sumCost, sumLen, sumEta float64
	path := make([]string, 0, 16)
	pathFloor := make([]int, 0, 16)
	for si, seg := range out.Segments {
		if len(seg.Stations) == 0 {
			return invalid("PH-1", "Segment[%d] 无站点", si)
		}
		if len(seg.Edges) != len(seg.Stations)-1 {
			return invalid("PH-2", "Segment[%d] Edges %d 与 Stations %d 不匹配", si, len(seg.Edges), len(seg.Stations))
		}
		if !finite(seg.Cost) || !finite(seg.EtaSec) || !finite(seg.LengthM) ||
			seg.Cost < 0 || seg.EtaSec < 0 || seg.LengthM < 0 {
			return invalid("PH-9", "Segment[%d] 数值非法", si)
		}
		if !validEnterExit(seg.EnterVia) || !validEnterExit(seg.ExitVia) {
			return invalid("4.3", "Segment[%d] EnterVia/ExitVia 枚举越界", si)
		}
		for i, id := range seg.Stations {
			st, ok := in.Graph.Station(id)
			if !ok {
				return invalid("PH-1", "站点 %q 不存在于 MapVersion %d", id, in.Meta.MapVersion)
			}
			if reason, closed := in.Dynamic.ClosedStations[id]; closed {
				return invalid("PH-3", "站点 %q 已封锁：%s", id, reason)
			}
			if st.FloorID != 0 && st.FloorID != seg.FloorID {
				return invalid("PH-1", "站点 %q 楼层 %d 与段楼层 %d 不一致", id, st.FloorID, seg.FloorID)
			}
			if i == 0 && len(path) > 0 && path[len(path)-1] == id {
				// 跨段衔接站点重复只保留一次，便于端点与途经点校验。
				continue
			}
			path = append(path, id)
			pathFloor = append(pathFloor, seg.FloorID)
		}
		for i, eid := range seg.Edges {
			from := seg.Stations[i]
			to := seg.Stations[i+1]
			edge, ok := findEdge(in.Graph.EdgesFrom(from), eid)
			if !ok {
				return invalid("PH-2", "边 %q 不在 %q 的出边中", eid, from)
			}
			if edge.To != to {
				// 双向边允许以反向形式参与路径（邻接视图可能只保留原始方向）。
				reverseOK := edge.Direction == "bidirectional" && edge.From == to && edge.To == from
				if !reverseOK {
					return invalid("PH-2", "边 %q 连接 %q→%q，与期望 %q→%q 不符", eid, edge.From, edge.To, from, to)
				}
			}
			if edge.Direction == "oneway" && edge.From != from {
				return invalid("PH-2", "边 %q 为单向，不得逆向通行", eid)
			}
			if reason, closed := in.Dynamic.ClosedEdges[eid]; closed {
				return invalid("PH-3", "边 %q 已封锁：%s", eid, reason)
			}
			if len(edge.AllowedTypes) > 0 && !containsString(edge.AllowedTypes, in.Vehicle.TypeCode) {
				return invalid("PH-4", "边 %q 不允许车型 %q", eid, in.Vehicle.TypeCode)
			}
			if types := in.Dynamic.ForbiddenTypes[eid]; len(types) > 0 && containsString(types, in.Vehicle.TypeCode) {
				return invalid("PH-4", "边 %q 动态禁行车型 %q", eid, in.Vehicle.TypeCode)
			}
		}
		sumCost += seg.Cost
		sumLen += seg.LengthM
		sumEta += seg.EtaSec
	}

	// PH-5 端点校验
	if path[0] != in.Waypoints[0].Station.StationID {
		return invalid("PH-5", "首站 %q 与 Waypoints[0] %q 不一致", path[0], in.Waypoints[0].Station.StationID)
	}
	last := in.Waypoints[len(in.Waypoints)-1]
	if path[len(path)-1] != last.Station.StationID {
		return invalid("PH-5", "末站 %q 与最后途经点 %q 不一致", path[len(path)-1], last.Station.StationID)
	}

	// PH-6 途经点顺序
	cursor := 0
	for _, wp := range in.Waypoints {
		found := false
		for i := cursor; i < len(path); i++ {
			if path[i] == wp.Station.StationID {
				cursor = i
				found = true
				break
			}
		}
		if !found {
			return invalid("PH-6", "途经点 %q 未按顺序出现在路径中", wp.Station.StationID)
		}
	}

	// PH-7 跨层必须经可用电梯，且服务楼层覆盖
	for si := 1; si < len(out.Segments); si++ {
		prev, next := out.Segments[si-1], out.Segments[si]
		if prev.FloorID == next.FloorID {
			continue
		}
		if prev.ExitVia == "" || next.EnterVia == "" {
			return invalid("PH-7", "段 %d→%d 跨层但缺少电梯标识", si-1, si)
		}
		choice, ok := findElevatorChoice(out.ElevatorChoices, prev.FloorID, next.FloorID)
		if !ok {
			return invalid("PH-7", "段 %d→%d 跨层但无 ElevatorChoice", si-1, si)
		}
		if !elevatorServes(in.Elevators, choice.ElevatorID, prev.FloorID, next.FloorID) {
			return invalid("PH-7", "电梯 %q 不可用或未服务 %d→%d", choice.ElevatorID, prev.FloorID, next.FloorID)
		}
		if !servicesFloorByStation(in.Graph, choice, prev, next) {
			return invalid("PH-7", "电梯 %q 的厅/梯内站点与路径段端点不符", choice.ElevatorID)
		}
	}

	// PH-9 汇总一致性
	if !nearEqual(sumCost, out.TotalCost) {
		return invalid("PH-9", "TotalCost %.9f ≠ 段和 %.9f", out.TotalCost, sumCost)
	}
	if !nearEqual(sumLen, out.LengthM) {
		return invalid("PH-9", "LengthM %.9f ≠ 段和 %.9f", out.LengthM, sumLen)
	}
	if !nearEqual(sumEta, out.EtaSec) {
		return invalid("PH-9", "EtaSec %.9f ≠ 段和 %.9f", out.EtaSec, sumEta)
	}
	return nil
}

func validEnterExit(v string) bool {
	return v == "" || v == "elevator_hall" || v == "elevator_inside"
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func findEdge(edges []EdgeView, id string) (EdgeView, bool) {
	for _, e := range edges {
		if e.EdgeID == id {
			return e, true
		}
	}
	return EdgeView{}, false
}

func findElevatorChoice(choices []ElevatorChoice, from, to int) (ElevatorChoice, bool) {
	for _, c := range choices {
		if c.FromFloor == from && c.ToFloor == to {
			return c, true
		}
	}
	return ElevatorChoice{}, false
}

func elevatorServes(options []ElevatorOption, id string, from, to int) bool {
	for _, e := range options {
		if e.ElevatorID != id {
			continue
		}
		if e.State == ElevatorStateFault || e.State == ElevatorStateOffline || e.State == ElevatorStateDisabled {
			return false
		}
		if len(e.ServedFloors) > 0 && (!containsInt(e.ServedFloors, from) || !containsInt(e.ServedFloors, to)) {
			return false
		}
		return true
	}
	// 裁定 G-12：Elevators 缺失 = 不可用（unknown ≠ available）。
	return false
}

// servicesFloorByStation 校验电梯选择的厅/梯内站点与相邻段端点一致。
// 段端点允许是该层厅位或梯内位（宿主地图可能只建其中一种）。
func servicesFloorByStation(g GraphView, c ElevatorChoice, prev, next PlanSegment) bool {
	prevLast := prev.Stations[len(prev.Stations)-1]
	nextFirst := next.Stations[0]
	return isConnectorStation(g, c.ElevatorID, prev.FloorID, prevLast) &&
		isConnectorStation(g, c.ElevatorID, next.FloorID, nextFirst)
}

func isConnectorStation(g GraphView, elevatorID string, floor int, stationID string) bool {
	for _, c := range g.Connectors() {
		if c.Type != "elevator" || c.ID != elevatorID {
			continue
		}
		if c.Inside[floor] == stationID || c.Halls[floor] == stationID {
			return true
		}
	}
	return false
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// stationTriple 站点标识 (mapId, stationId, floorId)（契约 v1.3 same_station 判等口径）。
type stationTriple struct {
	mapID     string
	stationID string
	floorID   int
}

// stationTripleOf 解析站点三元组；缺失字段回退到 Meta/图快照，避免同一站点
// 因调用方省略 mapId/floorId 被误判为不同站或跨层同名站被误判为同站。
func stationTripleOf(g GraphView, mapID string, ref StationRef) stationTriple {
	t := stationTriple{mapID: ref.MapID, stationID: ref.StationID, floorID: ref.FloorID}
	if t.mapID == "" {
		t.mapID = mapID
	}
	if ref.StationID != "" {
		if st, ok := g.Station(ref.StationID); ok {
			if t.floorID == 0 {
				t.floorID = st.FloorID
			}
			if t.mapID == "" {
				t.mapID = st.MapID
			}
		}
	}
	return t
}

// sameStations 判断全部途经点是否为同一站点（按三元组判等）。
func sameStations(g GraphView, mapID string, wps []Waypoint) bool {
	if len(wps) == 0 {
		return false
	}
	first := stationTripleOf(g, mapID, wps[0].Station)
	for _, wp := range wps[1:] {
		if stationTripleOf(g, mapID, wp.Station) != first {
			return false
		}
	}
	return true
}

// toFloat 把 Detail 中的数值型值转成 float64。
func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}
