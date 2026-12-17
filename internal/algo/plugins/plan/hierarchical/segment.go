package hierarchical

import (
	"fmt"
	"math"

	"github.com/qiuleping/RCS/internal/algo"
)

// buildSegments 把步骤序列切成同层路径段，并在换层处生成电梯选择。
// 契约 4.3 约束：段内 Edges 长度 = 段内 Stations-1，换层只出现在段边界。
func buildSegments(steps []pathStep, g algo.GraphView) ([]algo.PlanSegment, []algo.ElevatorChoice) {
	segments := make([]algo.PlanSegment, 0, 2)
	choices := make([]algo.ElevatorChoice, 0, 1)
	if len(steps) == 0 {
		return segments, choices
	}

	cur := algo.PlanSegment{
		FloorID:  floorOf(g, steps[0].station),
		Stations: []string{steps[0].station},
		Edges:    []string{},
	}
	hasSegment := true

	for i := 1; i < len(steps); i++ {
		st := steps[i]
		if st.transfer != nil {
			cur.ExitVia = "elevator_hall"
			segments = append(segments, cur)
			choices = append(choices, algo.ElevatorChoice{
				ElevatorID:    st.transfer.elevatorID,
				FromFloor:     st.transfer.fromFloor,
				ToFloor:       st.transfer.toFloor,
				HallStation:   st.transfer.hallStation,
				InsideStation: st.transfer.inStation,
				EstWaitSec:    round6(st.transfer.waitSec),
				EstRideSec:    round6(st.transfer.rideSec),
				Reason: fmt.Sprintf("%dF→%dF 等待 %.0fs、乘梯 %.0fs",
					st.transfer.fromFloor, st.transfer.toFloor, st.transfer.waitSec, st.transfer.rideSec),
			})
			cur = algo.PlanSegment{
				FloorID:  floorOf(g, st.station),
				Stations: []string{st.station},
				Edges:    []string{},
				EnterVia: "elevator_inside",
				Cost:     st.cost,
				EtaSec:   st.eta,
				LengthM:  st.length,
			}
			hasSegment = true
			continue
		}
		cur.Stations = append(cur.Stations, st.station)
		cur.Edges = append(cur.Edges, st.edgeID)
		cur.Cost += st.cost
		cur.EtaSec += st.eta
		cur.LengthM += st.length
	}
	if hasSegment {
		segments = append(segments, cur)
	}
	for i := range segments {
		segments[i].Cost = round6(segments[i].Cost)
		segments[i].EtaSec = round6(segments[i].EtaSec)
		segments[i].LengthM = round6(segments[i].LengthM)
	}
	return segments, choices
}

func floorOf(g algo.GraphView, station string) int {
	if st, ok := g.Station(station); ok {
		return st.FloorID
	}
	return 0
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
