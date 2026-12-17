package algo

import (
	"context"
	"math"
	"testing"
	"time"
)

func dispatchInput() *DispatchInput {
	return &DispatchInput{
		Task: TaskSnapshot{TaskID: "t1", Priority: "normal"},
		Candidates: []VehicleSnapshot{
			{VehicleID: "v1", Code: "AGV-001", Battery: 80},
			{VehicleID: "v2", Code: "AGV-002", Battery: 90},
		},
	}
}

func TestValidateDispatch(t *testing.T) {
	in := dispatchInput()
	ok := &DispatchOutput{VehicleID: "v1", Reason: "最近可用",
		Ranked: []CandidateScore{{VehicleID: "v1", Score: 1, ETA: 12}, {VehicleID: "v2", Score: 0.5, ETA: 20}}}
	if err := ValidateDispatch(in, ok); err != nil {
		t.Fatalf("合法输出不应报错: %v", err)
	}

	cases := []struct {
		name string
		out  *DispatchOutput
	}{
		{"空输出", nil},
		{"缺少原因", &DispatchOutput{VehicleID: "v1"}},
		{"车辆不在候选集", &DispatchOutput{VehicleID: "v9", Reason: "x"}},
		{"Ranked 与 VehicleID 不一致", &DispatchOutput{VehicleID: "v1", Reason: "x",
			Ranked: []CandidateScore{{VehicleID: "v2", Score: 1, ETA: 1}, {VehicleID: "v1", Score: 0, ETA: 2}}}},
		{"数值非法", &DispatchOutput{VehicleID: "v1", Reason: "x",
			Ranked: []CandidateScore{{VehicleID: "v1", Score: math.NaN(), ETA: 1}}}},
		{"Ranked 含非候选", &DispatchOutput{VehicleID: "v1", Reason: "x",
			Ranked: []CandidateScore{{VehicleID: "v1", Score: 1, ETA: 1}, {VehicleID: "v9", Score: 0, ETA: 2}}}},
	}
	for _, c := range cases {
		if err := ValidateDispatch(in, c.out); err == nil {
			t.Errorf("%s: 应校验失败", c.name)
		}
	}
}

func TestDefaultDispatchFallback(t *testing.T) {
	in := dispatchInput()
	in.Task.FirstStation = StationRef{StationID: "S1", FloorID: 1}
	out, err := defaultDispatch(in)
	if err != nil {
		t.Fatal(err)
	}
	if out.VehicleID == "" || out.Reason == "" || len(out.Ranked) != 2 {
		t.Fatalf("默认派单输出不完整: %+v", out)
	}
	if err := ValidateDispatch(in, out); err != nil {
		t.Fatalf("默认派单应通过契约校验: %v", err)
	}
}

func TestHostFallbackOnInvalidPlugin(t *testing.T) {
	reg := NewRegistry()
	reg.Register(badDispatchPlugin{})
	host := NewHost(reg)
	degraded := 0
	host.OnDegrade = func(kind Kind, plugin, reason string, detail map[string]any) { degraded++ }
	in := dispatchInput()
	in.Task.FirstStation = StationRef{StationID: "S1", FloorID: 1}
	out, err := host.InvokeDispatch(t.Context(), "bad", in)
	if err != nil {
		t.Fatal(err)
	}
	if degraded != 1 {
		t.Fatalf("应记录一次降级，实际 %d", degraded)
	}
	if out.VehicleID != "v1" && out.VehicleID != "v2" {
		t.Fatalf("降级后应返回内置实现结果，实际 %+v", out)
	}
}

type badDispatchPlugin struct{}

func (badDispatchPlugin) Meta() Meta          { return Meta{Name: "bad", Version: "0.0.1", Kind: KindDispatch} }
func (badDispatchPlugin) Params() []ParamSpec { return nil }
func (badDispatchPlugin) Decide(_ context.Context, _ *DispatchInput) (*DispatchOutput, error) {
	return &DispatchOutput{VehicleID: "not-in-candidates", Reason: "bad"}, nil
}

type miniGraph struct {
	stations map[string]StationRef
	edges    map[string][]EdgeView
}

func (m *miniGraph) Station(id string) (StationRef, bool) { s, ok := m.stations[id]; return s, ok }
func (m *miniGraph) EdgesFrom(id string) []EdgeView       { return m.edges[id] }
func (m *miniGraph) Connectors() []ConnectorView          { return nil }

func phPlanInput() (*PlanInput, *miniGraph) {
	s := StationRef{MapID: "m1", StationID: "S", FloorID: 1}
	g := StationRef{MapID: "m1", StationID: "G", FloorID: 1}
	e := EdgeView{EdgeID: "E1", From: "S", To: "G", Direction: "bidirectional", LengthM: 1, RoadClass: "main", CostWeight: 1}
	gr := &miniGraph{stations: map[string]StationRef{"S": s, "G": g}, edges: map[string][]EdgeView{"S": {e}, "G": {e}}}
	return &PlanInput{Meta: SnapshotMeta{MapID: "m1", MapVersion: 1}, Waypoints: []Waypoint{{Station: s}, {Station: g}}, Graph: gr}, gr
}

func validPlanOutput() *PlanOutput {
	return &PlanOutput{
		Segments:  []PlanSegment{{FloorID: 1, Stations: []string{"S", "G"}, Edges: []string{"E1"}, Cost: 1, EtaSec: 1, LengthM: 1}},
		TotalCost: 1, EtaSec: 1, LengthM: 1,
		Reasons: []DecisionReason{{Code: PlanReasonRoadClassPreferred, Message: "主干优先"}},
	}
}

func TestValidatePlanPH10(t *testing.T) {
	in, _ := phPlanInput()
	if err := ValidatePlan(in, validPlanOutput()); err != nil {
		t.Fatalf("合法输出不应报错: %v", err)
	}

	noReason := validPlanOutput()
	noReason.Reasons = nil
	if err := ValidatePlan(in, noReason); err == nil {
		t.Fatal("Reasons 为空应校验失败")
	}

	unknown := validPlanOutput()
	unknown.Reasons = []DecisionReason{{Code: "no_path", Message: "x"}}
	if err := ValidatePlan(in, unknown); err == nil {
		t.Fatal("白名单外原因码应校验失败")
	}

	nonSame := validPlanOutput()
	nonSame.Reasons = append(nonSame.Reasons, DecisionReason{Code: PlanReasonSameStation, Message: "x"})
	if err := ValidatePlan(in, nonSame); err == nil {
		t.Fatal("非全同路径含 same_station 应校验失败")
	}

	s := in.Waypoints[0].Station
	sameIn := &PlanInput{Meta: in.Meta, Waypoints: []Waypoint{{Station: s}, {Station: s}}, Graph: in.Graph}
	sameOut := &PlanOutput{
		Segments: []PlanSegment{{FloorID: 1, Stations: []string{"S"}, Edges: []string{}}},
		Reasons:  []DecisionReason{{Code: PlanReasonSameStation, Message: "同站"}},
	}
	if err := ValidatePlan(sameIn, sameOut); err != nil {
		t.Fatalf("同站零边输出应通过: %v", err)
	}
	sameOut.Segments[0].Cost = 1
	sameOut.TotalCost = 1
	if err := ValidatePlan(sameIn, sameOut); err == nil {
		t.Fatal("同站路径代价非 0 应校验失败")
	}
}

func TestFallbackPlanReasonWhitelist(t *testing.T) {
	in, _ := phPlanInput()
	in.Vehicle.MaxSpeedMPS = 1
	out, err := defaultPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePlan(in, out); err != nil {
		t.Fatalf("fallback 输出应满足 PH-10: %v", err)
	}
}

func TestValidateTrafficDenialReasonWhitelist(t *testing.T) {
	in := &TrafficInput{Meta: SnapshotMeta{Now: time.Now()},
		Contenders: []AccessRequest{{VehicleID: "v1", Priority: PriorityNormal,
			Requested: []LockRef{{Type: LockTypeEdge, Key: "E1", Mode: LockModeExclusive}}}},
		Policy: TrafficPolicy{MaxLeaseMs: 5000}}
	out := &TrafficOutput{Grants: []Grant{}, Yields: []Yield{}, Rollbacks: []Rollback{}, Deadlocks: []DeadlockResolution{},
		Denials: []Denial{{VehicleID: "v1", Lock: LockRef{Type: LockTypeEdge, Key: "E1", Mode: LockModeExclusive},
			Reason: "oneway_conflict", RetryAfterMs: 300}}, Reasons: map[string]string{}}
	if err := ValidateTraffic(in, out); err == nil {
		t.Fatal("白名单外 Denial.Reason 应校验失败")
	}
	out.Denials[0].Reason = DenialRetryAfter
	if err := ValidateTraffic(in, out); err != nil {
		t.Fatalf("retry_after 应通过: %v", err)
	}
}
