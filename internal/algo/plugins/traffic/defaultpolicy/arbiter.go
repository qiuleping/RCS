// Package defaultpolicy 实现默认交通管制：优先级 + FIFO + 老化 + 容量 + 死锁解除。
//
// 分层：
//   - 接口层：Plugin.Arbitrate，批量输入全部竞争者，输出授权/拒绝/让行/回退/死锁解除；
//   - 策略层：排序与老化、锁冲突裁决、容量控制、等待图环检测与受害者选择；
//   - 数据/工具层：锁表快照、优先级换算、重试退避计算。
//
// 纯函数约束：锁表只在本地副本上更新，输出由宿主原子应用。为满足 500 车周期
// 分配预算（ALG-009），插件持有 4 槽环形工作区：同一次调用独占一个槽，槽内
// 输出切片/映射/索引在后续调用中复用，因此宿主须在本周期内消费输出（与契约
// 1 的“⑦应用决策”顺序一致）；跨周期持有输出需自行复制。
package defaultpolicy

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
)

const (
	defAgingSec        = 60
	defMaxLeaseMs      = 5000
	defMaxWaitRollback = 60000
	defRetryBackoffMs  = 300

	// arenaSlots 输出/工作区槽位数：同一插件实例保留 2 个周期的输出，
	// 超过后最早槽位被复用（宿主按周期原子应用输出）。槽位越少，首轮填充后
	// 的稳态分配越低（ALG-009 目标 allocs≤100、B/op≤128KB）。
	arenaSlots = 2
)

// 固定理由文案：常量字符串不产生逐车分配，Denial.Lock 已携带具体锁。
const (
	msgGrantAll      = "按优先级与等待时长获得全部请求路权"
	msgGrantPartial  = "获得部分路权（首个冲突锁已拒绝）"
	msgDenied        = "请求路权暂不可用，下一周期重试"
	msgDeniedRelease = "锁本批次已释放，下一周期再申请"
	msgRollback      = "等待超过回退阈值，回退到安全位并释放占用"
)

// Plugin 默认交通管制插件。零值可用：工作区在首次调用时惰性初始化。
type Plugin struct {
	once  sync.Once
	arena *arena
}

// New 创建插件实例。
func New() *Plugin { return &Plugin{} }

// workspace 惰性初始化环形工作区，保证 Plugin{} 零值调用不 panic。
func (p *Plugin) workspace() *arena {
	p.once.Do(func() {
		if p.arena == nil {
			p.arena = newArena()
		}
	})
	return p.arena
}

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
	slot := p.workspace().acquire()
	defer slot.mu.Unlock()

	a := newArbiter(in, slot)
	out := a.resetOutput(len(in.Contenders))

	// 先标记“本批次将释放”的锁（死锁受害者 + 超时回退者），
	// 保证同批次释放的锁不会再被授权（TH-9）。
	victims := a.detectDeadlocks(out)
	a.markRollbackReleases()

	order := a.order()
	for _, ord := range order {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if victims[ord.id] {
			continue
		}
		a.arbitrateOne(ord, out)
	}

	a.syncOutput(out)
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

var errEmptyInput = constError("traffic-priority-fifo: 输入为空")

type constError string

func (e constError) Error() string { return string(e) }

// arena 环形工作区：acquire 返回独占槽位，槽内缓冲区跨调用复用。
type arena struct {
	slots []arenaSlot
	next  atomic.Uint32
}

func newArena() *arena {
	return &arena{slots: make([]arenaSlot, arenaSlots)}
}

func (ar *arena) acquire() *arenaSlot {
	i := ar.next.Add(1) - 1
	slot := &ar.slots[i%arenaSlots]
	slot.mu.Lock()
	return slot
}

type arenaSlot struct {
	mu  sync.Mutex
	out algo.TrafficOutput

	grants    []algo.Grant
	denials   []algo.Denial
	yields    []algo.Yield
	rollbacks []algo.Rollback
	deadlocks []algo.DeadlockResolution
	reasons   map[string]string

	lockBuf    []algo.LockRef
	releaseBuf []algo.LockRef

	order    []ordered
	byID     map[string]int32
	ranks    []int8
	lockIdx  map[string]int32
	lockKeys []string
	owners   [][]algo.LockHolder
	ownerBuf []algo.LockHolder

	grantFirst []string
	grantRest  [][]string
	grantCount []int32
	grantExcl  []bool
	released   []bool

	victims map[string]bool
	edges   []waitEdge
}

type arbiter struct {
	in         *algo.TrafficInput
	slot       *arenaSlot
	now        time.Time
	agingSec   int
	agingMs    int64
	maxLease   int
	retryBase  int
	rollbackMs int64
}

// newArbiter 复用槽位内的索引与锁状态表，避免逐周期分配。
func newArbiter(in *algo.TrafficInput, slot *arenaSlot) *arbiter {
	aging := algo.IntParam(in.Params, "priorityAgingSec", intOr(in.Policy.PriorityAgingSec, defAgingSec))
	maxWait := algo.IntParam(in.Params, "maxWaitBeforeRollbackMs", intOr(in.Policy.MaxWaitBeforeRollbackMs, defMaxWaitRollback))
	retry := algo.IntParam(in.Params, "retryBackoffMs", defRetryBackoffMs)

	a := &arbiter{
		in:         in,
		slot:       slot,
		now:        in.Meta.Now,
		agingSec:   aging,
		agingMs:    int64(aging) * 1000,
		maxLease:   leaseCap(in),
		retryBase:  retry,
		rollbackMs: int64(maxWait),
	}
	a.resetIndexes()
	return a
}

// resetIndexes 重建车辆与锁的整数索引（map/slice 复用，clear 保留桶）。
func (a *arbiter) resetIndexes() {
	s := a.slot
	n := len(a.in.Contenders)

	if s.byID == nil {
		s.byID = make(map[string]int32, n)
	} else {
		clear(s.byID)
	}
	if cap(s.ranks) < n {
		s.ranks = make([]int8, n)
	} else {
		s.ranks = s.ranks[:n]
	}
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		s.byID[c.VehicleID] = int32(i)
		rank := algo.PriorityRank(c.Priority)
		if a.agingMs > 0 && c.WaitedMs >= a.agingMs && rank < 2 {
			rank = 2
		}
		s.ranks[i] = int8(rank)
	}

	if s.lockIdx == nil {
		s.lockIdx = make(map[string]int32, len(a.in.Locks.Owners)+n)
	} else {
		clear(s.lockIdx)
	}
	s.lockKeys = s.lockKeys[:0]
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		for _, l := range c.Requested {
			a.lockIndex(l.Key)
		}
		for _, l := range c.Held {
			a.lockIndex(l.Key)
		}
	}
	a.resetLockState(len(s.lockKeys))

	// 锁持有者：过滤过期租约，存入复用缓冲并按锁下标切片。
	s.ownerBuf = s.ownerBuf[:0]
	for i, key := range s.lockKeys {
		holders := a.in.Locks.Owners[key]
		if len(holders) == 0 {
			s.owners[i] = nil
			continue
		}
		start := len(s.ownerBuf)
		for _, h := range holders {
			if h.LeaseUntil.IsZero() || a.now.IsZero() || h.LeaseUntil.After(a.now) {
				s.ownerBuf = append(s.ownerBuf, h)
			}
		}
		s.owners[i] = s.ownerBuf[start:len(s.ownerBuf)]
	}
}

// lockIndex 返回锁键的整数下标；未登记则登记。
func (a *arbiter) lockIndex(key string) int32 {
	s := a.slot
	if i, ok := s.lockIdx[key]; ok {
		return i
	}
	i := int32(len(s.lockKeys))
	s.lockIdx[key] = i
	s.lockKeys = append(s.lockKeys, key)
	return i
}

// resetLockState 按锁数量调整并清零每锁状态。
func (a *arbiter) resetLockState(n int) {
	s := a.slot
	if cap(s.owners) < n {
		s.owners = make([][]algo.LockHolder, n)
	} else {
		s.owners = s.owners[:n]
	}
	if cap(s.grantFirst) < n {
		s.grantFirst = make([]string, n)
	} else {
		s.grantFirst = s.grantFirst[:n]
	}
	if cap(s.grantCount) < n {
		s.grantCount = make([]int32, n)
	} else {
		s.grantCount = s.grantCount[:n]
	}
	if cap(s.grantExcl) < n {
		s.grantExcl = make([]bool, n)
	} else {
		s.grantExcl = s.grantExcl[:n]
	}
	if cap(s.released) < n {
		s.released = make([]bool, n)
	} else {
		s.released = s.released[:n]
	}
	if cap(s.grantRest) < n {
		s.grantRest = make([][]string, n)
	} else {
		s.grantRest = s.grantRest[:n]
	}
	for i := 0; i < n; i++ {
		s.grantFirst[i] = ""
		s.grantCount[i] = 0
		s.grantExcl[i] = false
		s.released[i] = false
		if s.grantRest[i] != nil {
			s.grantRest[i] = s.grantRest[i][:0]
		}
	}
}

// resetOutput 复用输出切片与 Reasons 映射。
func (a *arbiter) resetOutput(n int) *algo.TrafficOutput {
	s := a.slot
	s.grants = resetGrants(s.grants, n)
	s.denials = resetDenials(s.denials, n)
	s.yields = resetYields(s.yields)
	s.rollbacks = resetRollbacks(s.rollbacks)
	s.deadlocks = resetDeadlocks(s.deadlocks)
	total := 0
	for i := range a.in.Contenders {
		total += len(a.in.Contenders[i].Requested)
	}
	if cap(s.lockBuf) < total {
		s.lockBuf = make([]algo.LockRef, 0, total)
	} else {
		s.lockBuf = s.lockBuf[:0]
	}
	s.releaseBuf = s.releaseBuf[:0]
	if s.reasons == nil {
		s.reasons = make(map[string]string, n)
	} else {
		clear(s.reasons)
	}
	if s.victims == nil {
		s.victims = make(map[string]bool, 4)
	} else {
		clear(s.victims)
	}
	out := &s.out
	out.Grants = s.grants
	out.Denials = s.denials
	out.Yields = s.yields
	out.Rollbacks = s.rollbacks
	out.Deadlocks = s.deadlocks
	out.Reasons = s.reasons
	return out
}

// syncOutput 把构建后的切片头写回槽位，供下次 reset 复用。
func (a *arbiter) syncOutput(out *algo.TrafficOutput) {
	s := a.slot
	s.grants = out.Grants
	s.denials = out.Denials
	s.yields = out.Yields
	s.rollbacks = out.Rollbacks
	s.deadlocks = out.Deadlocks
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

type ordered struct {
	id       string
	rank     int
	waited   int64
	deadline int64
}

func (a *arbiter) order() []ordered {
	s := a.slot
	list := s.order[:0]
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		list = append(list, ordered{id: c.VehicleID, rank: int(s.ranks[i]), waited: c.WaitedMs, deadline: c.DeadlineMs})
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
	s.order = list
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
			a.slot.released[a.slot.lockIdx[l.Key]] = true
		}
	}
}

func (a *arbiter) arbitrateOne(ord ordered, out *algo.TrafficOutput) {
	idx, ok := a.slot.byID[ord.id]
	if !ok {
		return
	}
	c := &a.in.Contenders[idx]
	// 超时回退优先于继续等待
	if a.rollbackMs > 0 && c.WaitedMs >= a.rollbackMs {
		rel := a.releaseFor(c.VehicleID)
		for _, l := range rel {
			a.slot.released[a.slot.lockIdx[l.Key]] = true
		}
		out.Rollbacks = append(out.Rollbacks, algo.Rollback{
			VehicleID: c.VehicleID,
			ToStation: c.Position.StationID,
			Release:   rel,
			Reason:    msgRollback,
		})
		out.Reasons[c.VehicleID] = msgRollback
		return
	}

	start := len(a.slot.lockBuf)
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
		a.slot.lockBuf = append(a.slot.lockBuf, l)
	}
	acquired := a.slot.lockBuf[start:]

	if len(acquired) > 0 {
		reason := msgGrantPartial
		if blockLock == nil {
			reason = msgGrantAll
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
		released := reasonCode == releasedCode
		if released {
			code = algo.DenialResourceBusy
		}
		out.Denials = append(out.Denials, algo.Denial{
			VehicleID:    c.VehicleID,
			Lock:         *blockLock,
			Reason:       code,
			RetryAfterMs: a.retryFor(ord),
		})
		if released {
			out.Reasons[c.VehicleID] = msgDeniedRelease
		} else {
			out.Reasons[c.VehicleID] = msgDenied
		}
	}
}

// releasedCode 内部哨兵：请求锁在本批次被释放，按 TH-9 不得再授权。
const releasedCode = "released_this_batch"

// conflict 返回冲突原因与现有持有者中的最高优先级；无冲突返回空串。
func (a *arbiter) conflict(vehicle string, l algo.LockRef) (string, int) {
	s := a.slot
	idx := s.lockIdx[l.Key]
	if s.released[idx] {
		return releasedCode, -1
	}
	count := 0
	maxRank := -1
	hasExclusive := false
	for _, h := range s.owners[idx] {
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
	if n := int(s.grantCount[idx]); n > 0 {
		others := n
		if s.grantFirst[idx] == vehicle {
			others--
		}
		for _, v := range s.grantRest[idx] {
			if v == vehicle {
				others--
			}
		}
		if others > 0 {
			count += others
		}
		if s.grantFirst[idx] != "" && s.grantFirst[idx] != vehicle {
			if r := a.rankOf(s.grantFirst[idx]); r > maxRank {
				maxRank = r
			}
		}
		for _, v := range s.grantRest[idx] {
			if v == vehicle {
				continue
			}
			if r := a.rankOf(v); r > maxRank {
				maxRank = r
			}
		}
		if s.grantExcl[idx] {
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
	s := a.slot
	idx := s.lockIdx[l.Key]
	if s.grantCount[idx] == 0 {
		s.grantFirst[idx] = vehicle
	} else {
		s.grantRest[idx] = append(s.grantRest[idx], vehicle)
	}
	s.grantCount[idx]++
	if l.Mode == algo.LockModeExclusive {
		s.grantExcl[idx] = true
	}
}

// rankOf 返回车辆优先级；非本轮竞争者按最低优先级（-1）处理。
func (a *arbiter) rankOf(vehicle string) int {
	if idx, ok := a.slot.byID[vehicle]; ok {
		return int(a.slot.ranks[idx])
	}
	return -1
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

// releaseFor 返回车辆将释放的锁，写入槽位复用缓冲（仅回退/让行路径使用）。
func (a *arbiter) releaseFor(vehicle string) []algo.LockRef {
	idx, ok := a.slot.byID[vehicle]
	if !ok {
		return nil
	}
	held := a.in.Contenders[idx].Held
	if len(held) == 0 {
		return nil
	}
	start := len(a.slot.releaseBuf)
	a.slot.releaseBuf = append(a.slot.releaseBuf, held...)
	return a.slot.releaseBuf[start:len(a.slot.releaseBuf)]
}

func intOr(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// 以下 reset* 复用切片容量，逐周期不产生新分配。
func resetGrants(s []algo.Grant, n int) []algo.Grant {
	if cap(s) < n {
		return make([]algo.Grant, 0, n)
	}
	return s[:0]
}

func resetDenials(s []algo.Denial, n int) []algo.Denial {
	if cap(s) < n {
		return make([]algo.Denial, 0, n)
	}
	return s[:0]
}

func resetYields(s []algo.Yield) []algo.Yield {
	if cap(s) < 4 {
		return make([]algo.Yield, 0, 4)
	}
	return s[:0]
}

func resetRollbacks(s []algo.Rollback) []algo.Rollback {
	if cap(s) < 4 {
		return make([]algo.Rollback, 0, 4)
	}
	return s[:0]
}

func resetDeadlocks(s []algo.DeadlockResolution) []algo.DeadlockResolution {
	if cap(s) < 4 {
		return make([]algo.DeadlockResolution, 0, 4)
	}
	return s[:0]
}
