package defaultpolicy

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

var tnow = time.Date(2026, 12, 17, 10, 32, 0, 0, time.UTC)

func lock(t, key, mode string) algo.LockRef { return algo.LockRef{Type: t, Key: key, Mode: mode} }

func req(id, priority string, waited int64, requested, held []algo.LockRef) algo.AccessRequest {
	return algo.AccessRequest{
		VehicleID: id,
		TaskID:    "t-" + id,
		Priority:  priority,
		Position:  algo.StationRef{StationID: "P-" + id, FloorID: 2},
		Requested: requested,
		Held:      held,
		WaitedMs:  waited,
	}
}

func holder(vehicle, mode string) algo.LockHolder {
	return algo.LockHolder{
		VehicleID: vehicle, TaskID: "t-" + vehicle, Mode: mode,
		Since: tnow.Add(-time.Minute), LeaseUntil: tnow.Add(time.Second),
	}
}

func baseInput(contenders ...algo.AccessRequest) *algo.TrafficInput {
	return &algo.TrafficInput{
		Meta:       algo.SnapshotMeta{MapID: "m1", CycleID: "c-1", Now: tnow, Seed: 42},
		Contenders: contenders,
		Locks:      algo.LockTableView{Owners: map[string][]algo.LockHolder{}},
		Policy: algo.TrafficPolicy{
			PriorityAgingSec: 60, MaxLeaseMs: 5000, JunctionExclusive: true, OneWayEnforced: true,
			MaxWaitBeforeRollbackMs: 60000,
			ElevatorCapacity:        map[string]int{},
			AreaCapacity:            map[string]int{},
		},
		Params: map[string]any{},
	}
}

func TestFourCarDeadlockResolved(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityNormal, 1000, []algo.LockRef{lock(algo.LockTypeStation, "S-2", algo.LockModeExclusive)}, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}),
		req("v-2", algo.PriorityNormal, 1000, []algo.LockRef{lock(algo.LockTypeStation, "S-3", algo.LockModeExclusive)}, []algo.LockRef{lock(algo.LockTypeStation, "S-2", algo.LockModeExclusive)}),
		req("v-3", algo.PriorityNormal, 1000, []algo.LockRef{lock(algo.LockTypeStation, "S-4", algo.LockModeExclusive)}, []algo.LockRef{lock(algo.LockTypeStation, "S-3", algo.LockModeExclusive)}),
		req("v-4", algo.PriorityNormal, 1000, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, []algo.LockRef{lock(algo.LockTypeStation, "S-4", algo.LockModeExclusive)}),
	)
	in.Locks.Owners = map[string][]algo.LockHolder{
		"S-1": {holder("v-1", algo.LockModeExclusive)},
		"S-2": {holder("v-2", algo.LockModeExclusive)},
		"S-3": {holder("v-3", algo.LockModeExclusive)},
		"S-4": {holder("v-4", algo.LockModeExclusive)},
	}
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Deadlocks) != 1 {
		t.Fatalf("应检测到 1 个死锁环，实际 %+v", out.Deadlocks)
	}
	if out.Deadlocks[0].Strategy != algo.DeadlockStrategyYield || out.Deadlocks[0].Victim != "v-4" {
		t.Fatalf("受害者选择不符合预期: %+v", out.Deadlocks[0])
	}
	if len(out.Yields) != 1 || out.Yields[0].VehicleID != "v-4" {
		t.Fatalf("应让 v-4 让行: %+v", out.Yields)
	}
	assertNoDuplicateGrant(t, out)
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestOppositeSingleLanePriority(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityHigh, 800, []algo.LockRef{lock(algo.LockTypeEdge, "E-100", algo.LockModeExclusive)}, nil),
		req("v-2", algo.PriorityNormal, 2400, []algo.LockRef{lock(algo.LockTypeEdge, "E-100", algo.LockModeExclusive)}, nil),
	)
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 || out.Grants[0].VehicleID != "v-1" {
		t.Fatalf("高优先级应先获授权: %+v", out.Grants)
	}
	if len(out.Denials) != 1 || out.Denials[0].VehicleID != "v-2" {
		t.Fatalf("低优先级应被拒绝: %+v", out.Denials)
	}
	if out.Denials[0].Reason != algo.DenialPriorityLower {
		t.Fatalf("拒绝原因应为 priority_lower，实际 %s", out.Denials[0].Reason)
	}
	if out.Denials[0].RetryAfterMs <= 0 {
		t.Fatal("拒绝必须给出 RetryAfterMs")
	}
	assertNoDuplicateGrant(t, out)
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestJunctionExclusive(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityHigh, 100, []algo.LockRef{lock(algo.LockTypeJunction, "J-1", algo.LockModeExclusive)}, nil),
		req("v-2", algo.PriorityNormal, 200, []algo.LockRef{lock(algo.LockTypeJunction, "J-1", algo.LockModeExclusive)}, nil),
		req("v-3", algo.PriorityLow, 300, []algo.LockRef{lock(algo.LockTypeJunction, "J-1", algo.LockModeExclusive)}, nil),
	)
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 || out.Grants[0].VehicleID != "v-1" {
		t.Fatalf("路口应只授权 1 车: %+v", out.Grants)
	}
	if len(out.Denials) != 2 {
		t.Fatalf("其余 2 车应被拒绝: %+v", out.Denials)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestElevatorCapacityOne(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeElevator, "EL-1", algo.LockModeShared)}, nil),
		req("v-2", algo.PriorityNormal, 50, []algo.LockRef{lock(algo.LockTypeElevator, "EL-1", algo.LockModeShared)}, nil),
	)
	in.Policy.ElevatorCapacity["EL-1"] = 1
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 {
		t.Fatalf("容量 1 的电梯只应授权 1 车: %+v", out.Grants)
	}
	if len(out.Denials) != 1 || out.Denials[0].Reason != algo.DenialCapacityFull {
		t.Fatalf("超额应返回 capacity_full: %+v", out.Denials)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestAreaCapacityFull(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeArea, "A1", algo.LockModeShared)}, nil),
	)
	in.Policy.AreaCapacity["A1"] = 1
	in.Locks.Owners["A1"] = []algo.LockHolder{holder("v-9", algo.LockModeShared)}
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 0 {
		t.Fatalf("区域已满不应授权: %+v", out.Grants)
	}
	if len(out.Denials) != 1 || out.Denials[0].Reason != algo.DenialCapacityFull {
		t.Fatalf("应返回 capacity_full: %+v", out.Denials)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestAgingPreventsStarvation(t *testing.T) {
	in := baseInput(
		req("v-low", algo.PriorityLow, 70000, []algo.LockRef{lock(algo.LockTypeEdge, "E-1", algo.LockModeExclusive)}, nil),
		req("v-high", algo.PriorityHigh, 100, []algo.LockRef{lock(algo.LockTypeEdge, "E-1", algo.LockModeExclusive)}, nil),
	)
	in.Policy.MaxWaitBeforeRollbackMs = 180000
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 || out.Grants[0].VehicleID != "v-low" {
		t.Fatalf("等待超过老化阈值应被提升: %+v", out.Grants)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestRollbackOnMaxWait(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityNormal, 70000, []algo.LockRef{lock(algo.LockTypeEdge, "E-2", algo.LockModeExclusive)}, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}),
	)
	in.Locks.Owners["E-2"] = []algo.LockHolder{holder("v-9", algo.LockModeExclusive)}
	in.Locks.Owners["S-1"] = []algo.LockHolder{holder("v-1", algo.LockModeExclusive)}
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rollbacks) != 1 || out.Rollbacks[0].VehicleID != "v-1" {
		t.Fatalf("超时应回退: %+v", out.Rollbacks)
	}
	if len(out.Rollbacks[0].Release) != 1 || out.Rollbacks[0].Release[0].Key != "S-1" {
		t.Fatalf("回退应释放已持有锁: %+v", out.Rollbacks[0].Release)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestExpiredLeaseNotBlocking(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeEdge, "E-5", algo.LockModeExclusive)}, nil),
	)
	in.Locks.Owners["E-5"] = []algo.LockHolder{{
		VehicleID: "v-9", Mode: algo.LockModeExclusive,
		LeaseUntil: tnow.Add(-time.Second),
	}}
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 {
		t.Fatalf("过期租约不应阻塞授权: %+v", out.Denials)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

// TestReleasedLockNotRegrantedSameBatch ALG-003 / TH-9：同批次被回退释放的共享锁
// 不得在同一批次再授权给其他车辆。
func TestReleasedLockNotRegrantedSameBatch(t *testing.T) {
	in := baseInput(
		req("v-1", algo.PriorityHigh, 2000,
			[]algo.LockRef{lock(algo.LockTypeEdge, "E-9", algo.LockModeExclusive)},
			[]algo.LockRef{lock(algo.LockTypeEdge, "E-8", algo.LockModeShared)}),
		req("v-2", algo.PriorityNormal, 100,
			[]algo.LockRef{lock(algo.LockTypeEdge, "E-8", algo.LockModeShared)}, nil),
	)
	in.Policy.MaxWaitBeforeRollbackMs = 1000
	in.Locks.Owners["E-9"] = []algo.LockHolder{holder("v-9", algo.LockModeExclusive)}
	in.Locks.Owners["E-8"] = []algo.LockHolder{holder("v-1", algo.LockModeShared)}

	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rollbacks) != 1 || out.Rollbacks[0].VehicleID != "v-1" {
		t.Fatalf("v-1 等待超时应回退: %+v", out.Rollbacks)
	}
	for _, g := range out.Grants {
		for _, l := range g.Locks {
			if l.Key == "E-8" {
				t.Fatalf("本批次已释放的 E-8 不得再授权: %+v", out.Grants)
			}
		}
	}
	if len(out.Denials) != 1 || out.Denials[0].VehicleID != "v-2" || out.Denials[0].Lock.Key != "E-8" {
		t.Fatalf("v-2 应因 E-8 本批次已释放被拒: %+v", out.Denials)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

// TestLeaseCapSingleSource ALG-004：热更新参数大于 Policy 时，租约仍须满足 TH-6。
func TestLeaseCapSingleSource(t *testing.T) {
	in := baseInput(req("v-1", algo.PriorityNormal, 10,
		[]algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, nil))
	in.Params["maxLeaseMs"] = 30000
	out, err := New().Arbitrate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grants) != 1 || out.Grants[0].LeaseMs != in.Policy.MaxLeaseMs {
		t.Fatalf("租约应被 Policy.MaxLeaseMs=%d 截断，实际 %+v", in.Policy.MaxLeaseMs, out.Grants)
	}
	if err := algo.ValidateTraffic(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}

	in2 := baseInput(req("v-1", algo.PriorityNormal, 10,
		[]algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, nil))
	in2.Params["maxLeaseMs"] = 2000
	out2, err := New().Arbitrate(context.Background(), in2)
	if err != nil {
		t.Fatal(err)
	}
	if len(out2.Grants) != 1 || out2.Grants[0].LeaseMs != 2000 {
		t.Fatalf("参数小于 Policy 时应取参数值 2000，实际 %+v", out2.Grants)
	}
}

func assertNoDuplicateGrant(t *testing.T, out *algo.TrafficOutput) {
	t.Helper()
	seen := map[string]string{}
	for _, g := range out.Grants {
		for _, l := range g.Locks {
			if l.Mode != algo.LockModeExclusive {
				continue
			}
			if prev, ok := seen[l.Key]; ok && prev != g.VehicleID {
				t.Fatalf("互斥锁 %s 同时授权给 %s 与 %s", l.Key, prev, g.VehicleID)
			}
			seen[l.Key] = g.VehicleID
		}
	}
}

func BenchmarkArbitrate2000Contenders(b *testing.B) {
	contenders := make([]algo.AccessRequest, 0, 2000)
	for i := 0; i < 2000; i++ {
		key := "S-" + itoa(i/2)
		contenders = append(contenders, req(
			"v-"+itoa(i),
			[]string{algo.PriorityHigh, algo.PriorityNormal, algo.PriorityLow}[i%3],
			int64(i%5000),
			[]algo.LockRef{lock(algo.LockTypeStation, key, algo.LockModeExclusive)},
			nil,
		))
	}
	in := baseInput(contenders...)
	p := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Arbitrate(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// TestZeroValuePluginArbitrate 零值 Plugin{} 调用须返回错误且不 panic（契约 v1.5 G-34）。
func TestZeroValuePluginArbitrate(t *testing.T) {
	var p Plugin
	in := baseInput(
		req("v-1", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, nil),
		req("v-2", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, nil),
	)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("零值插件不得 panic: %v", r)
		}
	}()
	out, err := p.Arbitrate(context.Background(), in)
	if err == nil || out != nil {
		t.Fatalf("零值插件应返回错误且不产出结果: out=%+v err=%v", out, err)
	}
	// 未初始化实例重复调用仍须返回错误而非 panic。
	if _, err := p.Arbitrate(context.Background(), in); err == nil {
		t.Fatal("零值插件重复调用应继续返回错误")
	}
	// New() 构造的实例正常工作。
	if _, err := New().Arbitrate(context.Background(), in); err != nil {
		t.Fatalf("New() 插件调用失败: %v", err)
	}
}

// cloneTrafficOutput 宿主侧深拷贝（契约 v1.5 OL-4）：切片重建、元素值复制、map 重建。
func cloneTrafficOutput(in *algo.TrafficOutput) *algo.TrafficOutput {
	if in == nil {
		return nil
	}
	out := &algo.TrafficOutput{
		Grants:    make([]algo.Grant, len(in.Grants)),
		Denials:   make([]algo.Denial, len(in.Denials)),
		Yields:    make([]algo.Yield, len(in.Yields)),
		Rollbacks: make([]algo.Rollback, len(in.Rollbacks)),
		Deadlocks: make([]algo.DeadlockResolution, len(in.Deadlocks)),
		Reasons:   make(map[string]string, len(in.Reasons)),
		Meta:      make(map[string]any, len(in.Meta)),
	}
	for i, g := range in.Grants {
		out.Grants[i] = g
		out.Grants[i].Locks = append([]algo.LockRef(nil), g.Locks...)
	}
	copy(out.Denials, in.Denials)
	for i, y := range in.Yields {
		out.Yields[i] = y
		out.Yields[i].Release = append([]algo.LockRef(nil), y.Release...)
	}
	for i, r := range in.Rollbacks {
		out.Rollbacks[i] = r
		out.Rollbacks[i].Release = append([]algo.LockRef(nil), r.Release...)
	}
	for i, d := range in.Deadlocks {
		out.Deadlocks[i] = d
		out.Deadlocks[i].Cycle = append([]string(nil), d.Cycle...)
	}
	for k, v := range in.Reasons {
		out.Reasons[k] = v
	}
	for k, v := range in.Meta {
		out.Meta[k] = v
	}
	return out
}

// TestOutputLifecycleGraceOL2 OL-2：已返回输出至少在下一次调用开始前不被改写；
// OL-4：宿主深拷贝后再调用 3 次，副本不变。
func TestOutputLifecycleGraceOL2(t *testing.T) {
	p := New()
	in1 := baseInput(
		req("v-1", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeStation, "S-1", algo.LockModeExclusive)}, nil),
	)
	o1, err := p.Arbitrate(context.Background(), in1)
	if err != nil {
		t.Fatal(err)
	}
	if len(o1.Grants) != 1 || o1.Grants[0].VehicleID != "v-1" {
		t.Fatalf("首次输出异常: %+v", o1.Grants)
	}
	snap := cloneTrafficOutput(o1)

	// 第 2 次调用不得改写 O1（OL-2 一次调用宽限）。
	in2 := baseInput(req("v-9", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeStation, "S-9", algo.LockModeExclusive)}, nil))
	if _, err := p.Arbitrate(context.Background(), in2); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(o1, snap) {
		t.Fatalf("OL-2 违约：下一次调用前输出被改写: got %+v want %+v", o1, snap)
	}

	// 宿主深拷贝后继续调用 3 次，副本不得变化（OL-4）。
	host := cloneTrafficOutput(o1)
	in3 := baseInput(req("v-7", algo.PriorityNormal, 100, []algo.LockRef{lock(algo.LockTypeStation, "S-7", algo.LockModeExclusive)}, nil))
	for i := 0; i < 3; i++ {
		if _, err := p.Arbitrate(context.Background(), in3); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(host, snap) {
		t.Fatalf("OL-4 违约：宿主深拷贝被后续调用改写: got %+v want %+v", host, snap)
	}
}
