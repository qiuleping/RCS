package space

import (
	"errors"
	"math"
	"testing"
)

func testGraph() *Graph {
	g := &Graph{
		MapID: "map-1",
		Stations: []Station{
			{StationID: "S1", FloorID: 1, AreaID: "A1", Type: "work", X: 0, Y: 0},
			{StationID: "S2", FloorID: 1, AreaID: "A1", Type: "work", X: 30, Y: 0},
			{StationID: "S3", FloorID: 1, AreaID: "A2", Type: "work", X: 60, Y: 0},
		},
		Edges: []Edge{
			{EdgeID: "E1", FromStation: "S1", ToStation: "S2", Direction: "bidirectional", LengthM: 30, MaxSpeed: 1.5, CostWeight: 1},
			{EdgeID: "E2", FromStation: "S2", ToStation: "S3", Direction: "bidirectional", LengthM: 30, MaxSpeed: 1.5, CostWeight: 1},
		},
		Areas: []Area{{AreaID: "A1", FloorID: 1, Capacity: 10}, {AreaID: "A2", FloorID: 1, Capacity: 10}},
	}
	return Build(g)
}

func TestBuildAndStats(t *testing.T) {
	g := testGraph()
	if _, ok := g.Station("S2"); !ok {
		t.Fatal("站点索引未建立")
	}
	if _, ok := g.Edge("E1"); !ok {
		t.Fatal("边索引未建立")
	}
	if len(g.Adjacent("S2")) != 2 {
		t.Fatalf("双向边应产生 2 条邻接边，实际 %d", len(g.Adjacent("S2")))
	}
	st := g.ComputeStats()
	if st.StationCount != 3 || st.EdgeCount != 2 || st.AreaCount != 2 {
		t.Fatalf("统计不一致: %+v", st)
	}
}

func TestShortestPath(t *testing.T) {
	g := testGraph()
	res, err := g.ShortestPath("S1", "S3", PathOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"S1", "S2", "S3"}
	if len(res.Stations) != len(want) {
		t.Fatalf("路径站点数不一致: %v", res.Stations)
	}
	for i := range want {
		if res.Stations[i] != want[i] {
			t.Fatalf("路径不一致: %v", res.Stations)
		}
	}
	if res.LengthM != 60 || res.EtaSec <= 0 {
		t.Fatalf("路径长度/ETA 计算异常: len=%.1f eta=%.1f", res.LengthM, res.EtaSec)
	}
}

func TestShortestPathClosed(t *testing.T) {
	g := testGraph()
	_, err := g.ShortestPath("S1", "S3", PathOptions{ClosedEdges: map[string]string{"E2": "封路"}})
	if !errors.Is(err, ErrNoPath) {
		t.Fatalf("封边后应返回 ErrNoPath，实际 %v", err)
	}
	_, err = g.ShortestPath("S1", "S3", PathOptions{AreaState: map[string]string{"A1": "disabled"}})
	if !errors.Is(err, ErrNoPath) {
		t.Fatalf("区域停用后应返回 ErrNoPath，实际 %v", err)
	}
	if _, err := g.ShortestPath("S1", "NOPE", PathOptions{}); err == nil {
		t.Fatal("不存在的终点应报错")
	}
}

func TestEstimateETA(t *testing.T) {
	a := &Station{X: 0, Y: 0, FloorID: 1}
	b := &Station{X: 30, Y: 40, FloorID: 1}
	if got := EstimateETA(a, b, 5); math.Abs(got-10) > 1e-9 {
		t.Fatalf("ETA 期望 10，实际 %.3f", got)
	}
	c := &Station{X: 0, Y: 0, FloorID: 2}
	if got := EstimateETA(a, c, 5); got != 60 {
		t.Fatalf("跨层应返回保守值 60，实际 %.1f", got)
	}
}
