package hierarchical

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/qiuleping/RCS/internal/algo"
)

// transferInfo 一次电梯换层。
type transferInfo struct {
	elevatorID  string
	fromFloor   int
	toFloor     int
	hallStation string
	inStation   string
	waitSec     float64
	rideSec     float64
}

// pathStep 路径步骤。edgeID 为空且 transfer 非空表示换层。
type pathStep struct {
	station  string
	edgeID   string
	transfer *transferInfo
	cost     float64
	eta      float64
	length   float64
}

// searchResult 单腿搜索结果。
type searchResult struct {
	steps         []pathStep
	cost          float64
	eta           float64
	length        float64
	expanded      int
	hasCongestion bool
	hasBranch     bool
}

type parentLink struct {
	prevID    int
	edgeID    string
	cost      float64
	eta       float64
	length    float64
	transfer  *transferInfo
	congested bool
	branch    bool
}

// stateRec 站点状态。状态只含站点（O(V)），转弯/掉头惩罚使用到达该站点的
// 最优路径朝向；这是为达成 40ms/10k 站点预算的工程取舍，见说明文档。
type stateRec struct {
	station    string
	g          float64
	f          float64
	bearing    float64
	seen       bool
	closed     bool
	hasParent  bool
	hasBearing bool
	parent     parentLink
}

type item struct {
	id int
	g  float64
	f  float64
}

// 分块常量：保证任意单次连续分配 <1MiB（契约 7.4 单对象上限）。
// stateRec 112B × 4096 ≈ 448KiB；pathStep 64B × 2048 = 128KiB。
const (
	stateChunkShift = 12
	stateChunkSize  = 1 << stateChunkShift
	stateChunkMask  = stateChunkSize - 1
	stepChunk       = 2048
	queueChunk      = 4096 // item 24B × 4096 ≈ 96KiB
)

// queue 手写二叉堆，避免 container/heap 的接口装箱开销。
// 排序：f 升序；f 相同按 g 降序（沿最优走廊深入，减少平台扩展）；再按状态 ID 稳定排序。
type queue struct {
	items []item
}

func (q *queue) len() int { return len(q.items) }

func (q *queue) less(i, j int) bool {
	a, b := q.items[i], q.items[j]
	if a.f != b.f {
		return a.f < b.f
	}
	if a.g != b.g {
		return a.g > b.g
	}
	return a.id < b.id
}

func (q *queue) push(it item) {
	// 按固定步长扩容：单次分配 ≤96KiB，避免大开放集下倍增产生 >1MiB 单对象。
	if len(q.items) == cap(q.items) {
		next := make([]item, len(q.items), cap(q.items)+queueChunk)
		copy(next, q.items)
		q.items = next
	}
	q.items = append(q.items, it)
	i := len(q.items) - 1
	for i > 0 {
		p := (i - 1) / 2
		if !q.less(i, p) {
			break
		}
		q.items[i], q.items[p] = q.items[p], q.items[i]
		i = p
	}
}

func (q *queue) pop() item {
	top := q.items[0]
	n := len(q.items) - 1
	q.items[0] = q.items[n]
	q.items = q.items[:n]
	i := 0
	for {
		l, r := 2*i+1, 2*i+2
		smallest := i
		if l < n && q.less(l, smallest) {
			smallest = l
		}
		if r < n && q.less(r, smallest) {
			smallest = r
		}
		if smallest == i {
			break
		}
		q.items[i], q.items[smallest] = q.items[smallest], q.items[i]
		i = smallest
	}
	return top
}

type searcher struct {
	ctx       context.Context
	cm        costModel
	graph     algo.GraphView
	elevators map[string]algo.ElevatorOption
	maxExpand int
	maxSpeed  float64
	goal      algo.StationRef

	buf []move

	ids         map[string]int
	stateChunks [][]stateRec
	nStates     int
	hcache      map[string]float64
	floorCache  map[string]int
	bearCache   map[string]float64
}

// move 一次状态转移。
type move struct {
	to        string
	edgeID    string
	transfer  *transferInfo
	cost      float64
	eta       float64
	length    float64
	bearing   float64
	congested bool
	branch    bool
}

// run 执行单腿分层 A*，返回完整步骤（含起点）。
func (s *searcher) run(start, goal string) (searchResult, error) {
	if _, ok := s.graph.Station(start); !ok {
		return searchResult{}, &algo.NoPathError{Reason: "起点站点不存在", Detail: map[string]string{"station": start}}
	}
	goalRef, ok := s.graph.Station(goal)
	if !ok {
		return searchResult{}, &algo.NoPathError{Reason: "终点站点不存在", Detail: map[string]string{"station": goal}}
	}
	if _, closed := s.cm.dynamic.ClosedStations[start]; closed {
		return searchResult{}, &algo.NoPathError{Reason: "起点站点已封锁，无连通路径", Detail: map[string]string{"station": start}}
	}
	s.goal = goalRef
	s.ids = make(map[string]int, 1024)
	s.nStates = 0
	s.hcache = make(map[string]float64, 1024)
	s.floorCache = make(map[string]int, 1024)
	s.bearCache = make(map[string]float64, 1024)

	startID := s.stateID(start)
	s.rec(startID).seen = true
	s.rec(startID).f = s.heuristic(start)
	q := &queue{items: make([]item, 0, 256)}
	q.push(item{id: startID, g: 0, f: s.rec(startID).f})
	expanded := 0

	for q.len() > 0 {
		cur := q.pop()
		rec := s.rec(cur.id)
		if rec.closed || cur.f > rec.f+1e-9 {
			continue
		}
		rec.closed = true
		station := rec.station
		if station == goal {
			return s.reconstruct(cur.id, expanded)
		}
		expanded++
		if expanded%256 == 0 {
			if err := s.ctx.Err(); err != nil {
				return searchResult{}, err
			}
		}
		if s.maxExpand > 0 && expanded > s.maxExpand {
			return searchResult{}, &algo.NoPathError{
				Reason: "搜索规模超过上限，未能完成路径搜索",
				Detail: map[string]string{"maxExpansions": fmt.Sprint(s.maxExpand)},
			}
		}
		g := rec.g
		prevBearing := rec.bearing
		hasPrev := rec.hasBearing
		prevCongested := rec.hasParent && rec.parent.congested
		prevBranch := rec.hasParent && rec.parent.branch
		moves := s.moves(station, prevBearing, hasPrev)
		for _, mv := range moves {
			nid := s.stateID(mv.to)
			ng := g + mv.cost
			if s.rec(nid).seen && ng >= s.rec(nid).g-1e-12 {
				continue
			}
			nf := ng + s.heuristic(mv.to)
			nrec := s.rec(nid)
			nrec.seen = true
			nrec.g = ng
			nrec.f = nf
			nrec.bearing = mv.bearing
			nrec.hasBearing = true
			nrec.hasParent = true
			nrec.parent = parentLink{
				prevID:    cur.id,
				edgeID:    mv.edgeID,
				cost:      mv.cost,
				eta:       mv.eta,
				length:    mv.length,
				transfer:  mv.transfer,
				congested: mv.congested || prevCongested,
				branch:    mv.branch || prevBranch,
			}
			q.push(item{id: nid, g: ng, f: nf})
		}
	}
	return searchResult{}, &algo.NoPathError{Reason: "无可达路径（不连通或被封锁）", Detail: map[string]string{"from": start, "to": goal}}
}

// stateID 分配状态下标；状态按 4096 个一块存放，单次分配 ≈448KiB。
func (s *searcher) stateID(station string) int {
	if id, ok := s.ids[station]; ok {
		return id
	}
	id := s.nStates
	s.nStates++
	s.ids[station] = id
	chunk := id >> stateChunkShift
	if chunk >= len(s.stateChunks) {
		s.stateChunks = append(s.stateChunks, make([]stateRec, stateChunkSize))
	}
	*s.rec(id) = stateRec{station: station}
	return id
}

// rec 取状态记录；调用前须已由 stateID 创建，跨腿复用的块无需清零。
func (s *searcher) rec(id int) *stateRec {
	return &s.stateChunks[id>>stateChunkShift][id&stateChunkMask]
}

func (s *searcher) heuristic(station string) float64 {
	if h, ok := s.hcache[station]; ok {
		return h
	}
	st, ok := s.graph.Station(station)
	if !ok {
		return 0
	}
	dist := math.Hypot(st.X-s.goal.X, st.Y-s.goal.Y)
	speed := s.maxSpeed
	if speed <= 0 {
		speed = defaultEdgeSpeedMPS
	}
	h := s.cm.w.Length*dist + s.cm.w.Time*dist/speed
	s.hcache[station] = h
	return h
}

func (s *searcher) floorOf(station string) int {
	if f, ok := s.floorCache[station]; ok {
		return f
	}
	f := 0
	if st, ok := s.graph.Station(station); ok {
		f = st.FloorID
	}
	s.floorCache[station] = f
	return f
}

// moves 生成后继。真实边按静态/动态规则过滤；电梯换层单独展开。
func (s *searcher) moves(station string, prevBearing float64, hasPrev bool) []move {
	stFloor := s.floorOf(station)
	s.buf = s.buf[:0]
	for _, e := range s.graph.EdgesFrom(station) {
		if e.Direction == "oneway" && e.From != station {
			continue
		}
		// 双向边可能以反向形式出现在邻接表中，需要还原实际通行终点。
		reversed := e.From != station
		to := e.To
		if reversed {
			to = e.From
		}
		if f := s.floorOf(to); stFloor != 0 && f != 0 && f != stFloor {
			// v1.0 跨层只允许经电梯（PH-7），直连跨层边视为不可用。
			continue
		}
		cost, eta, length, ok := s.cm.edgeCost(e, prevBearing, hasPrev, reversed)
		if !ok {
			continue
		}
		b, ok := s.bearCache[e.EdgeID]
		if !ok {
			b = s.cm.bearing(e)
			s.bearCache[e.EdgeID] = b
		}
		if reversed {
			b += math.Pi
		}
		s.buf = append(s.buf, move{
			to:        to,
			edgeID:    e.EdgeID,
			cost:      cost,
			eta:       eta,
			length:    length,
			bearing:   b,
			congested: s.cm.dynamic.Congestion[e.EdgeID] > 0 || s.cm.dynamic.LockedBy[e.EdgeID] != "",
			branch:    e.RoadClass != "main",
		})
	}
	s.buf = append(s.buf, s.elevatorMoves(station, stFloor)...)
	return s.buf
}

// elevatorMoves 展开电梯换层。仅当当前站点是该梯在本层的厅位或梯内位。
func (s *searcher) elevatorMoves(station string, floor int) []move {
	if floor == 0 {
		return nil
	}
	var out []move
	for _, c := range s.graph.Connectors() {
		if c.Type != "elevator" {
			continue
		}
		if c.Halls[floor] != station && c.Inside[floor] != station {
			continue
		}
		opt, found := s.elevators[c.ID]
		if !found {
			// 裁定 G-12：Elevators 缺失 = 不可用，禁止用默认等待/乘梯时间兜底。
			continue
		}
		if elevatorUnavailable(opt.State) {
			continue
		}
		optFloors := opt.ServedFloors
		for _, f := range servedFloors(c) {
			if f == floor {
				continue
			}
			// ALG-001：ElevatorOption.ServedFloors 非空时以它为准，必须同时服务
			// 当前层与目标层；否则该梯不能承载本段换层（PH-7 会拒绝）。
			if len(optFloors) > 0 && (!containsInt(optFloors, floor) || !containsInt(optFloors, f)) {
				continue
			}
			target := c.Halls[f]
			if target == "" {
				target = c.Inside[f]
			}
			if target == "" {
				continue
			}
			if _, ok := s.graph.Station(target); !ok {
				continue
			}
			// 裁定 G-12：兜底常量仅用于“电梯存在但估计值为 0”的补齐。
			wait, ride := opt.EstWaitSec, opt.EstRideSec
			if wait <= 0 {
				wait = defaultElevatorWaitSec
			}
			if ride <= 0 {
				ride = defaultElevatorRideSec
			}
			inside := c.Inside[f]
			if inside == "" {
				inside = target
			}
			hall := c.Halls[floor]
			if hall == "" {
				hall = station
			}
			out = append(out, move{
				to: target,
				transfer: &transferInfo{
					elevatorID:  c.ID,
					fromFloor:   floor,
					toFloor:     f,
					hallStation: hall,
					inStation:   inside,
					waitSec:     wait,
					rideSec:     ride,
				},
				cost: s.cm.w.Time*ride + s.cm.w.ElevatorWait*wait,
				eta:  wait + ride,
			})
		}
	}
	return out
}

func (s *searcher) reconstruct(goalID int, expanded int) (searchResult, error) {
	res := searchResult{expanded: expanded}
	steps := make([]pathStep, 0, stepChunk)
	cur := goalID
	rec := *s.rec(cur)
	res.hasCongestion = rec.hasParent && rec.parent.congested
	res.hasBranch = rec.hasParent && rec.parent.branch
	for rec.hasParent {
		p := rec.parent
		steps = appendStepChunk(steps, pathStep{
			station:  rec.station,
			edgeID:   p.edgeID,
			transfer: p.transfer,
			cost:     p.cost,
			eta:      p.eta,
			length:   p.length,
		})
		res.cost += p.cost
		res.eta += p.eta
		res.length += p.length
		cur = p.prevID
		rec = *s.rec(cur)
	}
	// 追加起点（无入边）
	steps = appendStepChunk(steps, pathStep{station: rec.station})
	// 反转，使首元素为起点
	for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
		steps[i], steps[j] = steps[j], steps[i]
	}
	steps[0].cost, steps[0].eta, steps[0].length = 0, 0, 0
	steps[0].edgeID = ""
	steps[0].transfer = nil
	res.steps = steps
	return res, nil
}

// appendStepChunk 按固定步长扩容，避免 append 倍增产生超过 1MiB 的单对象。
func appendStepChunk(steps []pathStep, st pathStep) []pathStep {
	if len(steps) == cap(steps) {
		next := make([]pathStep, len(steps), cap(steps)+stepChunk)
		copy(next, steps)
		steps = next
	}
	return append(steps, st)
}

// appendStepsChunk 逐个追加，保证目标切片单次分配同样受 stepChunk 约束。
func appendStepsChunk(dst, src []pathStep) []pathStep {
	for _, st := range src {
		dst = appendStepChunk(dst, st)
	}
	return dst
}

func servedFloors(c algo.ConnectorView) []int {
	if len(c.ServedFloors) > 0 {
		floors := make([]int, len(c.ServedFloors))
		copy(floors, c.ServedFloors)
		sort.Ints(floors)
		return floors
	}
	floors := make([]int, 0, len(c.Halls))
	for f := range c.Halls {
		floors = append(floors, f)
	}
	sort.Ints(floors)
	return floors
}

func elevatorUnavailable(state string) bool {
	return state == algo.ElevatorStateFault || state == algo.ElevatorStateOffline || state == algo.ElevatorStateDisabled
}
