// Package threshold 实现默认充电策略：三段阈值状态机 + 最近可用桩（契约第 6 章）。
//
// 分层：
//   - 接口层：Plugin.Decide，输入单车充电上下文，输出 5 种动作之一；
//   - 策略层：阈值判定（强制/机会/安全）、桩选择（可达、类型、排队、就近）、
//     无桩行为、机会充电中断；
//   - 数据/工具层：参数读取、到达电量估算、稳定排序。
package threshold

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

const (
	defForce       = 20
	defOpportunity = 60
	defSafe        = 15
	defTarget      = 95
	defReserve     = 5
	defMaxQueue    = 3
	defDrainPerSec = 0.01

	queuePenaltySec = 30.0
	powerBonus      = 0.5
	idleBonus       = 50.0
	typeBonus       = 100.0

	priorityForce       = 100
	priorityInterrupt   = 90
	priorityOpportunity = 80
	priorityQueue       = 60
	priorityWait        = 50

	validFor = 30 * time.Second
)

// Plugin 三段阈值充电策略插件。
type Plugin struct{}

// New 创建插件实例。
func New() *Plugin { return &Plugin{} }

// Meta 实现 algo.Plugin。
func (p *Plugin) Meta() algo.Meta {
	return algo.Meta{Name: "charge-threshold", Version: "1.0.0", Kind: algo.KindCharging}
}

// Params 实现 algo.Plugin。契约 6.6 的 forceThreshold.<type> 等按车型键由宿主
// 解析后放入 ChargeThresholds；此处声明基础键供默认值展示与兜底。
func (p *Plugin) Params() []algo.ParamSpec {
	return []algo.ParamSpec{
		{Key: "forceThreshold", Type: "int", Default: defForce, Min: algo.Float64(5), Max: algo.Float64(50), Title: "强制充电阈值", Unit: "%", HotReload: true},
		{Key: "opportunityThreshold", Type: "int", Default: defOpportunity, Min: algo.Float64(30), Max: algo.Float64(90), Title: "机会充电阈值", Unit: "%", HotReload: true},
		{Key: "safeThreshold", Type: "int", Default: defSafe, Min: algo.Float64(5), Max: algo.Float64(40), Title: "安全线", Unit: "%", HotReload: true},
		{Key: "targetSOC", Type: "int", Default: defTarget, Min: algo.Float64(50), Max: algo.Float64(100), Title: "目标电量", Unit: "%", HotReload: true},
		{Key: "reserveBattery", Type: "int", Default: defReserve, Min: algo.Float64(0), Max: algo.Float64(20), Title: "到桩预留电量", Unit: "%", HotReload: true},
		{Key: "noChargerBehavior", Type: "enum", Default: algo.NoChargerQueue, Enum: []string{algo.NoChargerQueue, algo.NoChargerStandby, algo.NoChargerKeepWorking}, Title: "无桩可用策略", HotReload: true},
		{Key: "preferType", Type: "enum", Default: algo.ChargeTypeAny, Enum: []string{algo.ChargeTypeFast, algo.ChargeTypeSlow, algo.ChargeTypeAny}, Title: "桩类型偏好", HotReload: true},
		{Key: "allowInterruptOpportunity", Type: "bool", Default: true, Title: "机会充电可被任务打断", HotReload: true},
		{Key: "maxQueueLen", Type: "int", Default: defMaxQueue, Min: algo.Float64(0), Max: algo.Float64(20), Title: "排队上限", Unit: "辆", HotReload: true},
		{Key: algo.ParamBatteryDrainPerSec, Type: "float", Default: defDrainPerSec, Min: algo.Float64(0), Max: algo.Float64(1), Title: "到桩途中电量消耗速率（实现补充参数）", Unit: "%/s", HotReload: true},
	}
}

type config struct {
	th       algo.ChargeThresholds
	policy   algo.ChargePolicy
	drain    float64
	prefer   string
	maxQueue int
}

// Decide 实现 algo.ChargingPolicyPlugin。
func (p *Plugin) Decide(ctx context.Context, in *algo.ChargingInput) (*algo.ChargingOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("charge-threshold: 输入为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := configOf(in)
	v := in.Vehicle
	valid := in.Meta.Now.Add(validFor)

	// 1) 正在充电：达到目标则等宿主收尾；可中断且有任务则中断；否则继续充。
	if v.Charging {
		if v.Battery >= cfg.th.Target {
			return output(in, cfg, algo.ChargeActionWait, "", 0, true, 0,
				fmt.Sprintf("电量 %d%% 已达目标 %d%%，等待宿主结束充电会话", v.Battery, cfg.th.Target), valid), nil
		}
		if v.Interruptible && cfg.policy.AllowInterrupt && v.Battery > cfg.th.Safe && in.Context.PendingTasksForVehicle > 0 {
			return output(in, cfg, algo.ChargeActionInterrupt, v.ChargerID, 0, true, priorityInterrupt,
				fmt.Sprintf("有 %d 个待执行任务且电量 %d%% 高于安全线 %d%%，中断机会充电", in.Context.PendingTasksForVehicle, v.Battery, cfg.th.Safe), valid), nil
		}
		chargerID := v.ChargerID
		if chargerID == "" {
			if best := pickCharger(in, cfg); best != nil {
				chargerID = best.id
			}
		}
		interruptible := cfg.policy.AllowInterrupt && cfg.policy.OpportunityEnabled && v.Battery > cfg.th.Force
		return output(in, cfg, algo.ChargeActionNow, chargerID, cfg.th.Target, interruptible, priorityForce,
			fmt.Sprintf("继续充电：电量 %d%% 未达目标 %d%%", v.Battery, cfg.th.Target), valid), nil
	}

	force := v.Battery <= cfg.th.Force
	opportunity := v.CurrentTask == nil && cfg.policy.OpportunityEnabled && v.Battery < cfg.th.Opportunity

	// 2) 任务中：低于强制阈值必须充电，否则继续执行。
	if v.CurrentTask != nil {
		if !force {
			return output(in, cfg, algo.ChargeActionKeep, "", 0, true, 0,
				fmt.Sprintf("执行任务中，电量 %d%% 高于强制阈值 %d%%，继续执行", v.Battery, cfg.th.Force), valid), nil
		}
		if best := pickCharger(in, cfg); best != nil {
			return output(in, cfg, algo.ChargeActionNow, best.id, cfg.th.Target, false, priorityForce,
				fmt.Sprintf("任务中电量 %d%% ≤ 强制阈值 %d%%，前往 %s 充电（不接新任务）", v.Battery, cfg.th.Force, best.id), valid), nil
		}
		return noCharger(in, cfg, valid,
			fmt.Sprintf("任务中电量 %d%% ≤ 强制阈值 %d%%，但无可用充电桩，继续执行并告警", v.Battery, cfg.th.Force)), nil
	}

	// 3) 空闲 + 强制充电：CH-4 要求必须 charge_now，即使桩忙也先占位。
	if force {
		if best := pickCharger(in, cfg); best != nil {
			return output(in, cfg, algo.ChargeActionNow, best.id, cfg.th.Target, false, priorityForce,
				fmt.Sprintf("电量 %d%% ≤ 强制阈值 %d%%，优先充电且不接新任务", v.Battery, cfg.th.Force), valid), nil
		}
		return noCharger(in, cfg, valid,
			fmt.Sprintf("电量 %d%% ≤ 强制阈值 %d%%，但无可用充电桩", v.Battery, cfg.th.Force)), nil
	}

	// 4) 空闲 + 机会充电
	if opportunity {
		best := pickCharger(in, cfg)
		if best == nil {
			return noCharger(in, cfg, valid,
				fmt.Sprintf("电量 %d%% 低于机会阈值 %d%%，但无可达充电桩", v.Battery, cfg.th.Opportunity)), nil
		}
		if best.immediate {
			return output(in, cfg, algo.ChargeActionNow, best.id, cfg.th.Target, cfg.policy.AllowInterrupt, priorityOpportunity,
				fmt.Sprintf("空闲且电量 %d%% 低于机会阈值 %d%%，%s 空闲可就近充电", v.Battery, cfg.th.Opportunity, best.id), valid), nil
		}
		if best.queueable {
			// CH-3：interruptible=false 只允许 charge_now；排队车辆尚未开始充电，
			// 必须标记可中断，否则排队态无法被任务打断。
			return output(in, cfg, algo.ChargeActionQueue, best.id, cfg.th.Target, true, priorityQueue,
				fmt.Sprintf("空闲且电量 %d%% 低于机会阈值 %d%%，在 %s 排队（前方 %d 辆）", v.Battery, cfg.th.Opportunity, best.id, best.queueLen), valid), nil
		}
		return noCharger(in, cfg, valid,
			fmt.Sprintf("电量 %d%% 低于机会阈值 %d%%，但充电桩队列已达上限 %d", v.Battery, cfg.th.Opportunity, cfg.maxQueue)), nil
	}

	// 5) 电量充足
	return output(in, cfg, algo.ChargeActionKeep, "", 0, true, 0,
		fmt.Sprintf("空闲且电量 %d%% 不低于机会阈值 %d%%，继续等待任务", v.Battery, cfg.th.Opportunity), valid), nil
}

type bid struct {
	id        string
	score     float64
	arriveSOC float64
	queueLen  int
	immediate bool
	queueable bool
}

// pickCharger 选择综合最优的可达充电桩；无可用/不可达返回 nil。
func pickCharger(in *algo.ChargingInput, cfg config) *bid {
	cands := make([]bid, 0, len(in.Chargers))
	for _, c := range in.Chargers {
		if c.State == algo.ChargerStateFault || c.State == algo.ChargerStateOffline || c.State == algo.ChargerStateDisabled {
			continue
		}
		arrive := float64(in.Vehicle.Battery) - c.EtaFromVehicleSec*cfg.drain
		if c.EtaFromVehicleSec > 0 && arrive < float64(cfg.policy.ReserveBattery) {
			continue // CH-6 不可达
		}
		score := -c.EtaFromVehicleSec - queuePenaltySec*float64(c.QueueLen) + powerBonus*c.PowerKW
		if cfg.prefer != algo.ChargeTypeAny && c.ChargeType == cfg.prefer {
			score += typeBonus
		}
		immediate := c.State == algo.ChargerStateIdle && c.QueueLen == 0
		if immediate {
			score += idleBonus
		}
		cands = append(cands, bid{
			id:        c.ResourceID,
			score:     score,
			arriveSOC: arrive,
			queueLen:  c.QueueLen,
			immediate: immediate,
			queueable: immediate || c.QueueLen < cfg.maxQueue,
		})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].id < cands[j].id
	})
	best := cands[0]
	return &best
}

// noCharger 按 NoChargerBehavior 返回无桩行为。
// CH-2 要求 queue 必须给 ChargerID，因此完全没有可用桩时统一退化为 wait，
// 见文档“契约缺口 CH-2 vs 6.5”。
func noCharger(in *algo.ChargingInput, cfg config, valid time.Time, reason string) *algo.ChargingOutput {
	switch cfg.policy.NoChargerBehavior {
	case algo.NoChargerKeepWorking:
		o := output(in, cfg, algo.ChargeActionKeep, "", 0, true, 0, reason+"，按策略继续接任务", valid)
		o.Meta["noChargerBehavior"] = cfg.policy.NoChargerBehavior
		return o
	case algo.NoChargerStandby:
		o := output(in, cfg, algo.ChargeActionWait, "", 0, true, priorityWait, reason+"，前往待命位等待（宿主负责选位）", valid)
		o.Meta["noChargerBehavior"] = cfg.policy.NoChargerBehavior
		return o
	default:
		o := output(in, cfg, algo.ChargeActionWait, "", 0, true, priorityWait, reason+"，原地等待充电桩释放", valid)
		o.Meta["noChargerBehavior"] = cfg.policy.NoChargerBehavior
		return o
	}
}

func output(in *algo.ChargingInput, cfg config, action, chargerID string, target int, interruptible bool, priority int, reason string, valid time.Time) *algo.ChargingOutput {
	return &algo.ChargingOutput{
		Action:        action,
		ChargerID:     chargerID,
		TargetSOC:     target,
		Interruptible: interruptible,
		Priority:      priority,
		Reason:        reason,
		ValidUntil:    valid,
		Meta: map[string]any{
			"strategy":    "threshold",
			"battery":     in.Vehicle.Battery,
			"force":       cfg.th.Force,
			"opportunity": cfg.th.Opportunity,
			"target":      cfg.th.Target,
			"chargers":    len(in.Chargers),
		},
	}
}

func configOf(in *algo.ChargingInput) config {
	th := in.Thresholds
	if th.Force <= 0 {
		th.Force = defForce
	}
	if th.Opportunity <= 0 {
		th.Opportunity = defOpportunity
	}
	if th.Safe <= 0 {
		th.Safe = defSafe
	}
	if th.Target <= 0 {
		th.Target = defTarget
	}
	th.Force = algo.IntParam(in.Params, "forceThreshold", th.Force)
	th.Opportunity = algo.IntParam(in.Params, "opportunityThreshold", th.Opportunity)
	th.Safe = algo.IntParam(in.Params, "safeThreshold", th.Safe)
	th.Target = algo.IntParam(in.Params, "targetSOC", th.Target)

	pol := in.Policy
	if pol.NoChargerBehavior == "" {
		pol.NoChargerBehavior = algo.NoChargerQueue
	}
	if pol.MaxQueueLen <= 0 {
		pol.MaxQueueLen = defMaxQueue
	}
	if pol.PreferType == "" {
		pol.PreferType = algo.ChargeTypeAny
	}
	if pol.ReserveBattery <= 0 {
		pol.ReserveBattery = defReserve
	}
	pol.NoChargerBehavior = algo.StringParam(in.Params, "noChargerBehavior", pol.NoChargerBehavior)
	pol.PreferType = algo.StringParam(in.Params, "preferType", pol.PreferType)
	pol.AllowInterrupt = algo.BoolParam(in.Params, "allowInterruptOpportunity", pol.AllowInterrupt)
	pol.MaxQueueLen = algo.IntParam(in.Params, "maxQueueLen", pol.MaxQueueLen)
	pol.ReserveBattery = algo.IntParam(in.Params, "reserveBattery", pol.ReserveBattery)

	return config{
		th:       th,
		policy:   pol,
		drain:    algo.FloatParam(in.Params, algo.ParamBatteryDrainPerSec, defDrainPerSec),
		prefer:   pol.PreferType,
		maxQueue: pol.MaxQueueLen,
	}
}
