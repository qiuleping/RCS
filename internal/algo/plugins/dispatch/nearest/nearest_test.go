package nearest

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

var now = time.Date(2026, 12, 17, 10, 31, 58, 0, time.UTC)

func station(id string, floor int, area string, x, y float64) algo.StationRef {
	return algo.StationRef{MapID: "m1", StationID: id, FloorID: floor, AreaID: area, Type: "location", X: x, Y: y}
}

func vehicle(id string, area string, battery, queue int, idleSec float64, etaMap map[string]float64) algo.VehicleSnapshot {
	return algo.VehicleSnapshot{
		VehicleID: id,
		Code:      strings.ToUpper(id),
		TypeCode:  "LIFT-1500",
		Status:    algo.VehicleStatusIdle,
		Battery:   battery,
		Position:  station("POS-"+id, 2, area, 0, 0),
		QueueLen:  queue,
		IdleSince: now.Add(-time.Duration(idleSec) * time.Second),
		Online:    true,
		AreaID:    area,
		FloorID:   2,
	}
}

func baseInput(cands ...algo.VehicleSnapshot) *algo.DispatchInput {
	return &algo.DispatchInput{
		Meta: algo.SnapshotMeta{MapID: "m1", MapVersion: 7, CycleID: "c-1", Now: now, Seed: 42},
		Task: algo.TaskSnapshot{
			TaskID:       "t-1",
			ExtTaskID:    "WMS-T-0001",
			ClientID:     "WMS-SH-01",
			Priority:     algo.PriorityHigh,
			Status:       algo.TaskStatusWait,
			MapID:        "m1",
			FirstStation: station("WH2F-001-01", 2, "A1", 12, 5),
			LastStation:  station("WH2F-012-03", 2, "A2", 40, 5),
			Waypoints: []algo.StationRef{
				station("WH2F-001-01", 2, "A1", 12, 5),
				station("WH2F-012-03", 2, "A2", 40, 5),
			},
			CreatedAt: now.Add(-2 * time.Second),
			WaitedMs:  1200,
		},
		Candidates: cands,
		Map: algo.DispatchMapView{
			Areas: []algo.AreaLoadView{
				{AreaID: "A1", Vehicles: 1, Capacity: 10, State: "normal"},
				{AreaID: "A2", Vehicles: 1, Capacity: 10, State: "normal"},
				{AreaID: "A3", Vehicles: 2, Capacity: 2, State: "normal"},
			},
			StationArea: map[string]string{"WH2F-001-01": "A1"},
			TravelTimeFn: func(from, to algo.StationRef) (float64, bool) {
				return 10, true
			},
		},
		Load:    algo.LoadView{ActiveTasksByVehicle: map[string]int{}, PendingTasksByArea: map[string]int{}, PendingByType: map[string]int{}},
		History: algo.DispatchHistory{LastAssignedAt: map[string]time.Time{}, AssignedCount1h: map[string]int{}},
		Params:  map[string]any{},
	}
}

func etaBy(stationETA map[string]float64) func(from, to algo.StationRef) (float64, bool) {
	return func(from, to algo.StationRef) (float64, bool) {
		v, ok := stationETA[from.StationID]
		return v, ok
	}
}

func TestDecideFixtures(t *testing.T) {
	cases := []struct {
		name        string
		in          *algo.DispatchInput
		wantVehicle string
		wantReason  string
	}{
		{
			name: "同区最近车优先",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 78, 0, 118, nil),
					vehicle("v-12", "A1", 80, 0, 60, nil),
				)
				in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 18.4, "POS-v-12": 24.0})
				return in
			}(),
			wantVehicle: "v-07",
			wantReason:  "18.4s",
		},
		{
			name: "队列惩罚使稍远空闲车胜出",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 70, 5, 60, nil),
					vehicle("v-12", "A1", 70, 0, 60, nil),
				)
				in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 14, "POS-v-12": 15})
				return in
			}(),
			wantVehicle: "v-12",
			wantReason:  "综合评分",
		},
		{
			name: "低电量降权",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 18, 0, 60, nil),
					vehicle("v-12", "A1", 90, 0, 60, nil),
				)
				in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 15, "POS-v-12": 15})
				return in
			}(),
			wantVehicle: "v-12",
			wantReason:  "电量 90%",
		},
		{
			name: "长时间空闲车优先（公平性）",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 70, 0, 300, nil),
					vehicle("v-12", "A1", 70, 0, 5, nil),
				)
				in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 15, "POS-v-12": 15})
				return in
			}(),
			wantVehicle: "v-07",
			wantReason:  "空闲 300s",
		},
		{
			name: "跨区车辆因目标区域压力降权",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A3", 80, 0, 60, nil),
					vehicle("v-12", "A1", 80, 0, 60, nil),
				)
				in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 10, "POS-v-12": 10})
				return in
			}(),
			wantVehicle: "v-12",
			wantReason:  "区域",
		},
		{
			name: "指定车型无候选车辆",
			in: func() *algo.DispatchInput {
				return baseInput()
			}(),
			wantVehicle: "",
			wantReason:  "无候选车辆",
		},
		{
			name: "令牌不匹配无候选",
			in: func() *algo.DispatchInput {
				return baseInput()
			}(),
			wantVehicle: "",
			wantReason:  "等待",
		},
		{
			name: "单车队列满无候选",
			in: func() *algo.DispatchInput {
				return baseInput()
			}(),
			wantVehicle: "",
			wantReason:  "保持等待",
		},
		{
			name: "未注入通行时间函数时按直线距离兜底",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 80, 0, 60, nil),
					vehicle("v-12", "A1", 80, 0, 60, nil),
				)
				in.Candidates[0].Position = station("POS-v-07", 2, "A1", 10, 5)
				in.Candidates[1].Position = station("POS-v-12", 2, "A1", 30, 5)
				in.Map.TravelTimeFn = nil
				return in
			}(),
			wantVehicle: "v-07",
			wantReason:  "到首站 2.0s",
		},
		{
			name: "全部候选不可达返回空决策",
			in: func() *algo.DispatchInput {
				in := baseInput(
					vehicle("v-07", "A1", 80, 0, 60, nil),
					vehicle("v-12", "A1", 80, 0, 60, nil),
				)
				in.Map.TravelTimeFn = func(from, to algo.StationRef) (float64, bool) { return 0, false }
				return in
			}(),
			wantVehicle: "",
			wantReason:  "均无法估算",
		},
	}

	p := New()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := p.Decide(context.Background(), tc.in)
			if err != nil {
				t.Fatalf("Decide error: %v", err)
			}
			if out.VehicleID != tc.wantVehicle {
				t.Fatalf("选中车辆 = %q, 期望 %q（reason=%s）", out.VehicleID, tc.wantVehicle, out.Reason)
			}
			if !strings.Contains(out.Reason, tc.wantReason) {
				t.Fatalf("理由 = %q, 期望包含 %q", out.Reason, tc.wantReason)
			}
			if err := algo.ValidateDispatch(tc.in, out); err != nil {
				t.Fatalf("输出未通过宿主校验: %v", err)
			}
		})
	}
}

func TestDeterminism(t *testing.T) {
	in := baseInput(
		vehicle("v-07", "A1", 78, 0, 118, nil),
		vehicle("v-12", "A1", 78, 0, 118, nil),
		vehicle("v-03", "A1", 78, 0, 118, nil),
	)
	in.Map.TravelTimeFn = etaBy(map[string]float64{"POS-v-07": 18, "POS-v-12": 18, "POS-v-03": 18})
	p := New()
	a, err := p.Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("相同输入结果不一致:\n%+v\n%+v", a, b)
	}
	if a.VehicleID != "v-03" {
		t.Fatalf("平局应按 VehicleID 稳定排序，got %q", a.VehicleID)
	}
}

func TestParamsMatchContract(t *testing.T) {
	keys := map[string]bool{}
	for _, p := range New().Params() {
		keys[p.Key] = true
		if p.Title == "" {
			t.Fatalf("参数 %s 缺少标题", p.Key)
		}
	}
	for _, want := range []string{"etaWeight", "queueWeight", "batteryWeight", "idleWeight", "areaBalanceWeight", "idleCapSec", "maxCandidates", "minBattery"} {
		if !keys[want] {
			t.Fatalf("缺少契约参数 %s", want)
		}
	}
}

func BenchmarkDecide200Candidates(b *testing.B) {
	cands := make([]algo.VehicleSnapshot, 0, 200)
	eta := map[string]float64{}
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("v-%03d", i)
		cands = append(cands, vehicle(id, "A1", 60+i%40, i%3, float64(i), nil))
		eta["POS-"+id] = float64(i%50) + 1
	}
	in := baseInput(cands...)
	in.Map.TravelTimeFn = etaBy(eta)
	p := New()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decide(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}
