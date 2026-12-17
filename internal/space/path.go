package space

import (
	"container/heap"
	"errors"
	"math"
)

// ErrNoPath 无连通路径（SCH-002 判据 3：必须可解释）。
var ErrNoPath = errors.New("无连通路径：可能被封锁、单向限制或车型不可通行")

type Weights struct {
	Length       float64
	Time         float64
	RoadClass    float64
	Congestion   float64
	Turn         float64
	ElevatorWait float64
	Reverse      float64
}

func DefaultWeights() Weights {
	return Weights{Length: 1, Time: 1, RoadClass: 0.5, Congestion: 0.8, Turn: 0.3, ElevatorWait: 1, Reverse: 5}
}

type PathOptions struct {
	VehicleType    string
	ClosedEdges    map[string]string
	ClosedStations map[string]string
	AreaState      map[string]string
	Congestion     map[string]float64
	Weights        Weights
	DefaultSpeed   float64
}

type PathResult struct {
	Stations []string
	Edges    []string
	LengthM  float64
	EtaSec   float64
	Cost     float64
	FloorID  int
}

type node struct {
	id   string
	cost float64
	idx  int
}

type pq []*node

func (p pq) Len() int            { return len(p) }
func (p pq) Less(i, j int) bool  { return p[i].cost < p[j].cost }
func (p pq) Swap(i, j int)       { p[i], p[j] = p[j], p[i]; p[i].idx = i; p[j].idx = j }
func (p *pq) Push(x any)         { n := x.(*node); n.idx = len(*p); *p = append(*p, n) }
func (p *pq) Pop() any           { old := *p; n := old[len(old)-1]; *p = old[:len(old)-1]; return n }

// ShortestPath 在发布快照上做 Dijkstra（v1.0 默认路径插件同源实现）。
func (g *Graph) ShortestPath(from, to string, opt PathOptions) (*PathResult, error) {
	start, ok := g.Station(from)
	if !ok {
		return nil, errors.New("起点站点不存在: " + from)
	}
	if _, ok := g.Station(to); !ok {
		return nil, errors.New("终点站点不存在: " + to)
	}
	if from == to {
		return &PathResult{Stations: []string{from}, FloorID: start.FloorID}, nil
	}
	w := opt.Weights
	if w.Length == 0 && w.Time == 0 {
		w = DefaultWeights()
	}
	if opt.DefaultSpeed <= 0 {
		opt.DefaultSpeed = 1.5
	}

	dist := map[string]float64{from: 0}
	prev := map[string]string{}
	prevEdge := map[string]string{}
	done := map[string]bool{}
	q := &pq{{id: from, cost: 0}}
	heap.Init(q)

	for q.Len() > 0 {
		cur := heap.Pop(q).(*node)
		if done[cur.id] {
			continue
		}
		done[cur.id] = true
		if cur.id == to {
			break
		}
		for _, e := range g.adj[cur.id] {
			if !edgeAllowed(e, opt) {
				continue
			}
			next := e.ToStation
			if st, ok := g.Station(next); ok && !stationAllowed(st, opt) {
				continue
			}
			speed := opt.DefaultSpeed
			if s, ok := e.SpeedByType[opt.VehicleType]; ok && s > 0 {
				speed = s
			} else if e.MaxSpeed > 0 {
				speed = e.MaxSpeed
			}
			cost := e.LengthM * e.CostWeight * maxf(w.Length, 0.1)
			cost += (e.LengthM / speed) * w.Time
			if e.RoadClass == "main" {
				cost *= (1 - 0.15*w.RoadClass)
			} else {
				cost *= (1 + 0.1*w.RoadClass)
			}
			if c, ok := opt.Congestion[e.EdgeID]; ok {
				cost *= 1 + c*w.Congestion
			}
			nd := cur.cost + cost
			if old, ok := dist[next]; !ok || nd < old {
				dist[next] = nd
				prev[next] = cur.id
				prevEdge[next] = e.EdgeID
				heap.Push(q, &node{id: next, cost: nd})
			}
		}
	}
	if _, ok := dist[to]; !ok {
		return nil, ErrNoPath
	}

	stations := []string{to}
	edges := []string{}
	for cur := to; cur != from; {
		edges = append([]string{prevEdge[cur]}, edges...)
		cur = prev[cur]
		stations = append([]string{cur}, stations...)
	}
	res := &PathResult{Stations: stations, Edges: edges, Cost: dist[to], FloorID: start.FloorID}
	for _, eid := range edges {
		if e, ok := g.Edge(eid); ok {
			res.LengthM += e.LengthM
			speed := opt.DefaultSpeed
			if s, ok := e.SpeedByType[opt.VehicleType]; ok && s > 0 {
				speed = s
			} else if e.MaxSpeed > 0 {
				speed = e.MaxSpeed
			}
			res.EtaSec += e.LengthM / speed
		}
	}
	return res, nil
}

func edgeAllowed(e *Edge, opt PathOptions) bool {
	if _, closed := opt.ClosedEdges[e.EdgeID]; closed {
		return false
	}
	if len(e.AllowedVehicleTypes) > 0 && opt.VehicleType != "" {
		ok := false
		for _, t := range e.AllowedVehicleTypes {
			if t == opt.VehicleType {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func stationAllowed(s *Station, opt PathOptions) bool {
	if _, closed := opt.ClosedStations[s.StationID]; closed {
		return false
	}
	if s.AreaID != "" {
		switch opt.AreaState[s.AreaID] {
		case "locked", "disabled":
			return false
		}
	}
	return true
}

// EstimateETA 使用直线距离与典型速度估算到达时间（派单插件输入，避免全图搜索）。
func EstimateETA(a, b *Station, speed float64) float64 {
	if a == nil || b == nil || a.FloorID != b.FloorID {
		return 60
	}
	if speed <= 0 {
		speed = 1.2
	}
	return math.Hypot(a.X-b.X, a.Y-b.Y) / speed
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
