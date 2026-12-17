package algo

import "time"

// ValidateTraffic 宿主侧校验（契约 5.4 TH-1～TH-8）。
//
// TH-4（单向边逆向授权）需要边拓扑，本契约的 TrafficInput 不包含图视图，
// 因此无法在插件输出层校验，由宿主在应用授权前用图快照复核（见文档“契约缺口”）。
func ValidateTraffic(in *TrafficInput, out *TrafficOutput) error {
	if in == nil || out == nil {
		return invalid("2.5", "输入或输出为空")
	}
	req := make(map[string]*AccessRequest, len(in.Contenders))
	for i := range in.Contenders {
		req[in.Contenders[i].VehicleID] = &in.Contenders[i]
	}
	now := in.Meta.Now
	maxLease := in.Policy.MaxLeaseMs
	if maxLease <= 0 {
		maxLease = 5000
	}

	active := func(h LockHolder) bool {
		if h.LeaseUntil.IsZero() || now.IsZero() {
			return true
		}
		return h.LeaseUntil.After(now)
	}

	// 本次授权占用：key -> vehicleID 集合
	grantedBy := make(map[string]map[string]bool)
	grantedCount := make(map[string]int)
	for _, g := range out.Grants {
		r, ok := req[g.VehicleID]
		if !ok {
			return invalid("TH-2", "授权车辆 %q 不在竞争者中", g.VehicleID)
		}
		if g.LeaseMs <= 0 || g.LeaseMs > maxLease {
			return invalid("TH-6", "车辆 %q LeaseMs %d 越界 (0,%d]", g.VehicleID, g.LeaseMs, maxLease)
		}
		if err := validReason(g.Reason); err != nil {
			return err
		}
		for _, l := range g.Locks {
			if !ValidLockType(l.Type) || !ValidLockMode(l.Mode) {
				return invalid("TH-2", "锁 %s/%s 枚举越界", l.Type, l.Key)
			}
			if !containsLock(r.Requested, l) {
				return invalid("TH-2", "车辆 %q 未请求锁 %s/%s", g.VehicleID, l.Type, l.Key)
			}
			if grantedBy[l.Key] == nil {
				grantedBy[l.Key] = make(map[string]bool)
			}
			grantedBy[l.Key][g.VehicleID] = true
			grantedCount[l.Key]++

			// TH-8：不得授权已被他人持有且未过期的锁
			for _, h := range in.Locks.Owners[l.Key] {
				if h.VehicleID == g.VehicleID || !active(h) {
					continue
				}
				if l.Mode == LockModeExclusive || h.Mode == LockModeExclusive {
					return invalid("TH-8", "锁 %s 已被 %q 持有未过期", l.Key, h.VehicleID)
				}
			}
		}
	}

	// TH-1：同一 exclusive 锁不得同时授权给两车
	for key, vehicles := range grantedBy {
		if len(vehicles) > 1 {
			mode := LockModeShared
			for _, g := range out.Grants {
				for _, l := range g.Locks {
					if l.Key == key {
						mode = l.Mode
					}
				}
			}
			if mode == LockModeExclusive {
				return invalid("TH-1", "互斥锁 %s 同时授权给 %d 辆车", key, len(vehicles))
			}
		}
	}

	// TH-3 / TH-5：电梯、区域容量与路口互斥
	for key, n := range grantedCount {
		kind := lockTypeOf(out, key)
		switch kind {
		case LockTypeElevator:
			cap := in.Policy.ElevatorCapacity[key]
			if cap <= 0 {
				cap = 1
			}
			total := n + activeHolders(in.Locks.Owners[key], now)
			if total > cap {
				return invalid("TH-3", "电梯 %s 授权数 %d 超过容量 %d", key, total, cap)
			}
		case LockTypeArea:
			cap := in.Policy.AreaCapacity[key]
			if cap > 0 {
				total := n + activeHolders(in.Locks.Owners[key], now)
				if total > cap {
					return invalid("TH-3", "区域 %s 在车数 %d 超过容量 %d", key, total, cap)
				}
			}
		case LockTypeJunction:
			if in.Policy.JunctionExclusive && n > 1 {
				return invalid("TH-5", "路口 %s 同时授权给 %d 辆车", key, n)
			}
		}
	}

	// TH-2：Yield/Rollback 只能释放自己持有的锁
	released := make(map[string]bool)
	denied := make(map[string]map[string]bool)
	for _, d := range out.Denials {
		if !ValidLockType(d.Lock.Type) || !ValidLockMode(d.Lock.Mode) {
			return invalid("TH-2", "拒绝锁 %s/%s 枚举越界", d.Lock.Type, d.Lock.Key)
		}
		if !ValidDenialReason(d.Reason) {
			return invalid("5.3", "拒绝原因 %q 不在契约枚举内", d.Reason)
		}
		if d.RetryAfterMs <= 0 {
			return invalid("5.5", "车辆 %q 拒绝未给 RetryAfterMs", d.VehicleID)
		}
		if denied[d.VehicleID] == nil {
			denied[d.VehicleID] = make(map[string]bool)
		}
		denied[d.VehicleID][d.Lock.Key] = true
	}
	for _, y := range out.Yields {
		r, ok := req[y.VehicleID]
		if !ok {
			return invalid("TH-2", "让行车辆 %q 不在竞争者中", y.VehicleID)
		}
		if err := validReason(y.Reason); err != nil {
			return err
		}
		for _, l := range y.Release {
			if !containsLock(r.Held, l) {
				return invalid("TH-2", "车辆 %q 未持有锁 %s/%s，不得释放", y.VehicleID, l.Type, l.Key)
			}
			released[l.Type+"/"+l.Key] = true
		}
	}
	for _, rb := range out.Rollbacks {
		r, ok := req[rb.VehicleID]
		if !ok {
			return invalid("TH-2", "回退车辆 %q 不在竞争者中", rb.VehicleID)
		}
		if err := validReason(rb.Reason); err != nil {
			return err
		}
		for _, l := range rb.Release {
			if !containsLock(r.Held, l) {
				return invalid("TH-2", "车辆 %q 未持有锁 %s/%s，不得释放", rb.VehicleID, l.Type, l.Key)
			}
			released[l.Type+"/"+l.Key] = true
		}
	}

	// TH-9：同批次被 Yield/Rollback 释放的锁不得在本批次再授权（车辆尚未驶离）。
	if len(released) > 0 {
		for _, g := range out.Grants {
			for _, l := range g.Locks {
				if released[l.Type+"/"+l.Key] {
					return invalid("TH-9", "锁 %s 本批次已被释放，不得再授权给 %q", l.Key, g.VehicleID)
				}
			}
		}
	}

	// TH-7：不得对同一车辆同时授权与拒绝同一锁
	for vehicle, locks := range denied {
		for _, g := range out.Grants {
			if g.VehicleID != vehicle {
				continue
			}
			for _, l := range g.Locks {
				if locks[l.Key] {
					return invalid("TH-7", "车辆 %q 对锁 %s 同时授权与拒绝", vehicle, l.Key)
				}
			}
		}
	}

	// 死锁解除建议的完整性
	for _, d := range out.Deadlocks {
		if len(d.Cycle) < 2 {
			return invalid("5.3", "死锁环少于 2 辆车")
		}
		if d.Strategy != DeadlockStrategyYield && d.Strategy != DeadlockStrategyReorder && d.Strategy != DeadlockStrategyRollback {
			return invalid("5.3", "死锁策略 %q 越界", d.Strategy)
		}
		if !containsString(d.Cycle, d.Victim) {
			return invalid("5.3", "死锁受害者 %q 不在环内", d.Victim)
		}
		if err := validReason(d.Reason); err != nil {
			return err
		}
	}
	return nil
}

func lockTypeOf(out *TrafficOutput, key string) string {
	for _, g := range out.Grants {
		for _, l := range g.Locks {
			if l.Key == key {
				return l.Type
			}
		}
	}
	return ""
}

func activeHolders(holders []LockHolder, now time.Time) int {
	n := 0
	for _, h := range holders {
		if h.LeaseUntil.IsZero() || now.IsZero() || h.LeaseUntil.After(now) {
			n++
		}
	}
	return n
}

func containsLock(list []LockRef, l LockRef) bool {
	for _, x := range list {
		if x.Type == l.Type && x.Key == l.Key && x.Mode == l.Mode {
			return true
		}
	}
	return false
}
