package algo

// ValidateCharging 宿主侧校验（契约 6.4 CH-1～CH-7，单车视角）。
//
// CH-7（同一充电桩不得同时分配两车）需要跨车视野，由宿主经
// resource_occupancy 唯一约束保证，本函数只校验单条输出。
//
// CH-4 与 CH-2 在“无任何可用充电桩”时互相矛盾（见文档“契约缺口”），
// 本实现的口径：存在可用桩时必须 charge_now；不存在可用桩时允许按
// NoChargerBehavior 返回 queue/wait/keep_working，由 6.5 兜底语义覆盖。
func ValidateCharging(in *ChargingInput, out *ChargingOutput) error {
	if in == nil || out == nil {
		return invalid("2.5", "输入或输出为空")
	}
	if !ValidChargeAction(out.Action) {
		return invalid("CH-1", "Action %q 枚举越界", out.Action)
	}
	if err := validReason(out.Reason); err != nil {
		return err
	}
	v := in.Vehicle
	reachable := make([]ChargerView, 0, len(in.Chargers))
	drain := FloatParam(in.Params, ParamBatteryDrainPerSec, 0.01)
	for _, c := range in.Chargers {
		if c.State == ChargerStateFault || c.State == ChargerStateOffline || c.State == ChargerStateDisabled {
			continue
		}
		arrive := float64(in.Vehicle.Battery) - c.EtaFromVehicleSec*drain
		if c.EtaFromVehicleSec <= 0 || arrive >= float64(in.Policy.ReserveBattery) {
			reachable = append(reachable, c)
		}
	}

	needCharger := out.Action == ChargeActionNow || out.Action == ChargeActionQueue
	var chosen *ChargerView
	if needCharger {
		// CH-2
		if out.ChargerID == "" {
			return invalid("CH-2", "Action %q 未给 ChargerID", out.Action)
		}
		for i := range in.Chargers {
			if in.Chargers[i].ResourceID == out.ChargerID || in.Chargers[i].Code == out.ChargerID {
				chosen = &in.Chargers[i]
				break
			}
		}
		if chosen == nil {
			return invalid("CH-2", "ChargerID %q 不在 Chargers 中", out.ChargerID)
		}
		if chosen.State == ChargerStateFault || chosen.State == ChargerStateOffline || chosen.State == ChargerStateDisabled {
			return invalid("CH-2", "充电桩 %q 状态 %q 不可用", out.ChargerID, chosen.State)
		}
		// CH-3（充电动作必须抬高电量）
		if out.TargetSOC <= v.Battery || out.TargetSOC > 100 {
			return invalid("CH-3", "TargetSOC %d 不在 (%d,100]", out.TargetSOC, v.Battery)
		}
		// CH-6 可达性
		arrive := float64(v.Battery) - chosen.EtaFromVehicleSec*drain
		if chosen.EtaFromVehicleSec > 0 && arrive < float64(in.Policy.ReserveBattery) {
			return invalid("CH-6", "到桩剩余电量 %.1f%% 低于预留 %d%%", arrive, in.Policy.ReserveBattery)
		}
	} else if out.ChargerID != "" {
		// 非充电动作允许携带“当前桩”（如 interrupt），但必须存在于快照。
		found := false
		for i := range in.Chargers {
			if in.Chargers[i].ResourceID == out.ChargerID || in.Chargers[i].Code == out.ChargerID {
				found = true
				break
			}
		}
		if !found {
			return invalid("CH-2", "ChargerID %q 不在 Chargers 中", out.ChargerID)
		}
	}

	// CH-3：不可中断仅允许 charge_now
	if !out.Interruptible && out.Action != ChargeActionNow {
		return invalid("CH-3", "interruptible=false 仅允许 Action=charge_now，当前 %q", out.Action)
	}

	// CH-8：已在充电且电量达到/超过目标时必须 wait，由宿主结束会话。
	if v.Charging && v.Battery >= in.Thresholds.Target && out.Action != ChargeActionWait {
		return invalid("CH-8", "充电中电量 %d%% 已达目标 %d%%，必须 wait", v.Battery, in.Thresholds.Target)
	}

	// CH-4：电量 ≤ Force 时必须充电（存在可达且可用的桩时）
	if v.Battery <= in.Thresholds.Force && len(reachable) > 0 && out.Action != ChargeActionNow {
		return invalid("CH-4", "电量 %d%% ≤ 强制阈值 %d%%，必须 charge_now", v.Battery, in.Thresholds.Force)
	}

	// CH-5：机会充电仅在空闲且低于机会阈值时触发
	if needCharger && v.CurrentTask == nil && !v.Charging &&
		v.Battery > in.Thresholds.Force && v.Battery >= in.Thresholds.Opportunity {
		return invalid("CH-5", "电量 %d%% 未低于机会阈值 %d%%，不得触发充电", v.Battery, in.Thresholds.Opportunity)
	}
	return nil
}
