package hierarchical

import (
	"context"
	"fmt"
	"testing"

	"github.com/qiuleping/RCS/internal/algo"
)

// gridGraph 构造 side×side 的网格图，每层一个网格，站点间双向 10m 边。
// hall 站点用于电梯换层（取网格中心点）。
func gridGraph(floors, side int) (*testGraph, string, string, []algo.ElevatorOption) {
	g := newGraph()
	hall := func(floor int) string { return fmt.Sprintf("H-%d", floor) }
	for f := 1; f <= floors; f++ {
		for i := 0; i < side; i++ {
			for j := 0; j < side; j++ {
				g.addStation(fmt.Sprintf("S-%d-%d-%d", f, i, j), f, float64(i*10), float64(j*10))
			}
		}
		for i := 0; i < side; i++ {
			for j := 0; j < side; j++ {
				id := func(ii, jj int) string { return fmt.Sprintf("S-%d-%d-%d", f, ii, jj) }
				if i+1 < side {
					g.addEdge(fmt.Sprintf("EH-%d-%d-%d", f, i, j), id(i, j), id(i+1, j), edgeOpt{length: 10})
				}
				if j+1 < side {
					g.addEdge(fmt.Sprintf("EV-%d-%d-%d", f, i, j), id(i, j), id(i, j+1), edgeOpt{length: 10})
				}
			}
		}
	}
	for f := 1; f <= floors; f++ {
		c := side / 2
		g.addStation(hall(f), f, float64(c*10)+2, float64(c*10)+2)
		g.adj[hall(f)] = append(g.adj[hall(f)], algo.EdgeView{
			EdgeID: fmt.Sprintf("E-HALL-%d", f), From: hall(f), To: fmt.Sprintf("S-%d-%d-%d", f, c, c),
			Direction: "bidirectional", LengthM: 5, MaxSpeedMPS: 1.5, RoadClass: "main",
		})
		g.adj[fmt.Sprintf("S-%d-%d-%d", f, c, c)] = append(g.adj[fmt.Sprintf("S-%d-%d-%d", f, c, c)], algo.EdgeView{
			EdgeID: fmt.Sprintf("E-HALL-%d", f), From: hall(f), To: fmt.Sprintf("S-%d-%d-%d", f, c, c),
			Direction: "bidirectional", LengthM: 5, MaxSpeedMPS: 1.5, RoadClass: "main",
		})
	}
	halls := map[int]string{}
	floorsList := make([]int, 0, floors)
	for f := 1; f <= floors; f++ {
		halls[f] = hall(f)
		floorsList = append(floorsList, f)
	}
	g.addConnector("EL-1", halls, floorsList)
	g.addConnector("EL-2", halls, floorsList)

	options := []algo.ElevatorOption{
		{ElevatorID: "EL-1", ServedFloors: floorsList, State: "idle", Capacity: 1, EstWaitSec: 20, EstRideSec: 15},
		{ElevatorID: "EL-2", ServedFloors: floorsList, State: "idle", Capacity: 2, EstWaitSec: 35, EstRideSec: 15},
	}
	return g, "S-1-0-0", fmt.Sprintf("S-%d-%d-%d", floors, side-1, side-1), options
}

func benchInput(g *testGraph, from, to string, opts []algo.ElevatorOption) *algo.PlanInput {
	in := planInput(g, from, to)
	in.Elevators = opts
	return in
}

func BenchmarkPlan10kSingleFloor(b *testing.B) {
	g, from, to, _ := gridGraph(1, 100)
	in := benchInput(g, from, to, nil)
	p := New()
	if _, err := p.Plan(context.Background(), in); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Plan(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPlanThreeFloors(b *testing.B) {
	g, from, to, opts := gridGraph(3, 60)
	in := benchInput(g, from, to, opts)
	p := New()
	if _, err := p.Plan(context.Background(), in); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Plan(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}
