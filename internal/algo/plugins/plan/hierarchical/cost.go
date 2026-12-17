package hierarchical

import (
	"math"

	"github.com/qiuleping/RCS/internal/algo"
)

// 代价模型常量（策略层，全部写入说明文档）。
const (
	// reverseAngleRad 超过该夹角视为掉头（约 120°），额外加 reverse 权重。
	reverseAngleRad = 2.0943951023931953
	// defaultEdgeSpeedMPS 边未给限速时的兜底速度。
	defaultEdgeSpeedMPS = 1.0
	// defaultElevatorWaitSec / defaultElevatorRideSec 电梯无实时状态时的兜底估计。
	// 契约未定义该兜底（见文档“契约缺口”），实现取保守值。
	defaultElevatorWaitSec = 15.0
	defaultElevatorRideSec = 10.0
)

// costModel 把权重、车型、图访问组合成可复用的边代价计算器。
type costModel struct {
	w        algo.PlanWeights
	typeCode string
	maxSpeed float64
	graph    algo.GraphView
	dynamic  algo.DynamicView
}

// edgeCost 计算单条边的代价、时间与长度。ok=false 表示动态禁行。
// reversed 表示沿双向边逆向通行（From→To 与实际通行方向相反）。
func (m costModel) edgeCost(e algo.EdgeView, prevBearing float64, hasPrev, reversed bool) (cost, eta, length float64, ok bool) {
	if _, closed := m.dynamic.ClosedEdges[e.EdgeID]; closed {
		return 0, 0, 0, false
	}
	next := e.To
	if reversed {
		next = e.From
	}
	if _, closed := m.dynamic.ClosedStations[next]; closed {
		return 0, 0, 0, false
	}
	if len(e.AllowedTypes) > 0 && !contains(m.typeCode, e.AllowedTypes) {
		return 0, 0, 0, false
	}
	if types := m.dynamic.ForbiddenTypes[e.EdgeID]; len(types) > 0 && contains(m.typeCode, types) {
		return 0, 0, 0, false
	}
	if e.LengthM <= 0 || math.IsNaN(e.LengthM) {
		return 0, 0, 0, false
	}

	speed := e.SpeedByType[m.typeCode]
	if speed <= 0 {
		speed = e.MaxSpeedMPS
	}
	if speed <= 0 {
		speed = defaultEdgeSpeedMPS
	}
	if m.maxSpeed > 0 && speed > m.maxSpeed {
		speed = m.maxSpeed
	}

	length = e.LengthM
	eta = length / speed
	weight := e.CostWeight
	if weight <= 0 {
		weight = 1
	}
	cost = m.w.Length*length*weight + m.w.Time*eta
	if e.RoadClass != "main" {
		cost += m.w.RoadClass * length
	}
	if c := m.dynamic.Congestion[e.EdgeID]; c > 0 {
		cost += m.w.Congestion * algo.ClampFloat(c, 0, 1) * length
	}
	if holder := m.dynamic.LockedBy[e.EdgeID]; holder != "" {
		// 只读占用：按满拥堵计代价，尽量绕开，但不做硬禁行（契约 4.1）。
		cost += m.w.Congestion * length
	}
	if hasPrev {
		b := m.bearing(e)
		if reversed {
			b += math.Pi
		}
		angle := angleDiff(prevBearing, b)
		if angle > reverseAngleRad {
			cost += m.w.Reverse
		} else {
			cost += m.w.Turn * angle / math.Pi
		}
	}
	return cost, eta, length, true
}

// bearing 返回边从 From 到 To 的朝向（弧度）。
func (m costModel) bearing(e algo.EdgeView) float64 {
	from, ok := m.graph.Station(e.From)
	if !ok {
		return 0
	}
	to, ok := m.graph.Station(e.To)
	if !ok {
		return 0
	}
	return math.Atan2(to.Y-from.Y, to.X-from.X)
}

func angleDiff(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 2*math.Pi)
	if d > math.Pi {
		d = 2*math.Pi - d
	}
	return d
}

func contains(v string, list []string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
