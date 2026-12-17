package algo

import (
	"math"
	"unicode/utf8"
)

// maxReasonRunes 契约 2.4：Reason 人类可读中文，≤200 字。
const maxReasonRunes = 200

func validReason(s string) error {
	if s == "" {
		return invalid("2.4", "Reason 不得为空")
	}
	if utf8.RuneCountInString(s) > maxReasonRunes {
		return invalid("2.4", "Reason 超过 %d 字", maxReasonRunes)
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// ValidateDispatch 宿主侧校验（契约 3.4 DH-1～DH-4 + 数值合法性）。
// 返回非 nil 即视为非法输出，宿主应降级到默认策略。
func ValidateDispatch(in *DispatchInput, out *DispatchOutput) error {
	if in == nil || out == nil {
		return invalid("2.5", "输入或输出为空")
	}
	if err := validReason(out.Reason); err != nil {
		return err
	}
	cand := make(map[string]bool, len(in.Candidates))
	for _, c := range in.Candidates {
		cand[c.VehicleID] = true
	}
	if out.VehicleID != "" && !cand[out.VehicleID] {
		return invalid("DH-1", "VehicleID %q 不在候选中", out.VehicleID)
	}
	// 契约 3.3：Ranked 必须覆盖全部候选或提供前 N（N≤20）。
	if len(out.Ranked) > 20 {
		return invalid("3.3", "Ranked 条目 %d 超过 20", len(out.Ranked))
	}
	seen := make(map[string]bool, len(out.Ranked))
	for i, r := range out.Ranked {
		if !cand[r.VehicleID] {
			return invalid("DH-2", "Ranked[%d] 车辆 %q 不在候选中", i, r.VehicleID)
		}
		if seen[r.VehicleID] {
			return invalid("DH-2", "Ranked 车辆 %q 重复", r.VehicleID)
		}
		seen[r.VehicleID] = true
		if !finite(r.Score) {
			return invalid("2.5", "Ranked[%d] Score 非法", i)
		}
		if !finite(r.ETA) || r.ETA < 0 {
			return invalid("2.5", "Ranked[%d] ETA 非法", i)
		}
		for k, v := range r.Breakdown {
			if !finite(v) {
				return invalid("2.5", "Ranked[%d] Breakdown[%s] 非法", i, k)
			}
		}
	}
	if out.VehicleID != "" {
		if len(out.Ranked) == 0 {
			return invalid("DH-2", "VehicleID 非空但 Ranked 为空")
		}
		if out.Ranked[0].VehicleID != out.VehicleID {
			return invalid("DH-2", "VehicleID %q 不是 Ranked[0] %q", out.VehicleID, out.Ranked[0].VehicleID)
		}
	}
	return nil
}
