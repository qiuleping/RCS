package leasttasks

import (
	"context"
	"testing"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

func TestLeastTasksBalancesQueue(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	in := &algo.DispatchInput{
		Meta: algo.SnapshotMeta{MapID: "m1", Now: now},
		Task: algo.TaskSnapshot{
			TaskID:       "t-1",
			Priority:     algo.PriorityNormal,
			FirstStation: algo.StationRef{StationID: "S-1", FloorID: 1},
		},
		Candidates: []algo.VehicleSnapshot{
			{VehicleID: "v-1", QueueLen: 2, Battery: 90, Position: algo.StationRef{StationID: "P-1"}},
			{VehicleID: "v-2", QueueLen: 0, Battery: 60, Position: algo.StationRef{StationID: "P-2"}},
		},
		Map: algo.DispatchMapView{TravelTimeFn: func(from, to algo.StationRef) (float64, bool) {
			if from.StationID == "P-1" {
				return 2, true
			}
			return 30, true
		}},
		Load: algo.LoadView{
			ActiveTasksByVehicle: map[string]int{"v-1": 1, "v-2": 0},
		},
		Params: map[string]any{},
	}
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.VehicleID != "v-2" {
		t.Fatalf("应按任务数最少选中 v-2，实际 %q（%s）", out.VehicleID, out.Reason)
	}
	if err := algo.ValidateDispatch(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestLeastTasksEmptyCandidates(t *testing.T) {
	out, err := New().Decide(context.Background(), &algo.DispatchInput{})
	if err != nil {
		t.Fatal(err)
	}
	if out.VehicleID != "" {
		t.Fatalf("无候选时应返回空车辆，实际 %q", out.VehicleID)
	}
}
