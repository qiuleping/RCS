package algo

import (
	"fmt"
	"math"
	"sort"
)

// 内置 fallback 与插件实现相互独立（algorithm-contracts 8）。

func defaultDispatch(in *DispatchInput) (*DispatchOutput, error) {
	if len(in.Candidates) == 0 {
		return &DispatchOutput{Reason: "无满足条件的车辆: 候选集为空"}, nil
	}
	safe := 15
	if v, ok := num(in.Params["minBattery"]); ok {
		safe = int(v)
	}
	now := in.Meta.Now
	targetArea := in.Task.FirstStation.AreaID
	pressure := func(areaID string) float64 {
		if areaID == "" {
			return 0
		}
		for _, a := range in.Map.Areas {
			if a.AreaID != areaID {
				continue
			}
			if a.Capacity <= 0 {
				return 0
			}
			return float64(a.Vehicles+1) / float64(a.Capacity)
		}
		return 0
	}
	scores := make([]CandidateScore, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		eta := 60.0
		if in.Map.TravelTimeFn != nil {
			if v, ok := in.Map.TravelTimeFn(c.Position, in.Task.FirstStation); ok {
				eta = v
			}
		}
		idle := 0.0
		if !now.IsZero() && !c.IdleSince.IsZero() {
			idle = now.Sub(c.IdleSince).Seconds()
			if idle < 0 {
				idle = 0
			}
		}
		areaID := c.AreaID
		if areaID == "" {
			areaID = c.Position.AreaID
		}
		areaPressure := pressure(targetArea)
		if areaID != "" && areaID != targetArea {
			areaPressure += pressure(areaID)
		}
		breakdown := map[string]float64{
			"eta":         -eta,
			"queue":       -0.3 * float64(c.QueueLen),
			"batteryMiss": 0.2 * float64(c.Battery-safe) / 100,
			"idle":        0.1 * math.Min(idle, 300) / 300,
			"areaBalance": -0.2 * areaPressure,
		}
		score := breakdown["eta"] + breakdown["queue"] + breakdown["batteryMiss"] + breakdown["idle"] + breakdown["areaBalance"]
		scores = append(scores, CandidateScore{VehicleID: c.VehicleID, Score: score, ETA: eta, Breakdown: breakdown})
	}
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].Score > scores[j].Score })
	best := scores[0]
	return &DispatchOutput{
		VehicleID: best.VehicleID,
		Ranked:    scores,
		Reason:    fmt.Sprintf("默认最近可用车策略: ETA %.1fs、队列惩罚 %.1f、电量 %d%%", best.ETA, -best.Breakdown["queue"], int(best.Breakdown["batteryMiss"]*500)),
	}, nil
}

func defaultPlan(in *PlanInput) (*PlanOutput, error) {
	if in.Graph == nil || len(in.Waypoints) < 2 {
		return nil, fmt.Errorf("规划输入不完整")
	}
	first := in.Waypoints[0].Station
	sameAll := true
	for _, wp := range in.Waypoints[1:] {
		if wp.Station.StationID != first.StationID || wp.Station.FloorID != first.FloorID || wp.Station.MapID != first.MapID {
			sameAll = false
			break
		}
	}
	if sameAll {
		return &PlanOutput{
			Segments: []PlanSegment{{FloorID: first.FloorID, Stations: []string{first.StationID}, Edges: []string{}}},
			Reasons:  []DecisionReason{{Code: PlanReasonSameStation, Message: "起点与终点相同，无需移动"}},
		}, nil
	}
	w := in.Weights
	if w.Length == 0 {
		w = PlanWeights{Length: 1, Time: 1, RoadClass: 0.5, Congestion: 0.8, Turn: 0.3, ElevatorWait: 1, Reverse: 5}
	}
	speed := in.Vehicle.MaxSpeedMPS
	if speed <= 0 {
		speed = 1.5
	}
	out := &PlanOutput{Reasons: []DecisionReason{{Code: PlanReasonRoadClassPreferred, Message: "使用内置最短路降级实现"}}}
	for i := 0; i+1 < len(in.Waypoints); i++ {
		a := in.Waypoints[i].Station
		b := in.Waypoints[i+1].Station
		seg, err := simplePath(in.Graph, a, b, in.Vehicle.TypeCode, speed, in.Dynamic)
		if err != nil {
			return nil, err
		}
		out.Segments = append(out.Segments, *seg)
	}
	for _, s := range out.Segments {
		out.TotalCost += s.Cost
		out.LengthM += s.LengthM
		out.EtaSec += s.EtaSec
	}
	return out, nil
}

func simplePath(g GraphView, a, b StationRef, vtype string, speed float64, dyn DynamicView) (*PlanSegment, error) {
	if a.FloorID == b.FloorID {
		stations, edges, cost, length, eta := dijkstra(g, a.StationID, b.StationID, vtype, speed, dyn)
		if len(stations) == 0 {
			return nil, fmt.Errorf("无连通路径: %s → %s", a.StationID, b.StationID)
		}
		return &PlanSegment{FloorID: a.FloorID, Stations: stations, Edges: edges, Cost: cost, LengthM: length, EtaSec: eta}, nil
	}
	// 跨层：经电梯连接器（厅 → 梯内位换层）
	for _, c := range g.Connectors() {
		fromHall, ok1 := c.Halls[a.FloorID]
		_, ok2 := c.Halls[b.FloorID]
		fromInside, ok3 := c.Inside[a.FloorID]
		toInside, ok4 := c.Inside[b.FloorID]
		if !(ok1 && ok2 && ok3 && ok4) {
			continue
		}
		s1, e1, c1, l1, t1 := dijkstra(g, a.StationID, fromHall, vtype, speed, dyn)
		if len(s1) == 0 {
			continue
		}
		s2, e2, c2, l2, t2 := dijkstra(g, toInside, b.StationID, vtype, speed, dyn)
		if len(s2) == 0 {
			continue
		}
		stations := append(append([]string{}, s1...), fromInside, toInside)
		stations = append(stations, s2[1:]...)
		edges := append(append([]string{}, e1...), "ELEV:"+c.ID)
		edges = append(edges, e2...)
		seg := &PlanSegment{FloorID: a.FloorID, Stations: stations, Edges: edges, EnterVia: "elevator_inside", ExitVia: "elevator_inside",
			Cost: c1 + c2 + 30, LengthM: l1 + l2, EtaSec: t1 + t2 + 30}
		return seg, nil
	}
	return nil, fmt.Errorf("无可用电梯连接 %dF → %dF", a.FloorID, b.FloorID)
}

func dijkstra(g GraphView, from, to, vtype string, speed float64, dyn DynamicView) ([]string, []string, float64, float64, float64) {
	if from == to {
		return []string{from}, nil, 0, 0, 0
	}
	dist := map[string]float64{from: 0}
	prev := map[string]string{}
	prevEdge := map[string]string{}
	done := map[string]bool{}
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
			if len(e.AllowedTypes) > 0 {
				ok := false
				for _, t := range e.AllowedTypes {
					if t == vtype {
						ok = true
						break
					}
				}
				if !ok {
					continue
				}
			}
			if _, closed := dyn.ClosedStations[e.To]; closed {
				continue
			}
			cost := e.LengthM * e.CostWeight
			nd := dist[cur] + cost
			if old, ok := dist[e.To]; !ok || nd < old {
				dist[e.To] = nd
				prev[e.To] = cur
				prevEdge[e.To] = e.EdgeID
				frontier = append(frontier, e.To)
			}
		}
	}
	if _, ok := dist[to]; !ok {
		return nil, nil, 0, 0, 0
	}
	stations := []string{to}
	edges := []string{}
	for cur := to; cur != from; {
		eid := prevEdge[cur]
		edges = append([]string{eid}, edges...)
		cur = prev[cur]
		stations = append([]string{cur}, stations...)
		if len(stations) > 100000 {
			return nil, nil, 0, 0, 0
		}
	}
	length := 0.0
	eta := 0.0
	seen := map[string]bool{}
	for _, eid := range edges {
		if seen[eid] {
			continue
		}
		seen[eid] = true
	}
	// 边属性通过访问器二次查询
	for _, eid := range edges {
		for _, st := range stations {
			for _, e := range g.EdgesFrom(st) {
				if e.EdgeID == eid {
					length += e.LengthM
					sp := speed
					if v, ok := e.SpeedByType[vtype]; ok && v > 0 {
						sp = v
					}
					eta += e.LengthM / sp
				}
			}
		}
	}
	return stations, edges, dist[to], length, eta
}

func defaultTraffic(in *TrafficInput) *TrafficOutput {
	out := &TrafficOutput{Grants: []Grant{}, Denials: []Denial{}, Yields: []Yield{}, Rollbacks: []Rollback{}, Deadlocks: []DeadlockResolution{}, Reasons: map[string]string{}}
	contenders := append([]AccessRequest(nil), in.Contenders...)
	sort.SliceStable(contenders, func(i, j int) bool {
		ri, rj := priorityRank(contenders[i].Priority), priorityRank(contenders[j].Priority)
		if ri != rj {
			return ri < rj
		}
		return contenders[i].WaitedMs > contenders[j].WaitedMs
	})
	owners := map[string]string{}
	for key, holders := range in.Locks.Owners {
		for _, h := range holders {
			if h.LeaseUntil.After(in.Meta.Now) {
				owners[key] = h.VehicleID
			}
		}
	}
	maxLease := in.Policy.MaxLeaseMs
	if maxLease <= 0 {
		maxLease = 5000
	}
	for _, c := range contenders {
		blocked := ""
		for _, l := range c.Requested {
			key := l.Type + "/" + l.Key
			if owner, ok := owners[key]; ok && owner != c.VehicleID && l.Mode == "exclusive" {
				blocked = key
				break
			}
		}
		if blocked != "" {
			retry := 300
			if in.Policy.MaxWaitBeforeRollbackMs > 0 && c.WaitedMs > int64(in.Policy.MaxWaitBeforeRollbackMs) {
				out.Rollbacks = append(out.Rollbacks, Rollback{VehicleID: c.VehicleID, ToStation: c.Position.StationID, Reason: "等待超时回退"})
				retry = 1000
			}
			out.Denials = append(out.Denials, Denial{VehicleID: c.VehicleID, Lock: LockRef{Type: "station", Key: blocked}, Reason: "resource_busy", RetryAfterMs: retry})
			out.Reasons[c.VehicleID] = "资源被占用，等待 " + blocked
			continue
		}
		for _, l := range c.Requested {
			owners[l.Type+"/"+l.Key] = c.VehicleID
		}
		out.Grants = append(out.Grants, Grant{VehicleID: c.VehicleID, Locks: c.Requested, LeaseMs: maxLease, Reason: "优先级+FIFO"})
		out.Reasons[c.VehicleID] = "获得路权"
	}
	return out
}

func defaultCharging(in *ChargingInput) *ChargingOutput {
	v := in.Vehicle
	t := in.Thresholds
	if v.Battery <= t.Force {
		if ch, ok := bestCharger(in.Chargers, v); ok {
			return &ChargingOutput{Action: "charge_now", ChargerID: ch.ResourceID, TargetSOC: maxInt(t.Target, v.Battery+1), Priority: 100,
				Reason: fmt.Sprintf("电量 %d%% 低于强制阈值 %d%%，立即充电", v.Battery, t.Force)}
		}
		return &ChargingOutput{Action: "wait", TargetSOC: t.Target, Reason: "电量低于强制阈值但无可用充电桩，等待调度"}
	}
	if v.CurrentTask == nil && in.Policy.OpportunityEnabled && v.Battery < t.Opportunity {
		if ch, ok := bestCharger(in.Chargers, v); ok {
			if ch.QueueLen < in.Policy.MaxQueueLen {
				return &ChargingOutput{Action: "queue", ChargerID: ch.ResourceID, TargetSOC: t.Target, Interruptible: true, Priority: 50,
					Reason: fmt.Sprintf("空闲且电量 %d%% < 机会充电阈值 %d%%，排队补电", v.Battery, t.Opportunity)}
			}
		}
	}
	return &ChargingOutput{Action: "keep_working", TargetSOC: t.Target, Reason: "电量高于策略阈值，继续接任务"}
}

func bestCharger(list []ChargerView, v ChargingVehicle) (ChargerView, bool) {
	best := ChargerView{}
	found := false
	for _, c := range list {
		switch c.State {
		case "fault", "offline", "disabled":
			continue
		}
		if !found || c.EtaFromVehicleSec+float64(c.QueueLen)*60 < best.EtaFromVehicleSec+float64(best.QueueLen)*60 {
			best, found = c, true
		}
	}
	return best, found
}

func priorityRank(p string) int {
	switch p {
	case "high":
		return 0
	case "normal":
		return 1
	case "low":
		return 2
	default:
		return 3
	}
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case jsonNumber:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

type jsonNumber interface{ Float64() (float64, error) }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
