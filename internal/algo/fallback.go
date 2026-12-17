package algo

import (
	"fmt"
	"sort"
)

// 内置 fallback 与插件实现相互独立（algorithm-contracts 8）。
//
// fallback 输出同样必须通过 Validate* 校验：宿主在降级后先校验再采纳，
// 校验失败视为“内置实现也无法给出合法决策”，该周期不决策（保持原状态）。

const (
	// fallbackETASec 无 TravelTimeFn 或查询失败时的默认 ETA（秒）。
	fallbackETASec = 60.0
	// fallbackElevatorWaitSec / fallbackElevatorRideSec 仅用于电梯存在但
	// 估计值为 0 的补齐（裁定 G-12）；缺失电梯一律不可用。
	fallbackElevatorWaitSec = 15.0
	fallbackElevatorRideSec = 10.0
	// fallbackRetryAfterMs 降级管制的拒绝重试间隔。
	fallbackRetryAfterMs = 300
)

// defaultDispatch 契约 8 默认派单：ETA + 0.3×队列 + 0.2×(100-电量) 最小。
func defaultDispatch(in *DispatchInput) (*DispatchOutput, error) {
	if len(in.Candidates) == 0 {
		return &DispatchOutput{Reason: "无满足条件的车辆: 候选集为空"}, nil
	}
	scores := make([]CandidateScore, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		eta := fallbackETASec
		if in.Map.TravelTimeFn != nil {
			if v, ok := in.Map.TravelTimeFn(c.Position, in.Task.FirstStation); ok && v >= 0 {
				eta = v
			}
		}
		queuePenalty := 0.3 * float64(c.QueueLen)
		batteryMiss := 0.2 * float64(100-c.Battery)
		if c.Battery > 100 {
			batteryMiss = 0
		}
		// 一致取最小，故 Score 存负值供降序排序；不含时间相关项，保证可复现。
		score := -(eta + queuePenalty + batteryMiss)
		scores = append(scores, CandidateScore{
			VehicleID: c.VehicleID,
			Score:     score,
			ETA:       eta,
			Breakdown: map[string]float64{"eta": -eta, "queue": queuePenalty, "batteryMiss": batteryMiss},
		})
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score != scores[j].Score {
			return scores[i].Score > scores[j].Score
		}
		return scores[i].VehicleID < scores[j].VehicleID
	})
	if len(scores) > 20 {
		// 契约 3.3：Ranked 最多 20 条。
		scores = scores[:20]
	}
	best := scores[0]
	queueLen, battery := 0, 0
	for _, c := range in.Candidates {
		if c.VehicleID == best.VehicleID {
			queueLen, battery = c.QueueLen, c.Battery
			break
		}
	}
	return &DispatchOutput{
		VehicleID: best.VehicleID,
		Ranked:    scores,
		Reason: fmt.Sprintf("默认最近可用车策略：ETA %.1fs、队列 %d 辆、电量 %d%%，综合代价最低",
			best.ETA, queueLen, battery),
	}, nil
}

// defaultPlan 契约 8 默认路径：仅按长度代价搜索最短路，跨层按 4.3.1 分段并
// 使用宿主提供的 ElevatorOption（缺失=不可用，裁定 G-12）。
func defaultPlan(in *PlanInput) (*PlanOutput, error) {
	if in.Graph == nil || len(in.Waypoints) < 2 {
		return nil, fmt.Errorf("规划输入不完整")
	}
	// 契约 v1.2 / PH-10：全部途经点相同 → 单段零边 + same_station。
	if sameStations(in.Graph, in.Meta.MapID, in.Waypoints) {
		start := in.Waypoints[0].Station
		return &PlanOutput{
			Segments:        []PlanSegment{{FloorID: floorOf(in.Graph, start), Stations: []string{start.StationID}, Edges: []string{}}},
			ElevatorChoices: []ElevatorChoice{},
			Reasons: []DecisionReason{{
				Code:    PlanReasonSameStation,
				Message: "起点与终点相同，无需移动",
			}},
		}, nil
	}
	speed := in.Vehicle.MaxSpeedMPS
	if speed <= 0 {
		speed = 1.5
	}
	out := &PlanOutput{
		Reasons: []DecisionReason{{
			Code:    PlanReasonRoadClassPreferred,
			Message: "内置降级最短路：仅按长度代价搜索，未启用主干/拥堵/电梯等待权重",
		}},
	}
	for i := 0; i+1 < len(in.Waypoints); i++ {
		segs, choices, err := fallbackLeg(in, in.Waypoints[i].Station, in.Waypoints[i+1].Station, speed)
		if err != nil {
			return nil, err
		}
		out.Segments = append(out.Segments, segs...)
		out.ElevatorChoices = append(out.ElevatorChoices, choices...)
	}
	for _, s := range out.Segments {
		out.TotalCost += s.Cost
		out.LengthM += s.LengthM
		out.EtaSec += s.EtaSec
	}
	return out, nil
}

// fallbackLeg 规划一段（可能跨层）路径。
func fallbackLeg(in *PlanInput, a, b StationRef, speed float64) ([]PlanSegment, []ElevatorChoice, error) {
	af, bf := floorOf(in.Graph, a), floorOf(in.Graph, b)
	if af == bf || af == 0 || bf == 0 {
		p, ok := shortestPath(in.Graph, a.StationID, b.StationID, in.Vehicle.TypeCode, speed, in.Dynamic)
		if !ok {
			return nil, nil, &NoPathError{Reason: "无连通路径",
				Detail: map[string]string{"from": a.StationID, "to": b.StationID}}
		}
		return []PlanSegment{{
			FloorID: af, Stations: p.stations, Edges: p.edges,
			Cost: p.cost, LengthM: p.length, EtaSec: p.eta,
		}}, nil, nil
	}

	opts := make(map[string]ElevatorOption, len(in.Elevators))
	for _, e := range in.Elevators {
		opts[e.ElevatorID] = e
	}
	var best *fallbackLift
	for _, c := range in.Graph.Connectors() {
		if c.Type != "elevator" {
			continue
		}
		opt, ok := opts[c.ID]
		if !ok || elevatorUnavailable(opt.State) {
			continue // 裁定 G-12：缺失 = 不可用
		}
		// ALG-001：ElevatorOption.ServedFloors 非空时必须覆盖起止两层。
		if len(opt.ServedFloors) > 0 && (!containsInt(opt.ServedFloors, af) || !containsInt(opt.ServedFloors, bf)) {
			continue
		}
		depart, departVia := c.Halls[af], "elevator_hall"
		if depart == "" {
			depart, departVia = c.Inside[af], "elevator_inside"
		}
		arrive, arriveVia := c.Inside[bf], "elevator_inside"
		if arrive == "" {
			arrive, arriveVia = c.Halls[bf], "elevator_hall"
		}
		if depart == "" || arrive == "" {
			continue
		}
		p1, ok := shortestPath(in.Graph, a.StationID, depart, in.Vehicle.TypeCode, speed, in.Dynamic)
		if !ok {
			continue
		}
		p2, ok := shortestPath(in.Graph, arrive, b.StationID, in.Vehicle.TypeCode, speed, in.Dynamic)
		if !ok {
			continue
		}
		wait, ride := opt.EstWaitSec, opt.EstRideSec
		if wait <= 0 {
			wait = fallbackElevatorWaitSec
		}
		if ride <= 0 {
			ride = fallbackElevatorRideSec
		}
		score := p1.length + p2.length + wait + ride
		if best == nil || score < best.score || (score == best.score && c.ID < best.id) {
			best = &fallbackLift{
				id: c.ID, opt: opt, depart: depart, arrive: arrive,
				departVia: departVia, arriveVia: arriveVia,
				p1: p1, p2: p2, wait: wait, ride: ride, score: score,
			}
		}
	}
	if best == nil {
		return nil, nil, &NoPathError{Reason: "无可用电梯",
			Detail: map[string]string{"fromFloor": fmt.Sprint(af), "toFloor": fmt.Sprint(bf)}}
	}
	segs := []PlanSegment{
		{
			FloorID: af, Stations: best.p1.stations, Edges: best.p1.edges, ExitVia: best.departVia,
			Cost: best.p1.cost, LengthM: best.p1.length, EtaSec: best.p1.eta,
		},
		{
			// 契约 4.3.1-4：电梯等待与乘梯计入进入段。
			FloorID: bf, Stations: best.p2.stations, Edges: best.p2.edges, EnterVia: best.arriveVia,
			Cost: best.p2.cost + best.wait + best.ride, LengthM: best.p2.length,
			EtaSec: best.p2.eta + best.wait + best.ride,
		},
	}
	choices := []ElevatorChoice{{
		ElevatorID: best.id, FromFloor: af, ToFloor: bf,
		HallStation: best.depart, InsideStation: best.arrive,
		EstWaitSec: best.wait, EstRideSec: best.ride,
		Reason: "降级最短路：选择等待+乘梯+步行最短的可用电梯",
	}}
	return segs, choices, nil
}

type fallbackLift struct {
	id        string
	opt       ElevatorOption
	depart    string
	arrive    string
	departVia string
	arriveVia string
	p1        legPath
	p2        legPath
	wait      float64
	ride      float64
	score     float64
}

// legPath 单层最短路结果。
type legPath struct {
	stations []string
	edges    []string
	cost     float64
	length   float64
	eta      float64
}

// shortestPath 按长度×CostWeight 求最短路；不连通返回 false。
func shortestPath(g GraphView, from, to, vtype string, speed float64, dyn DynamicView) (legPath, bool) {
	if from == to {
		return legPath{stations: []string{from}}, true
	}
	if _, closed := dyn.ClosedStations[from]; closed {
		return legPath{}, false
	}
	dist := map[string]float64{from: 0}
	prev := make(map[string]string)
	prevEdge := make(map[string]string)
	prevLen := make(map[string]float64)
	prevEta := make(map[string]float64)
	done := make(map[string]bool)
	frontier := []string{from}
	for len(frontier) > 0 {
		best := 0
		for i := range frontier {
			if dist[frontier[i]] < dist[frontier[best]] {
				best = i
			}
		}
		cur := frontier[best]
		frontier = append(frontier[:best], frontier[best+1:]...)
		if done[cur] {
			continue
		}
		done[cur] = true
		if cur == to {
			break
		}
		for _, e := range g.EdgesFrom(cur) {
			if _, closed := dyn.ClosedEdges[e.EdgeID]; closed {
				continue
			}
			if _, closed := dyn.ClosedStations[e.To]; closed {
				continue
			}
			if len(e.AllowedTypes) > 0 && !containsString(e.AllowedTypes, vtype) {
				continue
			}
			if types := dyn.ForbiddenTypes[e.EdgeID]; len(types) > 0 && containsString(types, vtype) {
				continue
			}
			weight := e.CostWeight
			if weight <= 0 {
				weight = 1
			}
			sp := speed
			if v, ok := e.SpeedByType[vtype]; ok && v > 0 {
				sp = v
			}
			if sp <= 0 {
				sp = 1.5
			}
			nd := dist[cur] + e.LengthM*weight
			if old, ok := dist[e.To]; !ok || nd < old {
				dist[e.To] = nd
				prev[e.To] = cur
				prevEdge[e.To] = e.EdgeID
				prevLen[e.To] = e.LengthM
				prevEta[e.To] = e.LengthM / sp
				frontier = append(frontier, e.To)
			}
		}
	}
	if _, ok := dist[to]; !ok {
		return legPath{}, false
	}
	var stations []string
	var edges []string
	var length, eta float64
	for cur := to; ; {
		stations = append(stations, cur)
		if cur == from {
			break
		}
		edges = append(edges, prevEdge[cur])
		length += prevLen[cur]
		eta += prevEta[cur]
		cur = prev[cur]
		if len(stations) > 100000 {
			return legPath{}, false
		}
	}
	for i, j := 0, len(stations)-1; i < j; i, j = i+1, j-1 {
		stations[i], stations[j] = stations[j], stations[i]
	}
	for i, j := 0, len(edges)-1; i < j; i, j = i+1, j-1 {
		edges[i], edges[j] = edges[j], edges[i]
	}
	return legPath{stations: stations, edges: edges, cost: dist[to], length: length, eta: eta}, true
}

// defaultTraffic 契约 8 默认管制：优先级 + FIFO + 超时回退，保守授权。
//
// 与插件保持相同不变量：同批次被释放的锁不再授权（TH-9）、不授权被他人持有
// 且未过期的锁（TH-8）、容量与路口互斥（TH-3/TH-5）、租约单源取 Policy（TH-6）。
func defaultTraffic(in *TrafficInput) *TrafficOutput {
	n := len(in.Contenders)
	out := &TrafficOutput{
		Grants:    make([]Grant, 0, n),
		Denials:   make([]Denial, 0, n),
		Yields:    make([]Yield, 0),
		Rollbacks: make([]Rollback, 0),
		Deadlocks: make([]DeadlockResolution, 0),
		Reasons:   make(map[string]string, n),
	}
	now := in.Meta.Now
	maxLease := in.Policy.MaxLeaseMs
	if maxLease <= 0 {
		maxLease = 5000
	}
	rollbackMs := in.Policy.MaxWaitBeforeRollbackMs
	if rollbackMs <= 0 {
		rollbackMs = 60000
	}

	holders := make(map[string][]LockHolder, len(in.Locks.Owners))
	for key, list := range in.Locks.Owners {
		active := make([]LockHolder, 0, len(list))
		for _, h := range list {
			if h.LeaseUntil.IsZero() || now.IsZero() || h.LeaseUntil.After(now) {
				active = append(active, h)
			}
		}
		if len(active) > 0 {
			holders[key] = active
		}
	}

	order := make([]AccessRequest, len(in.Contenders))
	copy(order, in.Contenders)
	sort.SliceStable(order, func(i, j int) bool {
		ri, rj := priorityRank(order[i].Priority), priorityRank(order[j].Priority)
		if ri != rj {
			return ri < rj
		}
		if order[i].WaitedMs != order[j].WaitedMs {
			return order[i].WaitedMs > order[j].WaitedMs
		}
		return order[i].VehicleID < order[j].VehicleID
	})

	// TH-9：先标记本批次将释放的锁。
	released := make(map[string]bool, n)
	for _, c := range order {
		if c.WaitedMs >= int64(rollbackMs) {
			for _, l := range c.Held {
				released[l.Type+"/"+l.Key] = true
			}
		}
	}

	used := make(map[string]*lockUse, len(in.Contenders))
	for _, c := range order {
		if c.WaitedMs >= int64(rollbackMs) {
			out.Rollbacks = append(out.Rollbacks, Rollback{
				VehicleID: c.VehicleID,
				ToStation: c.Position.StationID,
				Release:   append([]LockRef(nil), c.Held...),
				Reason:    "降级管制：等待超过回退阈值，回退到安全位并释放占用",
			})
			out.Reasons[c.VehicleID] = "降级管制：等待超时回退"
			continue
		}
		blockIdx, code := -1, ""
		for i, l := range c.Requested {
			if released[l.Type+"/"+l.Key] {
				blockIdx, code = i, DenialResourceBusy
				break
			}
			if blocked, why := fallbackConflict(in, holders, used, c.VehicleID, l); blocked {
				blockIdx, code = i, why
				break
			}
		}
		if blockIdx >= 0 {
			out.Denials = append(out.Denials, Denial{
				VehicleID: c.VehicleID, Lock: c.Requested[blockIdx],
				Reason: code, RetryAfterMs: fallbackRetryAfterMs,
			})
			out.Reasons[c.VehicleID] = fmt.Sprintf("降级管制：锁 %s 暂不可用（%s），稍后重试", c.Requested[blockIdx].Key, code)
			continue
		}
		locks := append([]LockRef(nil), c.Requested...)
		out.Grants = append(out.Grants, Grant{
			VehicleID: c.VehicleID, Locks: locks, LeaseMs: maxLease,
			Reason: "降级管制：优先级+FIFO，授予全部空闲请求路权",
		})
		for _, l := range locks {
			u := used[l.Key]
			if u == nil {
				u = &lockUse{}
				used[l.Key] = u
			}
			u.count++
			if l.Mode == LockModeExclusive {
				u.exclusive = true
			}
		}
		out.Reasons[c.VehicleID] = "降级管制：获得请求路权"
	}
	return out
}

type lockUse struct {
	count     int
	exclusive bool
}

// fallbackConflict 判断请求锁是否与现有持有者/本批次已授权冲突。
func fallbackConflict(in *TrafficInput, holders map[string][]LockHolder, used map[string]*lockUse, vehicle string, l LockRef) (bool, string) {
	count := 0
	exclusive := false
	for _, h := range holders[l.Key] {
		if h.VehicleID == vehicle {
			continue
		}
		count++
		if h.Mode == LockModeExclusive {
			exclusive = true
		}
	}
	if u := used[l.Key]; u != nil {
		count += u.count
		exclusive = exclusive || u.exclusive
	}
	switch l.Type {
	case LockTypeElevator:
		cap := in.Policy.ElevatorCapacity[l.Key]
		if cap <= 0 {
			cap = 1
		}
		if l.Mode == LockModeExclusive && count > 0 {
			return true, DenialResourceBusy
		}
		if count+1 > cap {
			return true, DenialCapacityFull
		}
	case LockTypeArea:
		cap := in.Policy.AreaCapacity[l.Key]
		if cap <= 0 {
			return false, ""
		}
		if l.Mode == LockModeExclusive && count > 0 {
			return true, DenialResourceBusy
		}
		if count+1 > cap {
			return true, DenialCapacityFull
		}
	case LockTypeJunction:
		if in.Policy.JunctionExclusive && count > 0 {
			return true, DenialResourceBusy
		}
	default:
		if l.Mode == LockModeExclusive {
			if count > 0 {
				return true, DenialResourceBusy
			}
		} else if exclusive {
			return true, DenialResourceBusy
		}
	}
	return false, ""
}

// defaultCharging 契约 8 默认充电：三段阈值 + 最近可用桩。
func defaultCharging(in *ChargingInput) *ChargingOutput {
	v := in.Vehicle
	t := in.Thresholds
	if t.Force <= 0 {
		t.Force = 20
	}
	if t.Opportunity <= 0 {
		t.Opportunity = 60
	}
	if t.Target <= 0 {
		t.Target = 95
	}
	target := maxInt(t.Target, v.Battery+1)

	// 已在充电：达目标必须 wait（CH-8），否则继续充。
	if v.Charging {
		if v.Battery >= t.Target {
			return &ChargingOutput{Action: ChargeActionWait, TargetSOC: t.Target, Interruptible: true, Priority: 50,
				Reason: fmt.Sprintf("降级充电：电量 %d%% 已达目标 %d%%，等待宿主结束充电会话", v.Battery, t.Target)}
		}
		return &ChargingOutput{Action: ChargeActionNow, ChargerID: v.ChargerID, TargetSOC: target, Interruptible: false, Priority: 100,
			Reason: fmt.Sprintf("降级充电：继续充电，电量 %d%% 未达目标 %d%%", v.Battery, t.Target)}
	}

	if v.Battery <= t.Force {
		if ch, ok := bestCharger(in.Chargers, v, in.Policy.ReserveBattery); ok {
			return &ChargingOutput{Action: ChargeActionNow, ChargerID: ch.ResourceID, TargetSOC: target, Priority: 100,
				Reason: fmt.Sprintf("降级充电：电量 %d%% 低于强制阈值 %d%%，立即前往 %s 充电", v.Battery, t.Force, ch.ResourceID)}
		}
		return &ChargingOutput{Action: ChargeActionWait, TargetSOC: t.Target, Interruptible: true, Priority: 50,
			Reason: "降级充电：电量低于强制阈值但无可用充电桩，原地等待"}
	}
	if v.CurrentTask == nil && in.Policy.OpportunityEnabled && v.Battery < t.Opportunity {
		if ch, ok := bestCharger(in.Chargers, v, in.Policy.ReserveBattery); ok {
			if ch.QueueLen == 0 {
				return &ChargingOutput{Action: ChargeActionNow, ChargerID: ch.ResourceID, TargetSOC: target, Interruptible: true, Priority: 80,
					Reason: fmt.Sprintf("降级充电：空闲且电量 %d%% < 机会阈值 %d%%，前往 %s 补电", v.Battery, t.Opportunity, ch.ResourceID)}
			}
			if ch.QueueLen < in.Policy.MaxQueueLen {
				return &ChargingOutput{Action: ChargeActionQueue, ChargerID: ch.ResourceID, TargetSOC: t.Target, Interruptible: true, Priority: 60,
					Reason: fmt.Sprintf("降级充电：空闲且电量 %d%% < 机会阈值 %d%%，在 %s 排队（前方 %d 辆）", v.Battery, t.Opportunity, ch.ResourceID, ch.QueueLen)}
			}
		}
	}
	return &ChargingOutput{Action: ChargeActionKeep, TargetSOC: t.Target, Interruptible: true, Priority: 50,
		Reason: "降级充电：电量高于策略阈值，继续接任务"}
}

// bestCharger 选择可达且可用、综合 ETA+排队最短的充电桩（CH-6 预留电量过滤）。
func bestCharger(list []ChargerView, v ChargingVehicle, reserve int) (ChargerView, bool) {
	const drainPerSec = 0.01
	best := ChargerView{}
	bestScore := 0.0
	found := false
	for _, c := range list {
		switch c.State {
		case ChargerStateFault, ChargerStateOffline, ChargerStateDisabled:
			continue
		}
		arrive := float64(v.Battery) - c.EtaFromVehicleSec*drainPerSec
		if c.EtaFromVehicleSec > 0 && arrive < float64(reserve) {
			continue
		}
		score := c.EtaFromVehicleSec + float64(c.QueueLen)*60
		if !found || score < bestScore || (score == bestScore && c.ResourceID < best.ResourceID) {
			best, bestScore, found = c, score, true
		}
	}
	return best, found
}

// floorOf 解析站点楼层：优先取快照字段，回退到图访问器。
func floorOf(g GraphView, s StationRef) int {
	if s.FloorID != 0 {
		return s.FloorID
	}
	if st, ok := g.Station(s.StationID); ok {
		return st.FloorID
	}
	return 0
}

// elevatorUnavailable 判断电梯状态是否不可用。
func elevatorUnavailable(state string) bool {
	return state == ElevatorStateFault || state == ElevatorStateOffline || state == ElevatorStateDisabled
}

func priorityRank(p string) int {
	switch p {
	case PriorityHigh:
		return 0
	case PriorityNormal:
		return 1
	case PriorityLow:
		return 2
	default:
		return 3
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
