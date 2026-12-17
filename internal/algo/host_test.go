package algo

import (
	"context"
	"testing"
	"time"
)

// slowDispatchPlugin 合法但耗时 2ms 的派单插件，用于验证决策耗时记录。
type slowDispatchPlugin struct{}

func (slowDispatchPlugin) Meta() Meta {
	return Meta{Name: "slow-dispatch", Version: "1.0.0", Kind: KindDispatch}
}
func (slowDispatchPlugin) Params() []ParamSpec { return nil }
func (slowDispatchPlugin) Decide(_ context.Context, in *DispatchInput) (*DispatchOutput, error) {
	time.Sleep(2 * time.Millisecond)
	return &DispatchOutput{
		VehicleID: in.Candidates[0].VehicleID,
		Ranked:    []CandidateScore{{VehicleID: in.Candidates[0].VehicleID, Score: 1, ETA: 1}},
		Reason:    "测试插件：选第一个候选",
	}, nil
}

// metaOnlyPlugin 只声明 kind、不实现任何决策接口，用于触发类型不符降级。
type metaOnlyPlugin struct{ kind Kind }

func (p metaOnlyPlugin) Meta() Meta          { return Meta{Name: "meta-only", Version: "0.0.1", Kind: p.kind} }
func (p metaOnlyPlugin) Params() []ParamSpec { return nil }

func hostDispatchInput() *DispatchInput {
	in := dispatchInput()
	in.Task.FirstStation = StationRef{StationID: "S1", FloorID: 1}
	return in
}

func TestRegistryGetFailFast(t *testing.T) {
	reg := NewRegistry()
	reg.Register(slowDispatchPlugin{})
	if p := reg.Get(KindDispatch, "no-such-plugin"); p != nil {
		t.Fatalf("名称未命中应返回 nil，实际 %v", p.Meta().Name)
	}
	if p := reg.Get(KindDispatch, ""); p == nil {
		t.Fatal("空名称应返回该类型的首个插件")
	}
	if p := reg.Get(KindTraffic, "slow-dispatch"); p != nil {
		t.Fatal("kind 不匹配应返回 nil")
	}
}

func TestHostUnknownPluginDegrades(t *testing.T) {
	host := NewHost(NewRegistry())
	var reasons []string
	host.OnDegrade = func(kind Kind, plugin, reason string, detail map[string]any) { reasons = append(reasons, reason) }
	decisions := 0
	host.OnDecision = func(kind Kind, plugin, taskID, vehicleID string, output any, cost time.Duration, result string) {
		decisions++
		if result != "degraded" {
			t.Fatalf("降级决策应标记 degraded，实际 %s", result)
		}
		if cost < 0 {
			t.Fatalf("决策耗时不合法: %v", cost)
		}
	}
	out, err := host.InvokeDispatch(t.Context(), "not-registered", hostDispatchInput())
	if err != nil {
		t.Fatal(err)
	}
	if len(reasons) != 1 || reasons[0] != "plugin_not_found" {
		t.Fatalf("应记录 plugin_not_found 降级，实际 %v", reasons)
	}
	if out.VehicleID == "" || decisions != 1 {
		t.Fatalf("应返回内置派单并留痕: out=%+v decisions=%d", out, decisions)
	}
}

func TestHostKindMismatchDegrades(t *testing.T) {
	reg := NewRegistry()
	reg.Register(metaOnlyPlugin{kind: KindPathPlanner})
	host := NewHost(reg)
	var reasons []string
	host.OnDegrade = func(kind Kind, plugin, reason string, detail map[string]any) { reasons = append(reasons, reason) }
	in := fallbackPlanInput(twoFloorGraph(true), "S", "G")
	in.Elevators = []ElevatorOption{{ElevatorID: "EL-1", State: ElevatorStateIdle, EstWaitSec: 5, EstRideSec: 10}}
	out, err := host.InvokePlan(t.Context(), "meta-only", in)
	if err != nil {
		t.Fatal(err)
	}
	if len(reasons) != 1 || reasons[0] != "plugin_kind_mismatch" {
		t.Fatalf("应记录 plugin_kind_mismatch 降级，实际 %v", reasons)
	}
	if len(out.Segments) != 2 {
		t.Fatalf("应返回内置跨层路径: %+v", out.Segments)
	}
}

func TestHostRecordsDecisionCost(t *testing.T) {
	reg := NewRegistry()
	reg.Register(slowDispatchPlugin{})
	host := NewHost(reg)
	var got time.Duration
	host.OnDecision = func(kind Kind, plugin, taskID, vehicleID string, output any, cost time.Duration, result string) {
		if result != "ok" {
			t.Fatalf("应记录 ok，实际 %s", result)
		}
		got = cost
	}
	if _, err := host.InvokeDispatch(t.Context(), "slow-dispatch", hostDispatchInput()); err != nil {
		t.Fatal(err)
	}
	if got < 2*time.Millisecond {
		t.Fatalf("决策耗时应 ≥2ms（ALG-008），实际 %v", got)
	}
}

func TestValidateTrafficRejectsReleasedLockRegrant(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	in := &TrafficInput{
		Meta: SnapshotMeta{Now: now},
		Contenders: []AccessRequest{
			{VehicleID: "v-1", Priority: PriorityNormal, Held: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}},
			{VehicleID: "v-2", Priority: PriorityNormal, Requested: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}},
		},
		Policy: TrafficPolicy{MaxLeaseMs: 5000},
	}
	out := &TrafficOutput{
		Grants:  []Grant{{VehicleID: "v-2", Locks: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}, LeaseMs: 5000, Reason: "授权"}},
		Yields:  []Yield{{VehicleID: "v-1", Release: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeShared}}, Reason: "让行"}},
		Reasons: map[string]string{},
	}
	if err := ValidateTraffic(in, out); err == nil {
		t.Fatal("TH-9：本批次释放的锁再授权应被拒绝")
	}
}

func TestValidateTrafficRejectsUnknownDenialReason(t *testing.T) {
	in := &TrafficInput{
		Meta:       SnapshotMeta{Now: time.Now()},
		Contenders: []AccessRequest{{VehicleID: "v-1", Requested: []LockRef{{Type: LockTypeEdge, Key: "E-1", Mode: LockModeExclusive}}}},
		Policy:     TrafficPolicy{MaxLeaseMs: 5000},
	}
	out := &TrafficOutput{
		Denials: []Denial{{VehicleID: "v-1", Lock: LockRef{Type: LockTypeEdge, Key: "E-1", Mode: LockModeExclusive}, Reason: "oneway_conflict", RetryAfterMs: 300}},
		Reasons: map[string]string{},
	}
	if err := ValidateTraffic(in, out); err == nil {
		t.Fatal("拒绝原因不在契约 5.3 枚举内应被拒绝")
	}
}

func TestValidatePlanPH10(t *testing.T) {
	g := newFallbackGraph()
	g.station("S", 1).station("G", 1)
	g.edge("E-SG", "S", "G", 10)
	in := fallbackPlanInput(g, "S", "G")
	base := &PlanOutput{
		Segments:  []PlanSegment{{FloorID: 1, Stations: []string{"S", "G"}, Edges: []string{"E-SG"}, Cost: 10, LengthM: 10, EtaSec: 6.67}},
		TotalCost: 10, LengthM: 10, EtaSec: 6.67,
	}

	t.Run("Reasons 为空或未知 code 拒绝", func(t *testing.T) {
		empty := *base
		if err := ValidatePlan(in, &empty); err == nil {
			t.Fatal("Reasons 为空应被拒绝（PH-10 要求 ≥1 条）")
		}
		for _, code := range []string{"fallback", "no_path"} {
			out := *base
			out.Reasons = []DecisionReason{{Code: code, Message: "非法 code"}}
			if err := ValidatePlan(in, &out); err == nil {
				t.Fatalf("code %q 不在 v1.3 白名单内应被拒绝", code)
			}
		}
		ok := *base
		ok.Reasons = []DecisionReason{{Code: PlanReasonRoadClassPreferred, Message: "正常理由"}}
		if err := ValidatePlan(in, &ok); err != nil {
			t.Fatalf("合法 Reasons 不应报错: %v", err)
		}
	})

	t.Run("detour_over_limit 必须带 Detail", func(t *testing.T) {
		bad := *base
		bad.Reasons = []DecisionReason{{Code: PlanReasonDetourOverLimit, Message: "超限"}}
		if err := ValidatePlan(in, &bad); err == nil {
			t.Fatal("detour_over_limit 缺 Detail 应被拒绝")
		}
		part := *base
		part.Reasons = []DecisionReason{{Code: PlanReasonDetourOverLimit, Message: "超限",
			Detail: map[string]any{"actualLengthM": 20.0, "maxDetourRatio": 1.5}}}
		if err := ValidatePlan(in, &part); err == nil {
			t.Fatal("detour_over_limit 缺 baselineLengthM 应被拒绝")
		}
		ok := *base
		ok.Reasons = []DecisionReason{{Code: PlanReasonDetourOverLimit, Message: "超限",
			Detail: map[string]any{"baselineLengthM": 10.0, "actualLengthM": 20.0, "maxDetourRatio": 1.5}}}
		if err := ValidatePlan(in, &ok); err != nil {
			t.Fatalf("带完整 Detail 的 detour_over_limit 不应报错: %v", err)
		}
	})

	t.Run("非全同不得含 same_station", func(t *testing.T) {
		wrong := *base
		wrong.Reasons = []DecisionReason{{Code: PlanReasonSameStation, Message: "起终点不同却声明同站"}}
		if err := ValidatePlan(in, &wrong); err == nil {
			t.Fatal("非全同路径含 same_station 应被拒绝")
		}
	})

	t.Run("同站必须 same_station 且单段零边", func(t *testing.T) {
		sameIn := fallbackPlanInput(g, "S", "S")
		zero := func() *PlanOutput {
			return &PlanOutput{
				Segments: []PlanSegment{{FloorID: 1, Stations: []string{"S"}, Edges: []string{}}},
				Reasons:  []DecisionReason{{Code: PlanReasonSameStation, Message: "起点与终点相同，无需移动"}},
			}
		}
		missing := zero()
		missing.Reasons = []DecisionReason{{Code: PlanReasonRoadClassPreferred, Message: "缺 same_station"}}
		if err := ValidatePlan(sameIn, missing); err == nil {
			t.Fatal("全同路径缺 same_station 应被拒绝")
		}
		if err := ValidatePlan(sameIn, zero()); err != nil {
			t.Fatalf("同站合法输出不应报错: %v", err)
		}
		twoSeg := zero()
		twoSeg.Segments = append(twoSeg.Segments, PlanSegment{FloorID: 1, Stations: []string{"S"}, Edges: []string{}})
		if err := ValidatePlan(sameIn, twoSeg); err == nil {
			t.Fatal("同站多段应被拒绝")
		}
		edged := zero()
		edged.Segments[0].Edges = []string{"E-SG"}
		edged.Segments[0].Stations = []string{"S", "G"}
		if err := ValidatePlan(sameIn, edged); err == nil {
			t.Fatal("同站路径带边应被拒绝")
		}
		priced := zero()
		priced.Segments[0].Cost = 1
		if err := ValidatePlan(sameIn, priced); err == nil {
			t.Fatal("同站路径代价非 0 应被拒绝")
		}
		lift := zero()
		lift.ElevatorChoices = []ElevatorChoice{{ElevatorID: "EL-1"}}
		if err := ValidatePlan(sameIn, lift); err == nil {
			t.Fatal("同站路径不得有 ElevatorChoice")
		}
	})

	t.Run("同站按三元组判等", func(t *testing.T) {
		// stationId 相同但 floorId 不同：不是同站，返回 same_station 非法。
		diffFloor := fallbackPlanInput(g, "S", "S")
		diffFloor.Waypoints[1].Station.FloorID = 2
		out := &PlanOutput{
			Segments: []PlanSegment{{FloorID: 1, Stations: []string{"S"}, Edges: []string{}}},
			Reasons:  []DecisionReason{{Code: PlanReasonSameStation, Message: "跨层同名站不是同站"}},
		}
		if err := ValidatePlan(diffFloor, out); err == nil {
			t.Fatal("(mapId,stationId,floorId) 不同却返回 same_station 应被拒绝")
		}
		out.Reasons = []DecisionReason{{Code: PlanReasonRoadClassPreferred, Message: "按普通路径处理"}}
		if err := ValidatePlan(diffFloor, out); err != nil {
			t.Fatalf("非全同（楼层不同）不应强制 same_station: %v", err)
		}
	})
}
