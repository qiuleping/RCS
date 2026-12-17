package algo

import (
	"context"
	"math"
	"testing"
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

func (badDispatchPlugin) Meta() Meta              { return Meta{Name: "bad", Version: "0.0.1", Kind: KindDispatch} }
func (badDispatchPlugin) Params() []ParamSpec     { return nil }
func (badDispatchPlugin) Decide(_ context.Context, _ *DispatchInput) (*DispatchOutput, error) {
	return &DispatchOutput{VehicleID: "not-in-candidates", Reason: "bad"}, nil
}
