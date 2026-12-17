package defaultpolicy

import (
	"fmt"
	"sort"

	"github.com/qiuleping/RCS/internal/algo"
)

// detectDeadlocks 基于等待图（宿主预检测 + 从锁表推导）找强连通环，
// 每个环选一个受害者让行/回退，并从本轮仲裁中排除。
func (a *arbiter) detectDeadlocks(out *algo.TrafficOutput) map[string]bool {
	victims := make(map[string]bool)
	graph := a.waitGraph()
	sccs := stronglyConnected(graph)
	// 稳定输出：按环内最小车辆 ID 排序
	sort.SliceStable(sccs, func(i, j int) bool { return minString(sccs[i]) < minString(sccs[j]) })

	for _, scc := range sccs {
		if len(scc) < 2 {
			continue
		}
		sort.Strings(scc)
		victim := a.pickVictim(scc)
		if victim == "" || victims[victim] {
			continue
		}
		victims[victim] = true
		c := a.byID[victim]

		strategy := algo.DeadlockStrategyYield
		if a.rollbackMs > 0 && c.WaitedMs >= a.rollbackMs {
			strategy = algo.DeadlockStrategyRollback
		}
		reason := fmt.Sprintf("检测到 %d 车环形等待（%v），选择 %s 让行解除", len(scc), scc, victim)
		out.Deadlocks = append(out.Deadlocks, algo.DeadlockResolution{
			Cycle:    append([]string(nil), scc...),
			Strategy: strategy,
			Victim:   victim,
			Reason:   reason,
		})

		release := a.releaseFor(victim)
		for _, l := range release {
			// TH-9：本批次释放的锁不得再授权给任何车辆。
			a.released[lockID(l)] = true
		}
		if strategy == algo.DeadlockStrategyRollback {
			out.Rollbacks = append(out.Rollbacks, algo.Rollback{
				VehicleID: victim,
				ToStation: c.Position.StationID,
				Release:   release,
				Reason:    reason,
			})
		} else {
			out.Yields = append(out.Yields, algo.Yield{
				VehicleID: victim,
				Release:   release,
				Reason:    reason,
			})
		}
		if lock, ok := a.firstHeldByOther(c); ok {
			out.Denials = append(out.Denials, algo.Denial{
				VehicleID:    victim,
				Lock:         lock,
				Reason:       algo.DenialDeadlockAvoid,
				RetryAfterMs: a.retryBase * 3,
			})
		}
		out.Reasons[victim] = reason
		// 不在此处释放锁表：宿主按输出原子应用释放与授权，
		// 本周期其余车辆仍按原持有者判定，避免同批次“先授权后释放”违反 TH-8。
	}
	return victims
}

// waitGraph 合并宿主等待图与从锁表推导的等待边。
func (a *arbiter) waitGraph() map[string]map[string]string {
	g := make(map[string]map[string]string, len(a.in.Contenders))
	add := func(from, to, lock string) {
		if from == "" || to == "" || from == to {
			return
		}
		if g[from] == nil {
			g[from] = make(map[string]string, 2)
		}
		if _, ok := g[from][to]; !ok {
			g[from][to] = lock
		}
	}
	for _, e := range a.in.WaitGraph {
		add(e.From, e.To, e.Lock)
	}
	for i := range a.in.Contenders {
		c := &a.in.Contenders[i]
		if lock, ok := a.firstHeldByOther(c); ok {
			for _, h := range a.owners[lock.Key] {
				if h.VehicleID != c.VehicleID {
					add(c.VehicleID, h.VehicleID, lock.Key)
				}
			}
		}
	}
	return g
}

// firstHeldByOther 返回第一个已被其他车辆持有（未过期）的请求锁。
func (a *arbiter) firstHeldByOther(c *algo.AccessRequest) (algo.LockRef, bool) {
	for _, l := range c.Requested {
		for _, h := range a.owners[l.Key] {
			if h.VehicleID != c.VehicleID {
				return l, true
			}
		}
	}
	return algo.LockRef{}, false
}

// pickVictim 低优先级 → 等待时间短 → 车辆 ID 大（稳定）优先让行。
func (a *arbiter) pickVictim(cycle []string) string {
	best := ""
	bestRank := 99
	var bestWait int64
	for _, v := range cycle {
		c, ok := a.byID[v]
		if !ok {
			continue // 非本轮竞争者无法让行
		}
		rank := algo.PriorityRank(c.Priority)
		if a.agingMs > 0 && c.WaitedMs >= a.agingMs && rank < 2 {
			rank = 2
		}
		if best == "" || rank < bestRank || (rank == bestRank && c.WaitedMs < bestWait) ||
			(rank == bestRank && c.WaitedMs == bestWait && v > best) {
			best, bestRank, bestWait = v, rank, c.WaitedMs
		}
	}
	return best
}

// stronglyConnected Tarjan 求强连通分量，节点顺序稳定。
func stronglyConnected(g map[string]map[string]string) [][]string {
	nodes := make([]string, 0, len(g))
	seen := make(map[string]bool, len(g))
	for from, tos := range g {
		if !seen[from] {
			nodes = append(nodes, from)
			seen[from] = true
		}
		for to := range tos {
			if !seen[to] {
				nodes = append(nodes, to)
				seen[to] = true
			}
		}
	}
	sort.Strings(nodes)
	neighbors := func(n string) []string {
		tos := make([]string, 0, len(g[n]))
		for to := range g[n] {
			tos = append(tos, to)
		}
		sort.Strings(tos)
		return tos
	}

	index := 0
	idx := make(map[string]int, len(nodes))
	low := make(map[string]int, len(nodes))
	onStack := make(map[string]bool, len(nodes))
	stack := make([]string, 0, len(nodes))
	var result [][]string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		idx[v] = index
		low[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range neighbors(v) {
			if _, ok := idx[w]; !ok {
				strongConnect(w)
				if low[w] < low[v] {
					low[v] = low[w]
				}
			} else if onStack[w] && idx[w] < low[v] {
				low[v] = idx[w]
			}
		}
		if low[v] == idx[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) >= 2 {
				result = append(result, comp)
			}
		}
	}
	for _, n := range nodes {
		if _, ok := idx[n]; !ok {
			strongConnect(n)
		}
	}
	return result
}

func minString(list []string) string {
	if len(list) == 0 {
		return ""
	}
	m := list[0]
	for _, s := range list[1:] {
		if s < m {
			m = s
		}
	}
	return m
}
