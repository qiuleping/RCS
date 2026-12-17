// Package leasttasks 实现第二种派单策略：任务数最少（契约 3.7 交付物要求第二种策略）。
//
// 与 nearest 的差异只在策略层：以“单车已排队任务数”为一阶目标，ETA 仅作二阶破平，
// 用于产线任务密集、需要压均衡队列的场景。接口层与输出结构完全一致。
package leasttasks

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/qiuleping/RCS/internal/algo"
)

const (
	defTaskPenalty = 1000.0
	defEtaWeight   = 0.001
	defMaxRanked   = 20
)

// Plugin 任务数最少派单插件。
type Plugin struct{}

// New 创建插件实例。
func New() *Plugin { return &Plugin{} }

// Meta 实现 algo.Plugin。
func (p *Plugin) Meta() algo.Meta {
	return algo.Meta{Name: "dispatch-least-tasks", Version: "1.0.0", Kind: algo.KindDispatch}
}

// Params 实现 algo.Plugin。
func (p *Plugin) Params() []algo.ParamSpec {
	return []algo.ParamSpec{
		{Key: "taskPenalty", Type: "float", Default: defTaskPenalty, Min: algo.Float64(1), Max: algo.Float64(10000), Title: "每多一个在途任务的扣分", HotReload: true},
		{Key: "etaWeight", Type: "float", Default: defEtaWeight, Min: algo.Float64(0), Max: algo.Float64(1), Title: "ETA 破平权重", HotReload: true},
		{Key: "maxCandidates", Type: "int", Default: 200, Min: algo.Float64(1), Max: algo.Float64(500), Title: "候选上限（宿主截断）", Unit: "辆", HotReload: false},
	}
}

// Decide 实现 algo.DispatchPlugin。
func (p *Plugin) Decide(ctx context.Context, in *algo.DispatchInput) (*algo.DispatchOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("dispatch-least-tasks: 输入为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	penalty := algo.FloatParam(in.Params, "taskPenalty", defTaskPenalty)
	etaWeight := algo.FloatParam(in.Params, "etaWeight", defEtaWeight)
	maxCand := algo.IntParam(in.Params, "maxCandidates", 200)

	cands := in.Candidates
	if maxCand > 0 && len(cands) > maxCand {
		cands = cands[:maxCand]
	}
	if len(cands) == 0 {
		return &algo.DispatchOutput{
			Reason: "宿主预过滤后无候选车辆，任务保持等待",
			Meta:   map[string]any{"strategy": "least_tasks", "evaluated": 0},
		}, nil
	}

	scores := make([]algo.CandidateScore, 0, len(cands))
	skipped := 0
	for _, v := range cands {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		eta, ok := travelSeconds(in, v)
		if !ok {
			skipped++
			continue
		}
		tasks := in.Load.ActiveTasksByVehicle[v.VehicleID] + v.QueueLen
		b := map[string]float64{
			"tasks": float64(tasks),
			"eta":   -etaWeight * eta,
		}
		score := -penalty*float64(tasks) + b["eta"]
		scores = append(scores, algo.CandidateScore{
			VehicleID: v.VehicleID,
			Score:     round6(score),
			ETA:       round6(eta),
			Breakdown: b,
		})
	}
	if len(scores) == 0 {
		return &algo.DispatchOutput{
			Reason: fmt.Sprintf("候选车辆 %d 辆均无法估算到首站点的通行时间，任务保持等待", len(cands)),
			Meta:   map[string]any{"strategy": "least_tasks", "evaluated": 0, "skippedUnreachable": skipped},
		}, nil
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score != scores[j].Score {
			return scores[i].Score > scores[j].Score
		}
		if scores[i].ETA != scores[j].ETA {
			return scores[i].ETA < scores[j].ETA
		}
		return scores[i].VehicleID < scores[j].VehicleID
	})
	ranked := scores
	if len(ranked) > defMaxRanked {
		ranked = ranked[:defMaxRanked]
	}
	best := ranked[0]
	bestTasks := int(ranked[0].Breakdown["tasks"])
	reason := fmt.Sprintf("%s 当前在途/排队任务 %d 个为最少，到首站 %.1fs，按任务数最少策略选中",
		best.VehicleID, bestTasks, best.ETA)
	return &algo.DispatchOutput{
		VehicleID: best.VehicleID,
		Ranked:    ranked,
		Reason:    reason,
		Meta: map[string]any{
			"strategy":           "least_tasks",
			"evaluated":          len(scores),
			"skippedUnreachable": skipped,
		},
	}, nil
}

func travelSeconds(in *algo.DispatchInput, v algo.VehicleSnapshot) (float64, bool) {
	from := v.Position
	to := in.Task.FirstStation
	if in.Map.TravelTimeFn != nil {
		sec, ok := in.Map.TravelTimeFn(from, to)
		if !ok || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 {
			return 0, false
		}
		return sec, true
	}
	return math.Hypot(from.X-to.X, from.Y-to.Y), true
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
