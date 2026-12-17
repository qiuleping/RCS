// Package nearest 实现派单默认策略：加权评分选车（契约 3.4 默认目标函数）。
//
// 分层：
//   - 接口层：Plugin.Decide，输入 DispatchInput，输出 DispatchOutput；
//   - 策略层：score 打分、排序、理由生成；
//   - 数据/工具层：参数读取、距离/空闲时长归一化。
//
// 纯函数：不访问 I/O、不修改入参、不保留引用、不起 goroutine、无全局可变状态。
package nearest

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

// 默认权重（契约 3.6）。
const (
	defEtaWeight     = 1.0
	defQueueWeight   = 0.3
	defBatteryWeight = 0.2
	defIdleWeight    = 0.1
	defAreaWeight    = 0.2
	defIdleCapSec    = 300
	defMinBattery    = 15
	defMaxCandidates = 200
	maxRanked        = 20
)

// Plugin 加权评分派单插件。
type Plugin struct{}

// New 创建插件实例。插件无状态，可被多任务并发调用。
func New() *Plugin { return &Plugin{} }

// Meta 实现 algo.Plugin。
func (p *Plugin) Meta() algo.Meta {
	return algo.Meta{Name: "dispatch-nearest", Version: "1.0.0", Kind: algo.KindDispatch}
}

// Params 实现 algo.Plugin，字段与契约 3.6 一一对应。
func (p *Plugin) Params() []algo.ParamSpec {
	return []algo.ParamSpec{
		{Key: "etaWeight", Type: "float", Default: defEtaWeight, Min: algo.Float64(0), Max: algo.Float64(10), Title: "ETA 权重", HotReload: true},
		{Key: "queueWeight", Type: "float", Default: defQueueWeight, Min: algo.Float64(0), Max: algo.Float64(10), Title: "单车队列惩罚权重", HotReload: true},
		{Key: "batteryWeight", Type: "float", Default: defBatteryWeight, Min: algo.Float64(0), Max: algo.Float64(10), Title: "电量权重", HotReload: true},
		{Key: "idleWeight", Type: "float", Default: defIdleWeight, Min: algo.Float64(0), Max: algo.Float64(10), Title: "空闲时长权重", HotReload: true},
		{Key: "areaBalanceWeight", Type: "float", Default: defAreaWeight, Min: algo.Float64(0), Max: algo.Float64(10), Title: "区域均衡权重", HotReload: true},
		{Key: "idleCapSec", Type: "int", Default: defIdleCapSec, Min: algo.Float64(30), Max: algo.Float64(3600), Title: "空闲时长归一化上限", Unit: "s", HotReload: true},
		{Key: "maxCandidates", Type: "int", Default: defMaxCandidates, Min: algo.Float64(1), Max: algo.Float64(500), Title: "候选上限（宿主截断）", Unit: "辆", HotReload: false},
		{Key: "minBattery", Type: "int", Default: defMinBattery, Min: algo.Float64(5), Max: algo.Float64(40), Title: "电量安全线（宿主过滤用，插件只读）", Unit: "%", HotReload: true},
	}
}

// Decide 为一个 wait 任务选择车辆。
func (p *Plugin) Decide(ctx context.Context, in *algo.DispatchInput) (*algo.DispatchOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("dispatch-nearest: 输入为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	w := weights{
		eta:     algo.FloatParam(in.Params, "etaWeight", defEtaWeight),
		queue:   algo.FloatParam(in.Params, "queueWeight", defQueueWeight),
		battery: algo.FloatParam(in.Params, "batteryWeight", defBatteryWeight),
		idle:    algo.FloatParam(in.Params, "idleWeight", defIdleWeight),
		area:    algo.FloatParam(in.Params, "areaBalanceWeight", defAreaWeight),
	}
	idleCap := math.Max(1, float64(algo.IntParam(in.Params, "idleCapSec", defIdleCapSec)))
	safeSOC := float64(algo.IntParam(in.Params, "minBattery", defMinBattery))
	maxCand := algo.IntParam(in.Params, "maxCandidates", defMaxCandidates)

	cands := in.Candidates
	if maxCand > 0 && len(cands) > maxCand {
		cands = cands[:maxCand]
	}
	if len(cands) == 0 {
		return &algo.DispatchOutput{
			Reason: "宿主预过滤后无候选车辆，任务保持等待",
			Meta:   map[string]any{"evaluated": 0, "skippedUnreachable": 0, "strategy": "nearest"},
		}, nil
	}

	areaID := targetArea(in)
	pressure := areaPressure(in.Map.Areas, areaID, areaID)
	now := in.Meta.Now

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
		idle := 0.0
		if !now.IsZero() && !v.IdleSince.IsZero() {
			idle = now.Sub(v.IdleSince).Seconds()
			if idle < 0 {
				idle = 0
			}
		}
		b := map[string]float64{
			"eta":         w.eta * (-eta),
			"queue":       w.queue * (-float64(v.QueueLen)),
			"batteryMiss": w.battery * (float64(v.Battery) - safeSOC) / 100,
			"idle":        w.idle * math.Min(idle, idleCap) / idleCap,
			"areaBalance": w.area * (-areaPressure(in.Map.Areas, areaID, vArea(v))),
		}
		score := b["eta"] + b["queue"] + b["batteryMiss"] + b["idle"] + b["areaBalance"]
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
			Meta:   map[string]any{"evaluated": 0, "skippedUnreachable": skipped, "strategy": "nearest"},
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
	if len(ranked) > maxRanked {
		ranked = ranked[:maxRanked]
	}

	best := ranked[0]
	iv := findVehicle(cands, best.VehicleID)
	reason := fmt.Sprintf("%s 到首站 %.1fs、空闲 %.0fs、电量 %d%%、排队 %d 个，综合评分 %.3f 最优",
		displayCode(iv), best.ETA, idleOf(iv, now), iv.Battery, iv.QueueLen, best.Score)
	if areaID != "" && pressure > 0 {
		reason += fmt.Sprintf("；目标区域 %s 压力 %.2f", areaID, pressure)
	}

	return &algo.DispatchOutput{
		VehicleID: best.VehicleID,
		Ranked:    ranked,
		Reason:    reason,
		Meta: map[string]any{
			"strategy":           "nearest",
			"evaluated":          len(scores),
			"skippedUnreachable": skipped,
			"targetArea":         areaID,
			"areaPressure":       round6(pressure),
		},
	}, nil
}

type weights struct {
	eta, queue, battery, idle, area float64
}

func targetArea(in *algo.DispatchInput) string {
	if a := in.Task.FirstStation.AreaID; a != "" {
		return a
	}
	if in.Map.StationArea != nil {
		return in.Map.StationArea[in.Task.FirstStation.StationID]
	}
	return ""
}

// areaPressure 区域压力 = (在车数+1)/容量；容量 0 视为不限，压力 0。
// 契约公式写作 AreaPressure(targetArea, v)：目标区域的静态压力对所有候选相同，
// 无法影响排序。实现按“目标区域压力 + 车辆当前区域压力（跨区时）”计算，
// 使区域均衡项真正作用于车辆选择；同区候选退化为契约原式。见文档“契约缺口”。
func areaPressure(areas []algo.AreaLoadView, targetArea, vehicleArea string) float64 {
	p := pressureOf(areas, targetArea)
	if vehicleArea != "" && vehicleArea != targetArea {
		p += pressureOf(areas, vehicleArea)
	}
	return p
}

func pressureOf(areas []algo.AreaLoadView, areaID string) float64 {
	if areaID == "" {
		return 0
	}
	for _, a := range areas {
		if a.AreaID != areaID {
			continue
		}
		if a.Capacity <= 0 {
			return 0
		}
		return float64(a.Vehicles+1) / float64(a.Capacity)
	}
	return 0
}

func vArea(v algo.VehicleSnapshot) string {
	if v.AreaID != "" {
		return v.AreaID
	}
	return v.Position.AreaID
}

// travelSeconds 优先使用宿主注入的静态通行时间；未注入时以直线距离/1m·s⁻¹ 兜底。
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
	dx := from.X - to.X
	dy := from.Y - to.Y
	return math.Hypot(dx, dy), true
}

func findVehicle(cands []algo.VehicleSnapshot, id string) algo.VehicleSnapshot {
	for _, v := range cands {
		if v.VehicleID == id {
			return v
		}
	}
	return algo.VehicleSnapshot{VehicleID: id}
}

func displayCode(v algo.VehicleSnapshot) string {
	if v.Code != "" {
		return v.Code
	}
	return v.VehicleID
}

func idleOf(v algo.VehicleSnapshot, now time.Time) float64 {
	if now.IsZero() || v.IdleSince.IsZero() {
		return 0
	}
	s := now.Sub(v.IdleSince).Seconds()
	if s < 0 {
		return 0
	}
	return s
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
