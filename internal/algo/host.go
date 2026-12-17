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

// InvokeDispatch 派单调用（硬超时 20ms）。
func (h *Host) InvokeDispatch(ctx context.Context, plugin string, in *DispatchInput) (*DispatchOutput, error) {
	in.Params = h.params(KindDispatch)
	p := h.Registry.Get(KindDispatch, plugin)
	if p == nil {
		return defaultDispatch(in)
	}
	dp, ok := p.(DispatchPlugin)
	if !ok {
		return defaultDispatch(in)
	}
	out, err := callWithRecover(ctx, 20*time.Millisecond, p.Meta().Name, func(c context.Context) (*DispatchOutput, error) {
		return dp.Decide(c, in)
	})
	if err == nil {
		if verr := ValidateDispatch(in, out); verr == nil {
			h.decision(KindDispatch, p.Meta().Name, in.Task.TaskID, out.VehicleID, out, 0, "ok")
			return out, nil
		} else {
			h.degrade(KindDispatch, p.Meta().Name, "invalid_output", map[string]any{"error": verr.Error()})
		}
	} else {
		h.degrade(KindDispatch, p.Meta().Name, degradeReason(err), map[string]any{"error": err.Error()})
	}
	fallback, ferr := defaultDispatch(in)
	if ferr != nil {
		return nil, ferr
	}
	h.decision(KindDispatch, "fallback", in.Task.TaskID, fallback.VehicleID, fallback, 0, "degraded")
	return fallback, nil
}

// InvokePlan 路径规划（硬超时 250ms）。
func (h *Host) InvokePlan(ctx context.Context, plugin string, in *PlanInput) (*PlanOutput, error) {
	in.Params = h.params(KindPathPlanner)
	if in.Budget <= 0 || in.Budget > 250*time.Millisecond {
		in.Budget = 250 * time.Millisecond
	}
	p := h.Registry.Get(KindPathPlanner, plugin)
	if p != nil {
		if pp, ok := p.(PathPlannerPlugin); ok {
			out, err := callWithRecover(ctx, in.Budget, p.Meta().Name, func(c context.Context) (*PlanOutput, error) {
				return pp.Plan(c, in)
			})
			if err == nil {
				if verr := ValidatePlan(in, out); verr == nil {
					h.decision(KindPathPlanner, p.Meta().Name, "", in.Vehicle.VehicleID, out, 0, "ok")
					return out, nil
				} else {
					h.degrade(KindPathPlanner, p.Meta().Name, "invalid_output", map[string]any{"error": verr.Error()})
				}
			} else {
				h.degrade(KindPathPlanner, p.Meta().Name, degradeReason(err), map[string]any{"error": err.Error()})
			}
		}
	}
	out, err := defaultPlan(in)
	if err != nil {
		return nil, err
	}
	h.decision(KindPathPlanner, "fallback", "", in.Vehicle.VehicleID, out, 0, "degraded")
	return out, nil
}

// InvokeTraffic 交通管制（硬超时 10ms）。
func (h *Host) InvokeTraffic(ctx context.Context, plugin string, in *TrafficInput) (*TrafficOutput, error) {
	in.Params = h.params(KindTraffic)
	p := h.Registry.Get(KindTraffic, plugin)
	if p != nil {
		if tp, ok := p.(TrafficPlugin); ok {
			out, err := callWithRecover(ctx, 10*time.Millisecond, p.Meta().Name, func(c context.Context) (*TrafficOutput, error) {
				return tp.Arbitrate(c, in)
			})
			if err == nil {
				if verr := ValidateTraffic(in, out); verr == nil {
					h.decision(KindTraffic, p.Meta().Name, "", "", out, 0, "ok")
					return out, nil
				} else {
					h.degrade(KindTraffic, p.Meta().Name, "invalid_output", map[string]any{"error": verr.Error()})
				}
			} else {
				h.degrade(KindTraffic, p.Meta().Name, degradeReason(err), map[string]any{"error": err.Error()})
			}
		}
	}
	out := defaultTraffic(in)
	h.decision(KindTraffic, "fallback", "", "", out, 0, "degraded")
	return out, nil
}

// InvokeCharging 充电决策（硬超时 20ms）。
func (h *Host) InvokeCharging(ctx context.Context, plugin string, in *ChargingInput) (*ChargingOutput, error) {
	in.Params = h.params(KindCharging)
	p := h.Registry.Get(KindCharging, plugin)
	if p != nil {
		if cp, ok := p.(ChargingPolicyPlugin); ok {
			out, err := callWithRecover(ctx, 20*time.Millisecond, p.Meta().Name, func(c context.Context) (*ChargingOutput, error) {
				return cp.Decide(c, in)
			})
			if err == nil {
				if verr := ValidateCharging(in, out); verr == nil {
					h.decision(KindCharging, p.Meta().Name, "", in.Vehicle.VehicleID, out, 0, "ok")
					return out, nil
				} else {
					h.degrade(KindCharging, p.Meta().Name, "invalid_output", map[string]any{"error": verr.Error()})
				}
			} else {
				h.degrade(KindCharging, p.Meta().Name, degradeReason(err), map[string]any{"error": err.Error()})
			}
		}
	}
	out := defaultCharging(in)
	h.decision(KindCharging, "fallback", "", in.Vehicle.VehicleID, out, 0, "degraded")
	return out, nil
}

type ctxErrKey struct{}

func callWithRecover[T any](ctx context.Context, timeout time.Duration, plugin string, fn func(context.Context) (T, error)) (out T, err error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	defer func() {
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
		return out, fmt.Errorf("插件 %s 超时或被取消: %w", plugin, cctx.Err())
	case r := <-ch:
		if r.err != nil {
			return r.v, r.err
		}
		return r.v, nil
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
