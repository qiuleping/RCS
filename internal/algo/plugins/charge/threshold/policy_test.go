package threshold

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

var cnow = time.Date(2026, 12, 17, 10, 32, 0, 0, time.UTC)

func charger(id string, state string, chargeType string, queue int, eta float64) algo.ChargerView {
	return algo.ChargerView{
		ResourceID: id, Code: "CH-" + id, State: state, ChargeType: chargeType,
		FloorID: 2, Station: algo.StationRef{StationID: "S-" + id, FloorID: 2},
		QueueLen: queue, EtaFromVehicleSec: eta, PowerKW: 30,
	}
}

func chargingInput(battery int, chargers ...algo.ChargerView) *algo.ChargingInput {
	return &algo.ChargingInput{
		Meta:    algo.SnapshotMeta{MapID: "m1", CycleID: "c-1", Now: cnow, Seed: 42},
		Vehicle: algo.ChargingVehicle{VehicleID: "v-07", TypeCode: "LIFT-1500", Status: algo.VehicleStatusIdle, Battery: battery, IdleSince: cnow.Add(-2 * time.Minute)},
		Thresholds: algo.ChargeThresholds{
			Force: 20, Opportunity: 60, Safe: 15, Target: 95,
		},
		Chargers: chargers,
		Policy: algo.ChargePolicy{
			NoChargerBehavior: algo.NoChargerQueue, OpportunityEnabled: true, AllowInterrupt: true,
			MaxQueueLen: 3, PreferType: algo.ChargeTypeAny, ReserveBattery: 5,
		},
		Context: algo.ChargeContext{Now: cnow},
		Params:  map[string]any{},
	}
}

func TestForceCharge(t *testing.T) {
	in := chargingInput(18, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 22))
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionNow || out.ChargerID != "r-1" || out.Interruptible {
		t.Fatalf("强制充电输出错误: %+v", out)
	}
	if out.Priority != priorityForce {
		t.Fatalf("强制充电优先级应为 %d，实际 %d", priorityForce, out.Priority)
	}
	if !strings.Contains(out.Reason, "强制阈值") {
		t.Fatalf("理由不可解释: %s", out.Reason)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestOpportunityCharge(t *testing.T) {
	in := chargingInput(45, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 20))
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionNow || !out.Interruptible {
		t.Fatalf("机会充电应为可中断 charge_now: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestOpportunityQueueWhenBusy(t *testing.T) {
	in := chargingInput(45,
		charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 1, 20),
	)
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionQueue || out.ChargerID != "r-1" {
		t.Fatalf("应排队等待: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestTaskArrivalInterruptsOpportunity(t *testing.T) {
	in := chargingInput(50, charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 0, 0))
	in.Vehicle.Charging = true
	in.Vehicle.ChargerID = "r-1"
	in.Vehicle.Interruptible = true
	in.Context.PendingTasksForVehicle = 2
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionInterrupt {
		t.Fatalf("有任务到来应中断机会充电: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestNoChargerBehaviors(t *testing.T) {
	cases := []struct {
		behavior string
		want     string
	}{
		{algo.NoChargerQueue, algo.ChargeActionWait},
		{algo.NoChargerStandby, algo.ChargeActionWait},
		{algo.NoChargerKeepWorking, algo.ChargeActionKeep},
	}
	for _, tc := range cases {
		t.Run(tc.behavior, func(t *testing.T) {
			in := chargingInput(45)
			in.Policy.NoChargerBehavior = tc.behavior
			out, err := New().Decide(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if out.Action != tc.want {
				t.Fatalf("行为 %s 期望 %s，实际 %s（%s）", tc.behavior, tc.want, out.Action, out.Reason)
			}
			if err := algo.ValidateCharging(in, out); err != nil {
				t.Fatalf("输出未通过校验: %v", err)
			}
		})
	}
}

func TestChargerFaultSkipped(t *testing.T) {
	in := chargingInput(18,
		charger("r-1", algo.ChargerStateFault, algo.ChargeTypeFast, 0, 10),
		charger("r-2", algo.ChargerStateIdle, algo.ChargeTypeSlow, 0, 30),
	)
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.ChargerID != "r-2" {
		t.Fatalf("应跳过故障桩选择 r-2: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestLowBatteryUnreachable(t *testing.T) {
	in := chargingInput(18, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 3600))
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.ChargerID != "" {
		t.Fatalf("不可达充电桩不应被选择: %+v", out)
	}
	if out.Action != algo.ChargeActionWait {
		t.Fatalf("不可达时应按无桩策略等待，实际 %s", out.Action)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestOpportunityQueueAlwaysInterruptible(t *testing.T) {
	// ALG-002：AllowInterrupt=false 只约束“正在充电”的可中断性；
	// 排队车辆尚未开始充电，CH-3 要求 interruptible 必须为 true。
	in := chargingInput(45,
		charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 1, 20),
	)
	in.Policy.AllowInterrupt = false
	in.Params["allowInterruptOpportunity"] = false
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionQueue {
		t.Fatalf("应排队: %+v", out)
	}
	if !out.Interruptible {
		t.Fatalf("排队输出必须可中断（CH-3）: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestChargingOutputValidateBounds(t *testing.T) {
	// CH-3 / CH-8 宿主校验：不可中断仅允许 charge_now；达目标必须 wait。
	in := chargingInput(50, charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 0, 0))
	bad := &algo.ChargingOutput{Action: algo.ChargeActionQueue, ChargerID: "r-1", TargetSOC: 95, Interruptible: false, Reason: "排队"}
	if err := algo.ValidateCharging(in, bad); err == nil {
		t.Fatal("queue + interruptible=false 应被 CH-3 拒绝")
	}
	done := chargingInput(96, charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 0, 0))
	done.Vehicle.Charging = true
	full := &algo.ChargingOutput{Action: algo.ChargeActionKeep, Interruptible: true, Reason: "继续任务"}
	if err := algo.ValidateCharging(done, full); err == nil {
		t.Fatal("充电中已达目标仍 keep_working 应被 CH-8 拒绝")
	}
}

func TestChargingContinueAndFinish(t *testing.T) {
	in := chargingInput(50, charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 0, 0))
	in.Vehicle.Charging = true
	in.Vehicle.ChargerID = "r-1"
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionNow || out.ChargerID != "r-1" {
		t.Fatalf("未达目标应继续充电: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}

	in2 := chargingInput(96, charger("r-1", algo.ChargerStateCharging, algo.ChargeTypeFast, 0, 0))
	in2.Vehicle.Charging = true
	in2.Vehicle.ChargerID = "r-1"
	out2, err := New().Decide(context.Background(), in2)
	if err != nil {
		t.Fatal(err)
	}
	if out2.Action != algo.ChargeActionWait {
		t.Fatalf("达到目标应等待收尾: %+v", out2)
	}
}

func TestTaskInProgressKeepsWorking(t *testing.T) {
	in := chargingInput(40, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 10))
	in.Vehicle.CurrentTask = &algo.TaskSnapshot{TaskID: "t-1", Status: algo.TaskStatusLoad}
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionKeep {
		t.Fatalf("任务中电量安全应继续执行: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}

	in2 := chargingInput(18, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 10))
	in2.Vehicle.CurrentTask = &algo.TaskSnapshot{TaskID: "t-1", Status: algo.TaskStatusLoad}
	out2, err := New().Decide(context.Background(), in2)
	if err != nil {
		t.Fatal(err)
	}
	if out2.Action != algo.ChargeActionNow || out2.Interruptible {
		t.Fatalf("任务中低于强制阈值必须不可中断充电: %+v", out2)
	}
	if err := algo.ValidateCharging(in2, out2); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func TestPreferFastCharger(t *testing.T) {
	in := chargingInput(45,
		charger("r-slow", algo.ChargerStateIdle, algo.ChargeTypeSlow, 0, 10),
		charger("r-fast", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 12),
	)
	in.Policy.PreferType = algo.ChargeTypeFast
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.ChargerID != "r-fast" {
		t.Fatalf("应优先快充: %+v", out)
	}
}

func TestSufficientBatteryKeepsWorking(t *testing.T) {
	in := chargingInput(80, charger("r-1", algo.ChargerStateIdle, algo.ChargeTypeFast, 0, 10))
	out, err := New().Decide(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != algo.ChargeActionKeep {
		t.Fatalf("电量充足应继续接任务: %+v", out)
	}
	if err := algo.ValidateCharging(in, out); err != nil {
		t.Fatalf("输出未通过校验: %v", err)
	}
}

func BenchmarkDecide50Chargers(b *testing.B) {
	chargers := make([]algo.ChargerView, 0, 50)
	for i := 0; i < 50; i++ {
		state := algo.ChargerStateCharging
		if i%5 == 0 {
			state = algo.ChargerStateIdle
		}
		chargers = append(chargers, charger("r-"+itoa(i), state, algo.ChargeTypeFast, i%4, float64(i*3)))
	}
	in := chargingInput(18, chargers...)
	p := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decide(context.Background(), in); err != nil {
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
