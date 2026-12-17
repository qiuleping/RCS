package store

import (
	"testing"

	"github.com/qiuleping/RCS/internal/space"
)

func hasCode(list []MapIssue, code string) bool {
	for _, i := range list {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestValidateGraphOK(t *testing.T) {
	g := &space.Graph{
		Floors: []space.Floor{{FloorID: 1, Name: "1F"}},
		Stations: []space.Station{
			{StationID: "S1", FloorID: 1, AreaID: "A1", Type: "work", X: 0, Y: 0},
			{StationID: "S2", FloorID: 1, AreaID: "A1", Type: "work", X: 10, Y: 0},
		},
		Edges:     []space.Edge{{EdgeID: "E1", FromStation: "S1", ToStation: "S2", Direction: "bidirectional", LengthM: 10, CostWeight: 1}},
		Locations: []space.Location{{LocationID: "L1", StationID: "S1", FloorID: 1, Status: "free"}},
		Areas:     []space.Area{{AreaID: "A1", FloorID: 1, Capacity: 10}},
	}
	res := ValidateGraph(g)
	if len(res.Blocking) != 0 {
		t.Fatalf("期望无阻断，实际: %+v", res.Blocking)
	}
}

func TestValidateGraphBlocking(t *testing.T) {
	g := &space.Graph{
		Floors: []space.Floor{{FloorID: 1, Name: "1F"}},
		Stations: []space.Station{
			{StationID: "S1", FloorID: 1, AreaID: "A1", Type: "work", X: 0, Y: 0},
			{StationID: "S2", FloorID: 1, AreaID: "A1", Type: "work", X: 10, Y: 0},
			{StationID: "S3", FloorID: 1, AreaID: "A1", Type: "work", X: 20, Y: 0},          // 孤立
			{StationID: "S4", FloorID: 1, AreaID: "A1", Type: "work", X: 0, Y: 0},           // 与 S1 重坐标
			{StationID: "H1", FloorID: 1, AreaID: "A1", Type: "elevator_hall", X: 30, Y: 0}, // 未绑电梯
		},
		Edges: []space.Edge{
			{EdgeID: "E1", FromStation: "S1", ToStation: "S2", Direction: "oneway", LengthM: 10, CostWeight: 1},
		},
		Locations: []space.Location{{LocationID: "L1", StationID: "NOPE", FloorID: 1}},
		Areas:     []space.Area{{AreaID: "A1", FloorID: 1, Capacity: 0}},
	}
	res := ValidateGraph(g)
	for _, code := range []string{"MAP-E01", "MAP-E03", "MAP-E05", "MAP-E06", "MAP-E08"} {
		if !hasCode(res.Blocking, code) {
			t.Errorf("期望出现阻断 %s，实际: %+v", code, res.Blocking)
		}
	}
	if !hasCode(res.Warnings, "MAP-W01") && !hasCode(res.Warnings, "MAP-W04") {
		t.Errorf("期望出现警告，实际: %+v", res.Warnings)
	}
	if res.Stats.Stations != 5 || res.Stats.Edges != 1 {
		t.Errorf("扫描统计不一致: %+v", res.Stats)
	}
}

// TestValidateGraphBidirectionalReachable 回归 D-01：双向边必须双向可达，不得误报 E02。
func TestValidateGraphBidirectionalReachable(t *testing.T) {
	g := &space.Graph{
		Floors: []space.Floor{{FloorID: 2, Name: "2F"}},
		Stations: []space.Station{
			{StationID: "H", FloorID: 2, Type: "elevator_hall", ElevatorID: "EL-1", X: 0, Y: 0},
			{StationID: "S", FloorID: 2, Type: "work", X: 10, Y: 0},
		},
		Edges:     []space.Edge{{EdgeID: "E1", FromStation: "S", ToStation: "H", Direction: "bidirectional", LengthM: 10, CostWeight: 1}},
		Locations: []space.Location{{LocationID: "L1", StationID: "S", FloorID: 2, Status: "free"}},
		Areas:     []space.Area{{AreaID: "A1", FloorID: 2, Capacity: 10}},
		Elevators: []space.Elevator{{ID: "EL-1", Code: "EL-1", ServedFloors: []int{2}}},
	}
	res := ValidateGraph(g)
	if hasCode(res.Blocking, "MAP-E02") || hasCode(res.Blocking, "MAP-E08") {
		t.Fatalf("双向边被误判为不可达: %+v", res.Blocking)
	}
	if len(res.Blocking) != 0 {
		t.Fatalf("期望无阻断，实际: %+v", res.Blocking)
	}
}

// TestValidateGraphUnusedStationW08 覆盖 MAP-W08（未使用站点）编码。
func TestValidateGraphUnusedStationW08(t *testing.T) {
	g := &space.Graph{
		Floors: []space.Floor{{FloorID: 1, Name: "1F"}},
		Stations: []space.Station{
			{StationID: "S1", FloorID: 1, Type: "work", X: 0, Y: 0},
			{StationID: "S2", FloorID: 1, Type: "work", X: 10, Y: 0},
			{StationID: "S3", FloorID: 1, Type: "work", X: 20, Y: 0},
		},
		Edges: []space.Edge{
			{EdgeID: "E1", FromStation: "S1", ToStation: "S2", Direction: "bidirectional", LengthM: 10, CostWeight: 1},
			{EdgeID: "E2", FromStation: "S2", ToStation: "S3", Direction: "bidirectional", LengthM: 10, CostWeight: 1},
		},
		Locations: []space.Location{{LocationID: "L1", StationID: "S1", FloorID: 1, Status: "free"}},
	}
	res := ValidateGraph(g)
	if !hasCode(res.Warnings, "MAP-W08") {
		t.Fatalf("期望出现 MAP-W08，实际: %+v", res.Warnings)
	}
	if len(res.Blocking) != 0 {
		t.Fatalf("期望无阻断，实际: %+v", res.Blocking)
	}
}
