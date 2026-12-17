// Package defaultpolicy 实现默认交通管制：优先级 + FIFO + 老化 + 容量 + 死锁解除。
//
// 分层：
//   - 接口层：Plugin.Arbitrate，批量输入全部竞争者，输出授权/拒绝/让行/回退/死锁解除；
//   - 策略层：排序与老化、锁冲突裁决、容量控制、等待图环检测与受害者选择；
//   - 数据/工具层：锁表快照、优先级换算、重试退避计算。
//
// 纯函数约束：锁表只在本地副本上更新，输出由宿主原子应用。
package defaultpolicy

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

const (
	defAgingSec        = 60
	defMaxLeaseMs      = 5000
	defMaxWaitRollback = 60000
	defRetryBackoffMs  = 300
)

// Plugin 默认交通管制插件。
type Plugin struct{}

// New 创建插件实例。
func New() *Plugin { return &Plugin{} }

// Meta 实现 algo.Plugin。
func (p *Plugin) Meta() algo.Meta {
	return algo.Meta{Name: "traffic-priority-fifo", Version: "1.0.0", Kind: algo.KindTraffic}
}

// Params 实现 algo.Plugin。容量类参数按 id 展开（elevatorCapacity.<id>）无法用
// ParamSpec 表达，由 TrafficPolicy 传入，见文档“契约缺口”。
func (p *Plugin) Params() []algo.ParamSpec {
	return []algo.ParamSpec{
		{Key: "priorityAgingSec", Type: "int", Default: defAgingSec, Min: algo.Float64(10), Max: algo.Float64(600), Title: "低优先级防饿死老化", Unit: "s", HotReload: true},
		{Key: "maxLeaseMs", Type: "int", Default: defMaxLeaseMs, Min: algo.Float64(500), Max: algo.Float64(30000), Title: "单次授权租约上限", Unit: "ms", HotReload: true},
		{Key: "junctionExclusive", Type: "bool", Default: true, Title: "路口互斥", HotReload: true},
		{Key: "oneWayEnforced", Type: "bool", Default: true, Title: "单向边强制", HotReload: true},
		{Key: "maxWaitBeforeRollbackMs", Type: "int", Default: defMaxWaitRollback, Min: algo.Float64(10000), Max: algo.Float64(180000), Title: "超时回退阈值", Unit: "ms", HotReload: true},
		{Key: "deadlockCheckCycles", Type: "int", Default: 5, Min: algo.Float64(1), Max: algo.Float64(20), Title: "宿主兜底死锁检测频率（周期）", Unit: "周期", HotReload: true},
		{Key: "retryBackoffMs", Type: "int", Default: defRetryBackoffMs, Min: algo.Float64(100), Max: algo.Float64(5000), Title: "拒绝后重试间隔基数", Unit: "ms", HotReload: true},
	}
}

// Arbitrate 实现 algo.TrafficPlugin。
func (p *Plugin) Arbitrate(ctx context.Context, in *algo.TrafficInput) (*algo.TrafficOutput, error) {
	if in == nil {
		return nil, fmt.Errorf("traffic-priority-fifo: 输入为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := newArbiter(in)
	out := &algo.TrafficOutput{
		Grants:    []algo.Grant{},
		Denials:   []algo.Denial{},
		Yields:    []algo.Yield{},
		Rollbacks: []algo.Rollback{},
		Deadlocks: []algo.DeadlockResolution{},
		Reasons:   map[string]string{},
	}

	victims := a.detectDeadlocks(out)
	for _, ord := range a.order() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if victims[ord.id] {
			continue
		}
		a.arbitrateOne(ord, out)
	}
	out.Meta = map[string]any{
		"strategy":   "priority_fifo_aging",
		"contenders": len(in.Contenders),
		"grants":     len(out.Grants),
		"denials":    len(out.Denials),
		"deadlocks":  len(out.Deadlocks),
		"agingSec":   a.agingSec,
		"maxLeaseMs": a.maxLease,
	}
	return out, nil
}

type arbiter struct {
	in         *algo.TrafficInput
	now        time.Time
	agingSec   int
	agingMs    int64
	maxLease   int
	retryBase  int
	rollbackMs int64

	owners  map[string][]algo.LockHolder // 过滤过期后的锁持有者
	byID    map[string]*algo.AccessRequest
	ranks   map[string]int
	granted map[string]map[string]string // key -> vehicleID -> mode（本周期已授权）
	reasons map[string]string
}

func newArbiter(in *algo.TrafficInput) *arbiter {
	now := in.Meta.Now
	aging := algo.IntParam(in.Params, "priorityAgingSec", intOr(in.Policy.PriorityAgingSec, defAgingSec))
	maxLease := algo.IntParam(in.Params, "maxLeaseMs", intOr(in.Policy.MaxLeaseMs, defMaxLeaseMs))
	maxWait := algo.IntParam(in.Params, "maxWaitBeforeRollbackMs", intOr(in.Policy.MaxWaitBeforeRollbackMs, defMaxWaitRollback))
	retry := algo.IntParam(in.Params, "retryBackoffMs", defRetryBackoffMs)

	owners := make(map[string][]algo.LockHolder, len(in.Locks.Owners))
	for key, holders := range in.Locks.Owners {
		active := make([]algo.LockHolder, 0, len(holders))
		for _, h := range holders {
			if h.LeaseUntil.IsZero() || now.IsZero() || h.LeaseUntil.After(now) {
				active = append(active, h)
			}
		}
		if len(active) > 0 {
			owners[key] = active
		}
	}
	byID := make(map[string]*algo.AccessRequest, len(in.Contenders))
	ranks := make(map[string]int, len(in.Contenders))
	agingMs := int64(aging) * 1000
	for i := range in.Contenders {
		c := &in.Contenders[i]
		byID[c.VehicleID] = c
		rank := algo.PriorityRank(c.Priority)
		if agingMs > 0 && c.WaitedMs >= agingMs && rank < 2 {
			rank = 2
		}
		ranks[c.VehicleID] = rank
	}
	return &arbiter{
		in:         in,
		now:        now,
		agingSec:   aging,
		agingMs:    agingMs,
		maxLease:   maxLease,
		retryBase:  retry,
		rollbackMs: int64(maxWait),
		owners:     owners,
		byID:       byID,
		ranks:      ranks,
		granted:    make(map[string]map[string]string, 32),
		reasons:    map[string]string{},
	}
}

type ordered struct {
	id       string
	rank     int
	waited   int64
	deadline int64
}

func (a *arbiter) order() []ordered {
	list := make([]ordered, 0, len(a.in.Contenders))
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		list = append(list, ordered{id: c.VehicleID, rank: a.ranks[c.VehicleID], waited: c.WaitedMs, deadline: c.DeadlineMs})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].rank != list[j].rank {
			return list[i].rank > list[j].rank
		}
		if list[i].waited != list[j].waited {
			return list[i].waited > list[j].waited
		}
		di, dj := list[i].deadline, list[j].deadline
		if di == 0 {
			di = 1 << 62
		}
		if dj == 0 {
			dj = 1 << 62
		}
		if di != dj {
			return di < dj
		}
		return list[i].id < list[j].id
	})
	return list
}

func (a *arbiter) arbitrateOne(ord ordered, out *algo.TrafficOutput) {
	c := a.byID[ord.id]
	if c == nil {
		return
	}
	// 超时回退优先于继续等待
	if a.rollbackMs > 0 && c.WaitedMs >= a.rollbackMs {
		rel := a.releaseFor(c.VehicleID)
		rb := algo.Rollback{
			VehicleID: c.VehicleID,
			ToStation: c.Position.StationID,
			Release:   rel,
			Reason:    fmt.Sprintf("等待 %dms 超过回退阈值 %dms，回退到 %s 释放占用", c.WaitedMs, a.rollbackMs, c.Position.StationID),
		}
		out.Rollbacks = append(out.Rollbacks, rb)
		out.Reasons[c.VehicleID] = rb.Reason
		return
	}

	acquired := make([]algo.LockRef, 0, len(c.Requested))
	var blockLock *algo.LockRef
	reasonCode := ""
	holderRank := -1
	for i := range c.Requested {
		l := c.Requested[i]
		code, hrank := a.conflict(c.VehicleID, l)
		if code != "" {
			blockLock = &c.Requested[i]
			reasonCode = code
			holderRank = hrank
			break
		}
		a.reserve(c.VehicleID, l)
		acquired = append(acquired, l)
	}

	if len(acquired) > 0 {
		lease := a.maxLease
		if lease <= 0 {
			lease = defMaxLeaseMs
		}
		reason := "获得部分路权（首个冲突锁已拒绝）"
		if blockLock == nil {
			reason = "按优先级与等待时长获得全部请求路权"
		}
		out.Grants = append(out.Grants, algo.Grant{
			VehicleID: c.VehicleID,
			Locks:     acquired,
			LeaseMs:   lease,
			Reason:    reason,
		})
		a.reasons[c.VehicleID] = reason
	}

	if blockLock != nil {
		code := reasonCode
		if code == algo.DenialResourceBusy && holderRank > ord.rank {
			code = algo.DenialPriorityLower
		}
		retry := a.retryFor(ord)
		reason := fmt.Sprintf("%s 被占用：锁 %s/%s，%dms 后重试", reasonText(code), blockLock.Type, blockLock.Key, retry)
		out.Denials = append(out.Denials, algo.Denial{
			VehicleID:    c.VehicleID,
			Lock:         *blockLock,
			Reason:       code,
			RetryAfterMs: retry,
		})
		if prev, ok := a.reasons[c.VehicleID]; ok {
			a.reasons[c.VehicleID] = prev + "；" + reason
		} else {
			a.reasons[c.VehicleID] = reason
		}
	}
	if msg, ok := a.reasons[c.VehicleID]; ok {
		out.Reasons[c.VehicleID] = msg
	}
}

// conflict 返回冲突原因与现有持有者中的最高优先级；无冲突返回空串。
// 直接扫描锁表与本周期占用，避免为每次裁决分配切片。
func (a *arbiter) conflict(vehicle string, l algo.LockRef) (string, int) {
	count := 0
	maxRank := -1
	hasExclusive := false
	for _, h := range a.owners[l.Key] {
		if h.VehicleID == vehicle {
			continue
		}
		count++
		if r := a.rankOf(h.VehicleID); r > maxRank {
			maxRank = r
		}
		if h.Mode == algo.LockModeExclusive {
			hasExclusive = true
		}
	}
	for v, mode := range a.granted[l.Key] {
		if v == vehicle {
			continue
		}
		count++
		if r := a.rankOf(v); r > maxRank {
			maxRank = r
		}
		if mode == algo.LockModeExclusive {
			hasExclusive = true
		}
	}
	switch l.Type {
	case algo.LockTypeElevator:
		cap := a.in.Policy.ElevatorCapacity[l.Key]
		if cap <= 0 {
			cap = 1
		}
		if l.Mode == algo.LockModeExclusive && count > 0 {
			return algo.DenialResourceBusy, maxRank
		}
		if count+1 > cap {
			return algo.DenialCapacityFull, maxRank
		}
	case algo.LockTypeArea:
		cap := a.in.Policy.AreaCapacity[l.Key]
		if cap <= 0 {
			return "", maxRank
		}
		if l.Mode == algo.LockModeExclusive && count > 0 {
			return algo.DenialResourceBusy, maxRank
		}
		if count+1 > cap {
			return algo.DenialCapacityFull, maxRank
		}
	case algo.LockTypeJunction:
		if a.junctionExclusive() && count > 0 {
			return algo.DenialResourceBusy, maxRank
		}
	default:
		if l.Mode == algo.LockModeExclusive {
			if count > 0 {
				return algo.DenialResourceBusy, maxRank
			}
		} else if hasExclusive {
			return algo.DenialResourceBusy, maxRank
		}
	}
	return "", maxRank
}

func (a *arbiter) rankOf(vehicle string) int {
	return a.ranks[vehicle]
}

func (a *arbiter) reserve(vehicle string, l algo.LockRef) {
	if a.granted[l.Key] == nil {
		a.granted[l.Key] = make(map[string]string, 2)
	}
	a.granted[l.Key][vehicle] = l.Mode
}

func (a *arbiter) junctionExclusive() bool {
	if v, ok := a.in.Params["junctionExclusive"]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return a.in.Policy.JunctionExclusive
}

func (a *arbiter) retryFor(ord ordered) int {
	base := a.retryBase
	if base <= 0 {
		base = defRetryBackoffMs
	}
	mult := 3 - ord.rank
	if mult < 1 {
		mult = 1
	}
	return base * mult
}

func (a *arbiter) releaseFor(vehicle string) []algo.LockRef {
	c := a.byID[vehicle]
	if c == nil {
		return nil
	}
	rel := make([]algo.LockRef, len(c.Held))
	copy(rel, c.Held)
	return rel
}

func reasonText(code string) string {
	switch code {
	case algo.DenialPriorityLower:
		return "优先级低于持有者"
	case algo.DenialCapacityFull:
		return "容量已满"
	case algo.DenialDeadlockAvoid:
		return "为避免死锁"
	case algo.DenialOneWayConflict:
		return "单向冲突"
	default:
		return "资源被占用"
	}
}

func intOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}
