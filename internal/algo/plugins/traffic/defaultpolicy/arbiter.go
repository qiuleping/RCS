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
	"slices"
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
// ParamSpec 表达，由 TrafficPolicy 传入。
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
		return nil, errEmptyInput
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := newArbiter(in)
	n := len(in.Contenders)
	out := &algo.TrafficOutput{
		Grants:    make([]algo.Grant, 0, n),
		Denials:   make([]algo.Denial, 0, n),
		Yields:    make([]algo.Yield, 0, n/8),
		Rollbacks: make([]algo.Rollback, 0, n/16),
		Deadlocks: make([]algo.DeadlockResolution, 0, n/32),
		Reasons:   make(map[string]string, n),
	}

	// 先标记“本批次将释放”的锁（死锁受害者 + 超时回退者），
	// 保证同批次释放的锁不会再被授权（TH-9）。
	victims := a.detectDeadlocks(out)
	a.markRollbackReleases()

	order := a.order()
	a.lockBuf = make([]algo.LockRef, 0, a.totalRequested())
	for _, ord := range order {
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
		"contenders": n,
		"grants":     len(out.Grants),
		"denials":    len(out.Denials),
		"deadlocks":  len(out.Deadlocks),
		"agingSec":   a.agingSec,
		"maxLeaseMs": a.maxLease,
	}
	return out, nil
}

var errEmptyInput = constError("traffic-priority-fifo: 输入为空")

type constError string

func (e constError) Error() string { return string(e) }

type arbiter struct {
	in         *algo.TrafficInput
	now        time.Time
	agingSec   int
	agingMs    int64
	maxLease   int
	retryBase  int
	rollbackMs int64

	owners   map[string][]algo.LockHolder // 过滤过期后的锁持有者
	byID     map[string]*algo.AccessRequest
	ranks    map[string]int
	granted  map[string]grantSet // key -> 本周期已授权集合
	released map[string]bool     // 本批次已释放的锁（type/key）
	lockBuf  []algo.LockRef
}

func newArbiter(in *algo.TrafficInput) *arbiter {
	now := in.Meta.Now
	aging := algo.IntParam(in.Params, "priorityAgingSec", intOr(in.Policy.PriorityAgingSec, defAgingSec))
	maxLease := leaseCap(in)
	maxWait := algo.IntParam(in.Params, "maxWaitBeforeRollbackMs", intOr(in.Policy.MaxWaitBeforeRollbackMs, defMaxWaitRollback))
	retry := algo.IntParam(in.Params, "retryBackoffMs", defRetryBackoffMs)

	owners := make(map[string][]algo.LockHolder, len(in.Locks.Owners))
	for key, holders := range in.Locks.Owners {
		expired := false
		for _, h := range holders {
			if !h.LeaseUntil.IsZero() && !now.IsZero() && !h.LeaseUntil.After(now) {
				expired = true
				break
			}
		}
		if !expired {
			owners[key] = holders
			continue
		}
		filtered := make([]algo.LockHolder, 0, len(holders))
		for _, h := range holders {
			if h.LeaseUntil.IsZero() || now.IsZero() || h.LeaseUntil.After(now) {
				filtered = append(filtered, h)
			}
		}
		if len(filtered) > 0 {
			owners[key] = filtered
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
		granted:    make(map[string]grantSet, len(in.Contenders)/2),
		released:   make(map[string]bool, 8),
	}
}

// leaseCap 统一租约上限来源：取 Policy 与热更新参数的最小值，保证输出恒满足
// TH-6（ValidateTraffic 以 Policy.MaxLeaseMs 为上限）。
func leaseCap(in *algo.TrafficInput) int {
	policy := in.Policy.MaxLeaseMs
	if policy <= 0 {
		policy = defMaxLeaseMs
	}
	param := algo.IntParam(in.Params, "maxLeaseMs", 0)
	if param <= 0 || param > policy {
		return policy
	}
	return param
}

func (a *arbiter) totalRequested() int {
	n := 0
	for i := range a.in.Contenders {
		n += len(a.in.Contenders[i].Requested)
	}
	return n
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
	// slices.SortStableFunc 为泛型实现，避免 sort.SliceStable 的反射开销（ALG-009）。
	slices.SortStableFunc(list, func(a, b ordered) int {
		if a.rank != b.rank {
			return b.rank - a.rank
		}
		if a.waited != b.waited {
			if a.waited > b.waited {
				return -1
			}
			return 1
		}
		da, db := a.deadline, b.deadline
		if da == 0 {
			da = 1 << 62
		}
		if db == 0 {
			db = 1 << 62
		}
		if da != db {
			if da < db {
				return -1
			}
			return 1
		}
		switch {
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		default:
			return 0
		}
	})
	return list
}

// markRollbackReleases 预标记超时回退者将释放的锁，避免同批次被其他车申请到。
func (a *arbiter) markRollbackReleases() {
	if a.rollbackMs <= 0 {
		return
	}
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		if c.WaitedMs < a.rollbackMs {
			continue
		}
		for _, l := range c.Held {
			a.released[lockID(l)] = true
		}
	}
}

func (a *arbiter) arbitrateOne(ord ordered, out *algo.TrafficOutput) {
	c := a.byID[ord.id]
	if c == nil {
		return
	}
	// 超时回退优先于继续等待
	if a.rollbackMs > 0 && c.WaitedMs >= a.rollbackMs {
		rel := a.releaseFor(c.VehicleID)
		for _, l := range rel {
			a.released[lockID(l)] = true
		}
		rb := algo.Rollback{
			VehicleID: c.VehicleID,
			ToStation: c.Position.StationID,
			Release:   rel,
			Reason:    "等待超过回退阈值，回退到安全位并释放占用",
		}
		out.Rollbacks = append(out.Rollbacks, rb)
		out.Reasons[c.VehicleID] = rb.Reason
		return
	}

	start := len(a.lockBuf)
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
		a.lockBuf = append(a.lockBuf, l)
	}
	acquired := a.lockBuf[start:]

	if len(acquired) > 0 {
		reason := "获得部分路权（首个冲突锁已拒绝）"
		if blockLock == nil {
			reason = "按优先级与等待时长获得全部请求路权"
		}
		out.Grants = append(out.Grants, algo.Grant{
			VehicleID: c.VehicleID,
			Locks:     acquired,
			LeaseMs:   a.maxLease,
			Reason:    reason,
		})
		out.Reasons[c.VehicleID] = reason
	}

	if blockLock != nil {
		code := reasonCode
		if code == algo.DenialResourceBusy && holderRank > ord.rank {
			code = algo.DenialPriorityLower
		}
		if code == releasedCode {
			code = algo.DenialResourceBusy
		}
		retry := a.retryFor(ord)
		out.Denials = append(out.Denials, algo.Denial{
			VehicleID:    c.VehicleID,
			Lock:         *blockLock,
			Reason:       code,
			RetryAfterMs: retry,
		})
		msg := "锁 " + blockLock.Key + " 暂不可用，稍后重试"
		if reasonCode == releasedCode {
			msg = "锁 " + blockLock.Key + " 本批次已释放，下一周期再申请"
		}
		if prev, ok := out.Reasons[c.VehicleID]; ok {
			out.Reasons[c.VehicleID] = prev + "；" + msg
		} else {
			out.Reasons[c.VehicleID] = msg
		}
	}
}

// releasedCode 内部哨兵：请求锁在本批次被释放，按 TH-9 不得再授权。
const releasedCode = "released_this_batch"

// conflict 返回冲突原因与现有持有者中的最高优先级；无冲突返回空串。
func (a *arbiter) conflict(vehicle string, l algo.LockRef) (string, int) {
	if a.released[lockID(l)] {
		return releasedCode, -1
	}
	count := 0
	maxRank := -1
	hasExclusive := false
	for _, h := range a.owners[l.Key] {
		if h.VehicleID == vehicle {
			continue
		}
		count++
		if r := a.ranks[h.VehicleID]; r > maxRank {
			maxRank = r
		}
		if h.Mode == algo.LockModeExclusive {
			hasExclusive = true
		}
	}
	if gs, ok := a.granted[l.Key]; ok {
		n, ex := gs.others(vehicle)
		count += n
		if n > 0 {
			if r := gs.maxRank(a.ranks); r > maxRank {
				maxRank = r
			}
		}
		if ex {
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

func (a *arbiter) reserve(vehicle string, l algo.LockRef) {
	gs := a.granted[l.Key]
	gs.add(vehicle, l.Mode)
	a.granted[l.Key] = gs
}

// grantSet 单锁的本周期授权集合。首个车辆内联，只有多车共享同一锁时才分配
// 追加切片，避免每个锁键各建一个 map（ALG-009 分配优化）。
type grantSet struct {
	first     string
	rest      []string
	count     int
	exclusive bool
}

func (g *grantSet) add(vehicle, mode string) {
	if g.count == 0 {
		g.first = vehicle
	} else {
		g.rest = append(g.rest, vehicle)
	}
	g.count++
	if mode == algo.LockModeExclusive {
		g.exclusive = true
	}
}

// others 返回除 vehicle 外的授权数及是否存在互斥授权。
func (g grantSet) others(vehicle string) (int, bool) {
	n := g.count
	if g.first == vehicle {
		n--
	}
	for _, v := range g.rest {
		if v == vehicle {
			n--
		}
	}
	return n, g.exclusive
}

// maxRank 返回本锁已授权车辆中的最高优先级（不含自己由调用方过滤）。
func (g grantSet) maxRank(ranks map[string]int) int {
	m := -1
	if g.count > 0 {
		if r := ranks[g.first]; r > m {
			m = r
		}
	}
	for _, v := range g.rest {
		if r := ranks[v]; r > m {
			m = r
		}
	}
	return m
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

func lockID(l algo.LockRef) string {
	return l.Type + "/" + l.Key
}

func intOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}
