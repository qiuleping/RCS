package algo

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"time"
)

// Host 插件宿主：超时、panic 隔离、输出校验、降级与决策留痕（algorithm-contracts 7.1）。
type Host struct {
	Registry   *Registry
	ParamsFn   func(kind Kind) map[string]any
	OnDegrade  func(kind Kind, plugin, reason string, detail map[string]any)
	OnDecision func(kind Kind, plugin, taskID, vehicleID string, output any, cost time.Duration, result string)
}

func NewHost(reg *Registry) *Host {
	return &Host{Registry: reg, ParamsFn: func(Kind) map[string]any { return nil }}
}

func (h *Host) params(kind Kind) map[string]any {
	if h.ParamsFn == nil {
		return nil
	}
	return h.ParamsFn(kind)
}

func (h *Host) degrade(kind Kind, plugin, reason string, detail map[string]any) {
	if h.OnDegrade != nil {
		h.OnDegrade(kind, plugin, reason, detail)
	}
}

func (h *Host) decision(kind Kind, plugin, taskID, vehicleID string, out any, cost time.Duration, result string) {
	if h.OnDecision != nil {
		h.OnDecision(kind, plugin, taskID, vehicleID, out, cost, result)
	}
}

// getDispatch 取派单插件；未注册、名称不匹配或类型不符都记录降级事件（不静默）。
func (h *Host) getDispatch(name string) (DispatchPlugin, string, bool) {
	p := h.Registry.Get(KindDispatch, name)
	if p == nil {
		h.degrade(KindDispatch, name, "plugin_not_found", map[string]any{"requested": name})
		return nil, "", false
	}
	v, ok := p.(DispatchPlugin)
	if !ok {
		h.degrade(KindDispatch, p.Meta().Name, "plugin_kind_mismatch",
			map[string]any{"declaredKind": string(p.Meta().Kind), "expected": string(KindDispatch)})
		return nil, "", false
	}
	return v, p.Meta().Name, true
}

// getPlan 取路径规划插件。
func (h *Host) getPlan(name string) (PathPlannerPlugin, string, bool) {
	p := h.Registry.Get(KindPathPlanner, name)
	if p == nil {
		h.degrade(KindPathPlanner, name, "plugin_not_found", map[string]any{"requested": name})
		return nil, "", false
	}
	v, ok := p.(PathPlannerPlugin)
	if !ok {
		h.degrade(KindPathPlanner, p.Meta().Name, "plugin_kind_mismatch",
			map[string]any{"declaredKind": string(p.Meta().Kind), "expected": string(KindPathPlanner)})
		return nil, "", false
	}
	return v, p.Meta().Name, true
}

// getTraffic 取交通管制插件。
func (h *Host) getTraffic(name string) (TrafficPlugin, string, bool) {
	p := h.Registry.Get(KindTraffic, name)
	if p == nil {
		h.degrade(KindTraffic, name, "plugin_not_found", map[string]any{"requested": name})
		return nil, "", false
	}
	v, ok := p.(TrafficPlugin)
	if !ok {
		h.degrade(KindTraffic, p.Meta().Name, "plugin_kind_mismatch",
			map[string]any{"declaredKind": string(p.Meta().Kind), "expected": string(KindTraffic)})
		return nil, "", false
	}
	return v, p.Meta().Name, true
}

// getCharging 取充电策略插件。
func (h *Host) getCharging(name string) (ChargingPolicyPlugin, string, bool) {
	p := h.Registry.Get(KindCharging, name)
	if p == nil {
		h.degrade(KindCharging, name, "plugin_not_found", map[string]any{"requested": name})
		return nil, "", false
	}
	v, ok := p.(ChargingPolicyPlugin)
	if !ok {
		h.degrade(KindCharging, p.Meta().Name, "plugin_kind_mismatch",
			map[string]any{"declaredKind": string(p.Meta().Kind), "expected": string(KindCharging)})
		return nil, "", false
	}
	return v, p.Meta().Name, true
}

// InvokeDispatch 派单调用（硬超时 20ms）。
func (h *Host) InvokeDispatch(ctx context.Context, plugin string, in *DispatchInput) (*DispatchOutput, error) {
	in.Params = h.params(KindDispatch)
	dp, name, ok := h.getDispatch(plugin)
	if ok {
		out, cost, err := callWithRecover(ctx, 20*time.Millisecond, name, func(c context.Context) (*DispatchOutput, error) {
			return dp.Decide(c, in)
		})
		if err == nil {
			if verr := ValidateDispatch(in, out); verr == nil {
				h.decision(KindDispatch, name, in.Task.TaskID, out.VehicleID, out, cost, "ok")
				return out, nil
			} else {
				h.degrade(KindDispatch, name, "invalid_output", map[string]any{"error": verr.Error(), "costMs": cost.Milliseconds()})
			}
		} else {
			h.degrade(KindDispatch, name, degradeReason(err), map[string]any{"error": err.Error(), "costMs": cost.Milliseconds()})
		}
	}
	return h.fallbackDispatch(in)
}

func (h *Host) fallbackDispatch(in *DispatchInput) (*DispatchOutput, error) {
	start := time.Now()
	out, err := defaultDispatch(in)
	cost := time.Since(start)
	if err != nil {
		h.degrade(KindDispatch, "fallback", "fallback_failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	if verr := ValidateDispatch(in, out); verr != nil {
		h.degrade(KindDispatch, "fallback", "fallback_invalid", map[string]any{"error": verr.Error()})
		return nil, fmt.Errorf("内置派单降级结果非法: %w", verr)
	}
	h.decision(KindDispatch, "fallback", in.Task.TaskID, out.VehicleID, out, cost, "degraded")
	return out, nil
}

// InvokePlan 路径规划（硬超时 250ms）。
func (h *Host) InvokePlan(ctx context.Context, plugin string, in *PlanInput) (*PlanOutput, error) {
	in.Params = h.params(KindPathPlanner)
	pp, name, ok := h.getPlan(plugin)
	if ok {
		out, cost, err := callWithRecover(ctx, 250*time.Millisecond, name, func(c context.Context) (*PlanOutput, error) {
			return pp.Plan(c, in)
		})
		if err == nil {
			if verr := ValidatePlan(in, out); verr == nil {
				h.decision(KindPathPlanner, name, "", in.Vehicle.VehicleID, out, cost, "ok")
				return out, nil
			} else {
				h.degrade(KindPathPlanner, name, "invalid_output", map[string]any{"error": verr.Error(), "costMs": cost.Milliseconds()})
			}
		} else {
			h.degrade(KindPathPlanner, name, degradeReason(err), map[string]any{"error": err.Error(), "costMs": cost.Milliseconds()})
		}
	}
	return h.fallbackPlan(in)
}

func (h *Host) fallbackPlan(in *PlanInput) (*PlanOutput, error) {
	start := time.Now()
	out, err := defaultPlan(in)
	cost := time.Since(start)
	if err != nil {
		// 无解（ErrNoPath）是合法结论，不算降级失败；其余错误记录降级。
		if !IsNoPath(err) {
			h.degrade(KindPathPlanner, "fallback", "fallback_failed", map[string]any{"error": err.Error()})
		}
		return nil, err
	}
	if verr := ValidatePlan(in, out); verr != nil {
		h.degrade(KindPathPlanner, "fallback", "fallback_invalid", map[string]any{"error": verr.Error()})
		return nil, fmt.Errorf("内置路径降级结果非法: %w", verr)
	}
	h.decision(KindPathPlanner, "fallback", "", in.Vehicle.VehicleID, out, cost, "degraded")
	return out, nil
}

// InvokeTraffic 交通管制（硬超时 10ms）。
func (h *Host) InvokeTraffic(ctx context.Context, plugin string, in *TrafficInput) (*TrafficOutput, error) {
	in.Params = h.params(KindTraffic)
	tp, name, ok := h.getTraffic(plugin)
	if ok {
		out, cost, err := callWithRecover(ctx, 10*time.Millisecond, name, func(c context.Context) (*TrafficOutput, error) {
			return tp.Arbitrate(c, in)
		})
		if err == nil {
			if verr := ValidateTraffic(in, out); verr == nil {
				h.decision(KindTraffic, name, "", "", out, cost, "ok")
				return out, nil
			} else {
				h.degrade(KindTraffic, name, "invalid_output", map[string]any{"error": verr.Error(), "costMs": cost.Milliseconds()})
			}
		} else {
			h.degrade(KindTraffic, name, degradeReason(err), map[string]any{"error": err.Error(), "costMs": cost.Milliseconds()})
		}
	}
	return h.fallbackTraffic(in)
}

func (h *Host) fallbackTraffic(in *TrafficInput) (*TrafficOutput, error) {
	start := time.Now()
	out := defaultTraffic(in)
	cost := time.Since(start)
	if verr := ValidateTraffic(in, out); verr != nil {
		// 降级实现也非法时本周期不授权（保守），交由上层保持原占用。
		h.degrade(KindTraffic, "fallback", "fallback_invalid", map[string]any{"error": verr.Error()})
		return nil, fmt.Errorf("内置管制降级结果非法: %w", verr)
	}
	h.decision(KindTraffic, "fallback", "", "", out, cost, "degraded")
	return out, nil
}

// InvokeCharging 充电决策（硬超时 20ms）。
func (h *Host) InvokeCharging(ctx context.Context, plugin string, in *ChargingInput) (*ChargingOutput, error) {
	in.Params = h.params(KindCharging)
	cp, name, ok := h.getCharging(plugin)
	if ok {
		out, cost, err := callWithRecover(ctx, 20*time.Millisecond, name, func(c context.Context) (*ChargingOutput, error) {
			return cp.Decide(c, in)
		})
		if err == nil {
			if verr := ValidateCharging(in, out); verr == nil {
				h.decision(KindCharging, name, "", in.Vehicle.VehicleID, out, cost, "ok")
				return out, nil
			} else {
				h.degrade(KindCharging, name, "invalid_output", map[string]any{"error": verr.Error(), "costMs": cost.Milliseconds()})
			}
		} else {
			h.degrade(KindCharging, name, degradeReason(err), map[string]any{"error": err.Error(), "costMs": cost.Milliseconds()})
		}
	}
	return h.fallbackCharging(in)
}

func (h *Host) fallbackCharging(in *ChargingInput) (*ChargingOutput, error) {
	start := time.Now()
	out := defaultCharging(in)
	cost := time.Since(start)
	if verr := ValidateCharging(in, out); verr != nil {
		h.degrade(KindCharging, "fallback", "fallback_invalid", map[string]any{"error": verr.Error()})
		return nil, fmt.Errorf("内置充电降级结果非法: %w", verr)
	}
	h.decision(KindCharging, "fallback", "", in.Vehicle.VehicleID, out, cost, "degraded")
	return out, nil
}

// callWithRecover 在超时与 panic 隔离下执行插件，并返回实际决策耗时（7.1）。
func callWithRecover[T any](ctx context.Context, timeout time.Duration, plugin string, fn func(context.Context) (T, error)) (out T, cost time.Duration, err error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	defer func() {
		cost = time.Since(start)
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
			_ = debug.Stack()
		}
	}()
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("panic: %v", r)}
			}
		}()
		v, e := fn(cctx)
		ch <- result{v: v, err: e}
	}()
	select {
	case <-cctx.Done():
		return out, time.Since(start), fmt.Errorf("插件 %s 超时或被取消: %w", plugin, cctx.Err())
	case r := <-ch:
		if r.err != nil {
			return r.v, time.Since(start), r.err
		}
		return r.v, time.Since(start), nil
	}
}

func degradeReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if err != nil && len(err.Error()) >= 5 && err.Error()[:5] == "panic" {
		return "panic"
	}
	return "timeout_or_error"
}
