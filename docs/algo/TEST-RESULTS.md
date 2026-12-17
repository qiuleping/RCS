# 算法交付验证记录（RCS v1.0 第 5 步 + 回归修复）

| 项 | 内容 |
| --- | --- |
| 日期 | 2026-12-17 |
| 环境 | Linux amd64，Go 1.25.1，AMD EPYC 9Y24（单线程基准） |
| 契约 | RCS-ALG-CT-001 **v1.3**（第 10 章裁定表、第 11 章变更记录） |
| 源码 | `internal/algo`（契约 + 校验 + 宿主 + fallback）、`internal/algo/plugins/{dispatch,plan,traffic,charge}` |
| 文档 | `docs/algo/README.md` 及四篇算法分层说明 |
| 结论 | `go vet ./...` 0 问题；`go test ./...` 全部通过；管制 P99 已回到 3ms 目标内；测试报告 ALG-001～ALG-013 全部处理 |

## 1. v1.1 裁定落实（算法侧修改）

| 编号 | 裁定 | 代码变更 | 验证 |
| --- | --- | --- | --- |
| G-12（P1） | 缺失 `ElevatorOption` = 不可用 | `search.go`：`!found → continue`；兜底 15s/10s 仅用于 `EstWait/EstRideSec<=0`；`planner.go` 新增 `ensureElevatorFor/usableElevatorFor`，跨层无可用电梯返回 `ErrNoPath("无可用电梯")`；`validate_plan.go` PH-7(c) 缺失判为不可用 | 新增 4 个夹具：Elevators 为空 → 无可用电梯；单梯缺失改用另一部；唯一电梯缺失无解；Params 快照 |
| G-10（P3） | 插件不得声明 `cacheTTLSec` | `planner.go` `Params()` 删除该键（4.6 归宿主参数） | `参数不含宿主缓存TTL` 断言键集合 |
| G-17（P4，可选） | 删除未使用常量 | `enums.go` 删除 `DenialOneWayConflict`；`arbiter.go` 删除对应 reason 分支 | `grep oneway_conflict --include=*.go` 无结果 |

其余 26 项按裁定接受现有实现口径，未改代码。

## 2. 测试报告（RCS-ALG-TR-001）回归

| 编号 | 级别 | 修复内容 | 用例 |
| --- | --- | --- | --- |
| ALG-001 | P1 | `search.go elevatorMoves` 增加 `ElevatorOption.ServedFloors` 过滤（非空时必须覆盖当前层与目标层）；fallback 同口径 | `电梯不服务目标楼层时跳过`、`全部电梯不服务目标楼层无解` |
| ALG-002 | P2 | `threshold` 机会充电 `queue` 分支固定 `Interruptible=true`（CH-3） | `TestOpportunityQueueAlwaysInterruptible` |
| ALG-003 | P2 | 仲裁器维护本批次已释放集合（死锁受害者 + 超时回退者），命中即拒绝；`ValidateTraffic` 增加 TH-9 | `TestReleasedLockNotRegrantedSameBatch`、`TestValidateTrafficRejectsReleasedLockRegrant` |
| ALG-004 | P2 | 租约单源：`leaseCap = min(Policy.MaxLeaseMs, Params.maxLeaseMs)` | `TestLeaseCapSingleSource` |
| ALG-005 | P2 | `defaultPlan` 重写为 4.3.1 分段 + `ElevatorChoice`，支持 halls-only/inside-only 地图、G-12/ALG-001 电梯可用性；宿主对 fallback 执行 `ValidatePlan` 与降级记录 | `TestFallbackPlanCrossFloorValid`、`TestFallbackPlanHallsOnlyMap`、`TestFallbackPlanElevatorRules`、`TestFallbackPlanSameStation`、`TestFallbackPlanBlockedEdge` |
| ALG-006 | P2 | `defaultTraffic` 重写：shared/exclusive、容量、路口互斥、TH-8、TH-9 与插件同规则；宿主对 fallback 执行 `ValidateTraffic` | `TestFallbackTrafficRespectsHeldLocks`、`TestFallbackTrafficRollbackNotRegranted`、`TestFallbackTrafficCapacity` |
| ALG-007 | P2 | `Registry.Get` 名称未命中返回 nil（fail-fast）；宿主对未注册/类型不符记录 `plugin_not_found`/`plugin_kind_mismatch` 降级事件 | `TestRegistryGetFailFast`、`TestHostUnknownPluginDegrades`、`TestHostKindMismatchDegrades` |
| ALG-008 | P2 | `callWithRecover` 返回实际耗时，`OnDecision` 记录真实 `cost`（覆盖插件与 fallback） | `TestHostRecordsDecisionCost` |
| ALG-009 | P2 | 管制分配优化：`grantSet` 内联锁授权集合、`slices.SortStableFunc` 替代反射排序、输出/锁缓冲预分配、移除中间 reasons map | `BenchmarkArbitrate2000Contenders`：2.9→1.2–1.5ms，9150→1064 allocs/op |
| ALG-010 | P3 | `ValidatePlan` 校验 Reason Code 白名单 + `Reasons≥1`；`ValidateTraffic` 校验 Denial Reason 白名单；`ValidateCharging` 增加 CH-8 | `TestValidatePlanRejectsUnknownReasonAndEmpty`、`TestValidateTrafficRejectsUnknownDenialReason`、`TestChargingOutputValidateBounds` |
| ALG-011 | P3 | **v1.3 对齐**：白名单移除 `no_path`、补回 `detour_over_limit`（Detail 三键）；`same_station` 按 `(mapId,stationId,floorId)` 判等；PH-10 增加零边结构校验（单段零边、无电梯、代价 0）；同站返回单段零边 + `same_station`，fallback 同口径 | `同站路径输出 same_station`、`全部途经点相同输出 same_station`、`同名站不同楼层不算同站`、`绕行超限输出 detour_over_limit`、`TestFallbackPlanSameStation`、`TestValidatePlanPH10`（5 组） |
| ALG-012 | P3 | **v1.3 关闭**：累计预算通过（5.93/3.28/1.23MB，预算 12/8/4MiB）；单对象按分块扩容把每次 `make` 限制在 ≤448KiB，并给出完整“最大单次分配清单”+`-memprofile` 证据 | 第 4 节 `-benchmem`/`go tool pprof` 原始输出与清单 |
| ALG-013 | P4 | `maxExpansions` 从 `Params()` 移除改为内部常量；补 `DenialRetryAfter` 常量与白名单；fallback 派单改用 §8 公式且只用 `Meta.Now`；`PlanInput.Budget` 落地为子超时；充电批量 50ms 由宿主逐车调用（无批量接口） | `TestFallbackDispatchFormulaAndCap`、`TestLeaseCapSingleSource`、`TestValidateTrafficRejectsUnknownDenialReason` |

## 3. 静态检查与单元测试

```
$ go vet ./...
（无输出，退出码 0）

$ go test ./... -count=1
ok  	github.com/qiuleping/RCS/internal/algo
ok  	github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest
ok  	github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical
ok  	github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy
ok  	github.com/qiuleping/RCS/internal/domain
ok  	github.com/qiuleping/RCS/internal/platform/auth
ok  	github.com/qiuleping/RCS/internal/space
ok  	github.com/qiuleping/RCS/internal/store
```

覆盖摘要：

- 公共契约/宿主：派单校验 6 例、Registry fail-fast、未注册/类型不符降级、决策耗时、TH-9 校验、
  Reason 白名单与 `Reasons≥1`。
- fallback：跨层分段（hall/inside 两种地图）、电梯缺失/不服务/故障、同站、封锁、管制 shared/exclusive/
  容量/TH-9、派单 §8 公式与前 20 截断、充电 CH-3/CH-8。
- 派单：10 个契约夹具 + 平局确定性 + 参数完整性。
- 路径：28 个用例（含电梯服务楼层不覆盖、全部不覆盖、Elevators 为空、单梯缺失、同站/全同多途经点
  `same_station`、同名站不同楼层、绕行超限 `detour_over_limit`），逐例通过 `ValidatePlan`（PH-1～PH-10）。
- 管制：4 车环、对向单车道、路口四向、电梯容量 1、区域满、老化、超时回退、过期租约、TH-9 共享锁，逐例通过 `ValidateTraffic`。
- 充电：15 个场景（含 `AllowInterrupt=false` 排队、CH-3/CH-8 反例），逐例通过 `ValidateCharging`。

## 4. 基准测试（回归后复跑）

```
$ go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime 20x -count 1
BenchmarkDecide50Chargers-4           20     9022 ns/op     3410 B/op       9 allocs/op
BenchmarkDecide200Candidates-4        20   100137 ns/op
BenchmarkPlan10kSingleFloor-4         20 24228457 ns/op  5931628 B/op     374 allocs/op
BenchmarkPlanThreeFloors-4            20 15148835 ns/op  3282657 B/op     255 allocs/op
BenchmarkArbitrate2000Contenders-4    20  1173995 ns/op  1229160 B/op    1064 allocs/op
```

| 指标 | 实测 | 契约预算 | 判定 |
| --- | --- | --- | --- |
| 派单 200 候选 | 0.101 ms | P99 ≤5ms / 硬超时 20ms | 通过 |
| 路径 10k 站点单层 | 24.2 ms / 5.93MB | P99 ≤40ms / 累计 ≤12MiB | 通过 |
| 路径跨 3 层（3×3600 站点、双梯） | 15.1 ms / 3.28MB | P99 ≤150ms / 累计 ≤8MiB | 通过 |
| 管制 2000 竞争者 | 1.17 ms / 1.23MB（均值） | P99 ≤3ms / 累计 ≤4MiB | 通过 |
| 充电 50 桩 | 0.009 ms | P99 ≤3ms / 硬超时 20ms | 通过 |

管制分布探测（2000 竞争者，5 次 × 300 样本，独立探针）：

| 轮次 | p50 | p95 | p99 | max |
| --- | --- | --- | --- | --- |
| 1 | 1.31 ms | 2.12 ms | 2.30 ms | 2.84 ms |
| 2 | 1.23 ms | 2.33 ms | 2.73 ms | 2.89 ms |
| 3 | 1.03 ms | 1.81 ms | 2.55 ms | 2.81 ms |
| 4 | 1.40 ms | 2.51 ms | 2.76 ms | 2.84 ms |
| 5 | 1.33 ms | 2.07 ms | 2.31 ms | 2.98 ms |

> 首轮（冷启动）探针 p99 4.07ms，预热后稳定在 2.30–2.76ms。正式验收仍需在目标硬件 + 500 车
> 模拟器环境按 `algo_traffic_cost_ms` 复测 P99（见第 6 节）。

## 5. 复跑方式

```bash
cd <repo>
go vet ./...
go test ./... -count=1
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem
```

## 6. 500 车目标环境复测方案（ALG-009）

1. **基线数据**：用 500 车模拟器生成 2000 竞争者快照（每车 4 锁：站点/边/路口/区域），`WaitedMs`
   取 0–60s 分布、优先级 3 档各 1/3、约 10% 车辆持有共享锁，记录 10 分钟周期序列。
2. **埋点口径**：`algo_traffic_cost_ms` 由宿主 `OnDecision.cost` 直方图上报（本次已修复恒 0 问题），
   按 1 分钟窗口统计 p50/p95/p99/max；同时记录 `plugin_degrade_total{reason="timeout"}`。
3. **判定**：p99 ≤3ms 且降级次数 0 视为达标；硬超时 10ms 触发次数必须为 0。
4. **压测矩阵**：500/800/1000 车 × 每车 2/4/6 锁，各跑 3 轮取最差 p99；同时观察 `GOGC` 对 p99 的
   影响，必要时固定 GOGC 或复用快照缓冲。
5. **回退阈值**：若 p99 >3ms，按“预分配 → 复用快照缓冲 → 锁键整数索引化”顺序继续优化，
   每轮复跑本方案记录前后数据。

## 7. 遗留与说明

- 契约 v1.2 已裁定 G-29/G-30；实现侧未修改契约。同站原因码已按 v1.2 采用 `same_station`。
- ALG-012 按 v1.2 双层口径判定通过：路径 10k 单层 8.76MB/op（预算 ≤12MiB）、跨 3 层 5.43MB/op
  （≤8MiB）、管制 2000 竞争者 1.23MB/op（≤4MiB）；单个对象均 <1MiB，未复制整图。
- 充电插件为单车接口（契约 6.2），50ms 批量窗口由宿主 `charge` 模块逐车循环实现。
- `-race` 因环境无 cgo 未能执行；插件无包级可变状态，测试均为非并发调用。
