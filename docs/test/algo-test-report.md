# RCS v1.0 算法分支测试报告（internal/algo）

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ALG-TR-001 |
| 版本 | v1.0 |
| 日期 | 2026-12-17 |
| 测试对象 | 分支 `trae/agent-18bc1763360c797a`，commit `c79beac`（c79beacfe89d2efeab0df2c3e15aa50a9e789ab3） |
| 测试范围 | `internal/algo`：公共契约、宿主校验函数、宿主调用/降级、内置 fallback、5 个插件 |
| 契约基线 | [algorithm-contracts.md](../algorithm-contracts.md) v1.1（RCS-ALG-CT-001，含 G-01～G-28 裁定） |
| 需求基线 | [requirements.md](../requirements.md) v1.0 草案、[scope-baseline.md](../scope-baseline.md) |
| 环境 | Linux 6.18.5 x86_64，Go 1.25.1，Intel Xeon Platinum 8582C，5 vCPU，无 gcc（race 不可用） |
| 结论 | 静态检查与既有单测全绿；基准 4/5 项达标；发现 **1 项 P1、8 项 P2、3 项 P3、1 项 P4**，建议修复 P1/P2 后回归再放行 |

---

## 1. 结论摘要

1. `go vet ./internal/algo/...`、`go test ./internal/algo/... -count=1`、`go test ./... -count=1` 全部通过：6 个算法包、29 个 Test 函数、63 个用例（含子用例）0 失败。
2. 接口签名、输入输出字段、核心枚举、硬超时（20/250/10/20ms）、G-10/G-12/G-17 裁定落实与契约 v1.1 一致。
3. 性能：派单、路径（10k/3 层）、充电达到契约目标；**管制 2000 竞争者 P99 4.9～6.2ms，未达 3ms 目标**（未超 10ms 硬超时）。路径 10k P99 31.9～38.2ms，距 40ms 目标余量约 5%。
4. 发现的关键功能缺陷：
   - **P1**：路径插件未按 `ElevatorOption.ServedFloors` 过滤电梯，会选择“不服务目标楼层”的电梯，输出被 `ValidatePlan` 的 PH-7 拒绝并降级，跨层任务在电梯分层服务/检修时不可用。
   - **P2**：充电插件 `AllowInterrupt=false` 时排队输出 `interruptible=false`，违反 CH-3，整类场景降级。
   - **P2**：TH-9 未实现——同批次 `Rollback/Yield` 释放的共享锁可被本批再授权，`ValidateTraffic` 也未校验 TH-9。
   - **P2**：`maxLeaseMs` 双来源（`TrafficPolicy` 与 `Params`），参数热更新大于策略值时每周期输出违反 TH-6 并降级。
   - **P2**：内置 fallback 跨层路径不符合 PH-1/PH-2/PH-7（或 halls-only 地图直接失败）；fallback 管制可输出违反 TH-8 的授权，且宿主未校验 fallback。
   - **P2**：插件未注册/名称错误时宿主静默回退；决策耗时固定记 0，`algo_*_cost_ms` 观测缺失。
5. 放行建议：**暂不放行算法分支验收**。修复 P1 与 P2（至少 ALG-001～ALG-008）后按第 7 节命令回归；ALG-009 需在 500 车目标环境复测确认。

| 统计 | 数量 |
| --- | --- |
| 通过 | 见第 3、5 节逐项“通过”结论（接口/字段/枚举/超时/边界场景） |
| 偏差 | 13 项（P1 × 1、P2 × 8、P3 × 3、P4 × 1） |

---

## 2. 环境、命令与原始结果

### 2.1 环境

| 项 | 值 |
| --- | --- |
| 操作系统 | Linux 6.18.5 x86_64（容器） |
| Go | go1.25.1 linux/amd64 |
| CPU | Intel(R) Xeon(R) Platinum 8582C，5 vCPU（共享云环境） |
| CGO / race | CGO_ENABLED=0；无 gcc，`-race` 无法执行 |
| 仓库 | `/workspace/RCS-5392sit0`（本地检出 `origin/trae/agent-18bc1763360c797a`） |
| 基线差异 | 仓库内 `docs/algorithm-contracts.md`、`requirements.md`、`scope-baseline.md` 与共享基线 MD5 完全一致 |

### 2.2 命令

```bash
cd /workspace/RCS-5392sit0
go vet ./internal/algo/...
go test ./internal/algo/... -count=1 -v
go test ./... -count=1
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem
CGO_ENABLED=1 go test -race ./internal/algo/... -count=1   # 无 gcc，构建失败
```

### 2.3 原始结果

`go vet`：

```text
$ go vet ./internal/algo/...
（无输出，退出码 0）
```

`go test`（包级）：

```text
$ go test ./internal/algo/... -count=1
ok  	github.com/qiuleping/RCS/internal/algo	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy	0.004s

$ go test ./... -count=1
# 全仓 33 个包：10 个 ok、23 个 no test files，0 失败
```

用例统计：`=== RUN Test...` 29 个 Test 函数，`--- PASS` 63 条（含子用例），`--- FAIL` 0 条。主要子用例：

```text
--- PASS: TestPlanFixtures (21 子用例：同层/拥堵/封锁/单向/禁行/跨层单梯/多梯/故障/缺失/参数/途经点/确定性...)
--- PASS: TestFourCarDeadlockResolved / TestOppositeSingleLanePriority / TestJunctionExclusive
--- PASS: TestElevatorCapacityOne / TestAreaCapacityFull / TestAgingPreventsStarvation / TestRollbackOnMaxWait
--- PASS: TestExpiredLeaseNotBlocking
--- PASS: TestNoChargerBehaviors (queue/standby/keep_working) / TestChargerFaultSkipped / TestLowBatteryUnreachable
--- PASS: TestDecideFixtures (10 场景) / TestDeterminism / TestParamsMatchContract
--- PASS: TestHostFallbackOnInvalidPlugin
```

race 检测：

```text
$ CGO_ENABLED=1 go test -race ./internal/algo/... -count=1
cgo: C compiler "gcc" not found: exec: "gcc": executable file not found in $PATH
FAIL	github.com/qiuleping/RCS/internal/algo [build failed]
```

> 竞态未验证。插件无包级可变状态、无 goroutine，但并发安全仍建议在具备 gcc 的环境补 `-race`。

---

## 3. 契约一致性核对

### 3.1 接口签名（契约 2.1 / 第 3～6 章）

| 契约接口 | 实现（[meta.go](../../internal/algo/meta.go)） | 结论 |
| --- | --- | --- |
| `Plugin.Meta() Meta` / `Params() []ParamSpec` | 一致 | 通过 |
| `DispatchPlugin.Decide(ctx, *DispatchInput) (*DispatchOutput, error)` | 一致 | 通过 |
| `PathPlannerPlugin.Plan(ctx, *PlanInput) (*PlanOutput, error)` | 一致 | 通过 |
| `TrafficPlugin.Arbitrate(ctx, *TrafficInput) (*TrafficOutput, error)` | 一致 | 通过 |
| `ChargingPolicyPlugin.Decide(ctx, *ChargingInput) (*ChargingOutput, error)` | 一致 | 通过 |

### 3.2 输入输出字段

| 契约结构 | 实现文件 | 字段核对 | 结论 |
| --- | --- | --- | --- |
| `SnapshotMeta/StationRef/VehicleProfile/VehicleSnapshot/TaskSnapshot/ActionSnapshot` | snapshot.go | 逐字段一致 | 通过 |
| `DispatchInput/DispatchMapView/AreaLoadView/LoadView/DispatchHistory` | dispatch.go | 逐字段一致 | 通过 |
| `DispatchOutput/CandidateScore` | dispatch.go | 一致；`Reason` 必填、`ValidUntil` 可选 | 通过 |
| `PlanInput/Waypoint/GraphView/EdgeView/ConnectorView/DynamicView/ElevatorOption/PlanWeights` | plan.go | 一致；`GraphView` 为 interface（G-03）、无 `MapID` 字段 | 通过 |
| `PlanOutput/PlanSegment/ElevatorChoice/DecisionReason` | plan.go | 一致；无 `ValidUntil`（G-11） | 通过 |
| `TrafficInput/AccessRequest/LockRef/LockTableView/LockHolder/QueueView/QueueEntry/WaitForEdge/TrafficPolicy` | traffic.go | 一致 | 通过 |
| `TrafficOutput/Grant/Denial/Yield/Rollback/DeadlockResolution` | traffic.go | 一致；`Denial.RetryAfterMs` 存在 | 通过 |
| `ChargingInput/ChargingVehicle/ChargeThresholds/ChargerView/ChargePolicy/ChargeContext` | charging.go | 一致 | 通过 |
| `ChargingOutput` | charging.go | 一致；五档 `Priority` 与 6.3 一致 | 通过 |

### 3.3 枚举

| 枚举组 | 契约取值 | 实现 | 结论 |
| --- | --- | --- | --- |
| `Kind` | 4 值 | 4 值 | 通过 |
| 车辆状态 | 7 值 | 7 值 | 通过 |
| 优先级 | high/normal/low/none | 4 值 | 通过 |
| 锁类型/模式 | station/edge/junction/area/elevator；exclusive/shared | 一致 | 通过 |
| Denial 原因 | resource_busy/priority_lower/deadlock_avoid/capacity_full/retry_after | 前 4 个有常量；`retry_after` 无常量（字段 `RetryAfterMs` 存在） | 偏差（P4，ALG-013） |
| Plan 原因码 / 触发原因 | 4 值 / 7 值 | 一致 | 通过 |
| 电梯/充电桩状态、充电动作、无桩策略、桩类型、途经点类型、死锁策略 | 契约全量 | 一致 | 通过 |
| `oneway_conflict` | v1.0 已删除（G-17） | Go 代码无引用 | 通过 |

### 3.4 超时预算

| 算法 | 契约硬超时 | Host 实现 | 结论 |
| --- | --- | --- | --- |
| 派单 | 20ms | `InvokeDispatch` 20ms | 通过 |
| 路径 | 250ms（宿主+校验 ≤50ms，端到端 P99 ≤300ms） | `InvokePlan` 250ms | 通过（校验耗时未单独计量） |
| 管制 | 10ms | `InvokeTraffic` 10ms | 通过 |
| 充电 | 20ms/车 | `InvokeCharging` 20ms | 通过 |
| 充电批量 50ms | ≤50 车/批 | 未提供批量入口 | 偏差（P4，见 7.2 遗留） |

超时与 panic 隔离实测（独立探针）：派单插件睡眠 60ms，宿主 20.3ms 返回降级结果并记录 `sleep:timeout`；panic 插件被隔离并记录 `panic:panic`，调度不中断。

### 3.5 参数表

| 插件 | 契约参数 | 实现 | 结论 |
| --- | --- | --- | --- |
| `dispatch-nearest` | 8 个（3.6） | 8 个键、默认/范围/热生效一致 | 通过 |
| `dispatch-least-tasks` | 第二种策略（3.7 交付物） | 3 个自有参数 | 通过 |
| `plan-hierarchical-astar` | 9 个（4.6）；`cacheTTLSec` 不得声明 | 9 个契约键 + **`maxExpansions`** | 偏差（P4，ALG-013）；G-10 已落实 |
| `traffic-priority-fifo` | 7 个标量（5.6） | 7 个一致；map 类走 `TrafficPolicy` | 通过（双来源问题见 ALG-004） |
| `charge-threshold` | 6.6 基础键 + `batteryDrainPerSec` | 10 个键一致；按车型键由宿主解析 | 通过 |

### 3.6 降级与校验

| 项 | 结论 | 证据 |
| --- | --- | --- |
| panic / 超时隔离并降级 | 通过 | 独立探针 P-H1/P-H2 |
| 非法输出 → 校验失败 → 降级 | 通过 | `TestHostFallbackOnInvalidPlugin` |
| 插件未注册/名称错误 | **不通过**：静默回退，无降级记录 | ALG-007 |
| fallback 输出合规性 | **不通过**：路径/管制均可能非法 | ALG-005/006 |
| 决策耗时观测 | **不通过**：`OnDecision` 恒为 0 | ALG-008 |
| 校验覆盖 TH-9 / CH-8 / 枚举白名单 | **部分缺失** | ALG-003/010 |

### 3.7 v1.1 裁定落实抽查

| 裁定 | 要求 | 实测 | 结论 |
| --- | --- | --- | --- |
| G-10（P3） | `Params()` 不含 `cacheTTLSec` | 参数快照无该键；仅注释/测试文本出现 | 通过 |
| G-12（P1） | 缺失电梯=不可用；全不可用返回 `ErrNoPath("无可用电梯")`；15s/10s 仅补 0 值 | `Elevators` 为空/唯一梯缺失返回无解；`EstWait/EstRideSec=0` 时输出 15s/10s | 部分通过（服务楼层过滤缺失，ALG-001） |
| G-17（P4） | 删除 `DenialOneWayConflict`，插件不产出 `oneway_conflict` | Go 代码 0 引用 | 通过 |

---

## 4. 基准与耗时对照

### 4.1 基准均值（`-benchtime=50x -count=3`）

| 基准 | 实测均值 | 契约目标 | 判定 |
| --- | --- | --- | --- |
| `BenchmarkDecide200Candidates` | 95.99～112.77 µs | P99 ≤5ms；硬超时 20ms | 通过 |
| `BenchmarkPlan10kSingleFloor` | 24.73～25.77 ms | P99 ≤40ms；硬超时 250ms | 通过（余量小） |
| `BenchmarkPlanThreeFloors` | 13.81～15.31 ms | P99 ≤150ms | 通过 |
| `BenchmarkArbitrate2000Contenders` | **2.90～3.36 ms** | P99 ≤3ms；硬超时 10ms | **未达目标**（ALG-009） |
| `BenchmarkDecide50Chargers` | 8.29～10.06 µs | P99 ≤3ms；硬超时 20ms | 通过 |

### 4.2 P99 实测（独立探针，同环境）

| 场景 | p50 | p95 | p99 | max | 契约目标 | 判定 |
| --- | --- | --- | --- | --- | --- | --- |
| 派单 200 候选（n=500×3） | 0.101～0.102 ms | 0.128～0.365 ms | 0.529～0.572 ms | 2.68 ms | ≤5ms | 通过 |
| 路径 10k 单层（n=100×2） | 23.0～23.4 ms | 29.9～30.5 ms | 31.9～38.2 ms | 42.1 ms | ≤40ms | 通过（余量约 5%） |
| 路径跨 3 层（n=100×2） | 13.2～13.4 ms | 18.8～19.7 ms | 20.9～21.3 ms | 24.0 ms | ≤150ms | 通过 |
| 管制 2000 竞争者（n=300×3） | 2.45～2.66 ms | 3.52～4.84 ms | **4.91～6.17 ms** | 7.20 ms | ≤3ms | **未达标**（硬超时 10ms 内） |
| 充电 50 桩（n=500×2） | 12.2～12.9 µs | 18.2～35.2 µs | 23.7～42.1 µs | 487 µs | ≤3ms | 通过 |

### 4.3 内存分配（`-benchmem`）

| 基准 | B/op | allocs/op | 备注 |
| --- | --- | --- | --- |
| 派单 200 候选 | 60,300 | 418 | 正常 |
| 路径 10k 单层 | 8,764,639 | 392 | 与契约 7.4“>1MB/次”红线存在解释冲突（ALG-012） |
| 路径跨 3 层 | 5,427,597 | 273 | 同上 |
| 管制 2000 竞争者 | 2,184,349 | 9,150 | 同上；alloc 次数偏多 |
| 充电 50 桩 | 3,410 | 9 | 正常 |

> 基准为共享云环境单次采样，需在目标硬件、500 车、P99 统计口径下复测；本报告按“同环境实测”判定。

---

## 5. 重点边界场景

### 5.1 电梯缺失 / 不可用

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| `Elevators` 为空，图有电梯连接器 | 返回 `ErrNoPath("无可用电梯")` | `TestPlanFixtures/Elevators为空视为无可用电梯` |
| 唯一电梯缺失 | 返回 `ErrNoPath("无可用电梯")` | `TestPlanFixtures/唯一电梯缺失无解` |
| 双梯缺一，另一部可用 | 改用存在的电梯，路径不含缺失梯 | `TestPlanFixtures/单梯缺失时改用另一部` |
| 电梯 `fault/offline/disabled` | 跳过；全部故障返回无解 | `电梯故障时切换`、`全部电梯故障无解` |
| 电梯存在但 `EstWait/EstRideSec=0` | 使用 15s/10s 兜底，输出 ETA 38.3s | 独立探针 P-B2（符合 G-12） |
| **电梯存在但 `ServedFloors` 不含目标楼层** | **插件仍选择该梯，输出被 PH-7 拒绝（降级）** | **独立探针 P-B1（ALG-001）** |

### 5.2 无可用充电桩

| 场景 | 结果 | 证据 |
| --- | --- | --- |
| 空闲、低于机会阈值、无桩（queue/standby/keep_working） | 分别 `wait`/`wait`/`keep_working`，无假充电任务 | `TestNoChargerBehaviors` |
| 电量 ≤ 强制阈值、无可达桩 | `wait`（或按策略 keep），符合 G-23/G-24 | `TestLowBatteryUnreachable`、探针 P-C3 |
| 桩故障/离线/禁用 | 跳过故障桩，另选可用桩 | `TestChargerFaultSkipped` |
| 到桩电量不足（CH-6） | 不选该桩，按无桩策略处理 | `TestLowBatteryUnreachable` |
| 机会充电排队 + `AllowInterrupt=false` | **输出 `queue + interruptible=false`，违反 CH-3（降级）** | **独立探针 P-C1（ALG-002）** |

### 5.3 单向边由宿主过滤

| 项 | 结果 |
| --- | --- |
| 路径插件对单向边逆向 | 拒绝逆向（`TestPlanFixtures/单向边不得逆向`），PH-2 校验兜底 |
| 管制插件是否产出 `oneway_conflict` | 不产出；Go 代码 0 引用（G-17） |
| TH-4 责任边界 | `TrafficInput` 无拓扑，插件无法校验；符合 5.2 补充 1、7.2（宿主构造 `Requested` 前过滤、授权前复核） |
| 风险 | 宿主若传入逆向 `Requested`，插件会照常授权；该场景只能由宿主集成测试覆盖，本次无法在插件层验证 |

### 5.4 批次内锁释放（TH-9）

| 输入 | 输出 | 校验 | 结论 |
| --- | --- | --- | --- |
| v-low 低优先级等待 70s，`Held=A1(shared)`；v-high 请求 `A1(shared)`；锁表 A1=v-low 有效、容量 10 | `Rollbacks(v-low, release=A1)` + `Grants(v-high, A1 shared)` | `ValidateTraffic` 通过 | **违反 TH-9**（输入自洽、可复现） |
| v-low `Held=S-1` 但锁表 S-1 租约过期；v-high 请求 S-1 | 同批回退释放 + 授权 | 通过 | TH-9 失效（依赖输入不一致） |
| 两车等待图成环，v-1 被选为受害者让行释放 S-1；v-2 请求 S-1（锁表未列出） | `Yields(v-1, S-1)` + `Grants(v-2, S-1)` | 通过 | TH-9 失效（防御缺口） |

建议：仲裁器维护 `releasedKeys` 集合，本批冲突判定与授权均跳过；`ValidateTraffic` 增加 TH-9 检查。独占锁在锁表一致时可被现有持有者检查挡住，但共享锁路径可稳定复现。

### 5.5 其他边界

| 场景 | 结果 | 结论 |
| --- | --- | --- |
| 派单无候选 | `VehicleID=""`，`Reason="无满足条件的车辆: 候选集为空"`，校验通过 | 通过（SCH-005 判据 2） |
| 派单全部候选不可达 | 空决策 + 可解释 Reason | 通过 |
| 单站路径（起点=终点） | 1 段、`Reasons` 为空，校验通过 | 违反 2.4（≥1 条），ALG-011 |
| 管制租约来源冲突（Policy 5000 / Params 8000） | `LeaseMs=8000`，TH-6 拒绝 | ALG-004 |
| 宿主无插件 | 静默返回 fallback，`degraded=0` | ALG-007 |
| 宿主决策耗时 | `OnDecision` 收到 `0ns` | ALG-008 |
| fallback 跨层路径 | 单段跨层 + `ELEV:` 伪边（PH-2 非法）；halls-only 地图报“无可用电梯连接” | ALG-005 |
| fallback 管制 shared 请求 | 无视他人 exclusive 持有，输出违反 TH-8 | ALG-006 |

---

## 6. 缺陷与偏差清单

> 级别：P1 阻断/功能不可用；P2 重要（场景降级、安全规则、可观测性）；P3 次要；P4 建议/文档同步。
> 归属：`插件` = `internal/algo/plugins/*`；`宿主` = `internal/algo/host.go|registry.go|fallback.go|validate_*.go`。
> 复现探针在仓库外独立副本 `/tmp/algo-probe` 执行，未修改被测仓库；探针输入参数见第 5 节与本节。

| ID | 级别 | 归属 | 摘要 |
| --- | --- | --- | --- |
| ALG-001 | P1 | 插件（路径） | 未按 `ElevatorOption.ServedFloors` 过滤电梯，跨层输出被 PH-7 拒绝 |
| ALG-002 | P2 | 插件（充电） | `AllowInterrupt=false` 时排队输出 `interruptible=false`，违反 CH-3 |
| ALG-003 | P2 | 插件（管制）+ 校验 | TH-9 未实现：同批释放的共享锁可再授权，校验函数不检查 |
| ALG-004 | P2 | 插件（管制） | `maxLeaseMs` 双来源，参数热更新大于策略值时违反 TH-6 |
| ALG-005 | P2 | 宿主 fallback | 跨层 fallback 不符合 PH-1/PH-2/PH-7；halls-only 地图不可用 |
| ALG-006 | P2 | 宿主 fallback | 管制 fallback 可输出违反 TH-8 的授权，容量/路口也未校验 |
| ALG-007 | P2 | 宿主 | 插件未注册/名称错误时静默回退，违反 7.3 fail-fast |
| ALG-008 | P2 | 宿主 | 决策耗时恒为 0，`algo_*_cost_ms` 观测缺失（7.1/NFR-002） |
| ALG-009 | P2 | 插件（管制） | 2000 竞争者 P99 4.91～6.17ms，未达 3ms 目标 |
| ALG-010 | P3 | 校验 | `DecisionReason.Code`、`Denial.Reason` 表外值通过；CH-8 未校验 |
| ALG-011 | P3 | 插件（路径）/校验 | 单站路径 `Reasons` 为空；校验未要求 ≥1 条 |
| ALG-012 | P3 | 插件（路径/管制） | 单次分配 8.76MB / 2.18MB，触及 7.4 “>1MB/次”红线口径 |
| ALG-013 | P4 | 契约/实现 | `maxExpansions` 越界参数、`retry_after` 常量缺失、fallback 公式与 §8 不一致、`Budget` 未用 |

### ALG-001（P1）路径插件选择不服务目标楼层的电梯

- **位置**：[search.go](../../internal/algo/plugins/plan/hierarchical/search.go) `elevatorMoves`（333～400 行）只遍历 `ConnectorView.ServedFloors`，未校验 `ElevatorOption.ServedFloors`；`ensureElevatorFor` 虽有校验，但不约束搜索最终选择。
- **复现**：2 层双梯图，`EL-1 ServedFloors=[1,2] EstWait=40`，`EL-2 ServedFloors=[1] EstWait=5`，两个连接器均声明服务 1/2 层，规划 S(1F)→G(2F)。
- **期望**：只能选择服务 1、2 层的 EL-1；若无可用梯则 `ErrNoPath("无可用电梯")`。
- **实际**：`ElevatorChoices[0]=EL-2`；`ValidatePlan` 返回 `非法输出 [PH-7] 电梯 "EL-2" 不可用或未服务 1→2`，宿主降级。
- **影响**：电梯分时段/分层服务、检修或数据不一致时，跨层任务每次规划失败并降级，可能长期挂起（FLR-003）。
- **建议**：`elevatorMoves` 增加 `if len(opt.ServedFloors)>0 && (!containsInt(opt.ServedFloors, f) || !containsInt(opt.ServedFloors, floor)) { continue }`；补“单梯服务楼层不覆盖”夹具。

### ALG-002（P2）充电排队输出不可中断，违反 CH-3

- **位置**：[policy.go](../../internal/algo/plugins/charge/threshold/policy.go) 机会充电 `queue` 分支传入 `cfg.policy.AllowInterrupt`。
- **复现**：电量 45%，桩 `r-1` 状态 charging、队列 1、ETA 20s，`Policy.AllowInterrupt=false`、`OpportunityEnabled=true`。
- **期望**：`queue` 动作 `Interruptible=true`（CH-3：`interruptible=false` 仅允许 `charge_now`）；或返回 `wait`。
- **实际**：`action=queue, chargerId=r-1, interruptible=false, priority=60`；`ValidateCharging` 返回 `[CH-3]`，宿主降级。
- **影响**：关闭机会充电中断的配置下，所有“空闲低电量 + 桩忙可排队”场景降级，机会充电策略失效。
- **建议**：`queue` 固定 `Interruptible=true`；补 `AllowInterrupt=false` 夹具。

### ALG-003（P2）TH-9 批次内释放锁仍被再授权

- **位置**：[arbiter.go](../../internal/algo/plugins/traffic/defaultpolicy/arbiter.go) `arbitrateOne`/`detectDeadlocks` 无“本批释放集合”；[validate_traffic.go](../../internal/algo/validate_traffic.go) 未实现 TH-9。
- **复现（输入自洽）**：v-low（low，等待 70s，`Held=A1 shared`）触发超时回退；v-high（high）请求 `A1 shared`；锁表 `A1=v-low shared`（租约有效），`AreaCapacity[A1]=10`。
- **期望**：A1 本批只释放、不授权；下一周期位置更新后再授权（5.4 TH-9、5.5 批次顺序）。
- **实际**：同一输出同时含 `Rollback(v-low, release=A1)` 与 `Grant(v-high, A1)`；`ValidateTraffic` 通过。
- **补充**：当 `Held` 声明持有但锁表缺失/租约过期时，独占锁也会出现同批释放+授权（探针 P-T1/P-T2），说明缺少防御。
- **影响**：违反 TH-9 安全规则；共享场景容量仍计入旧持有者，直接风险有限，但规则与校验均未落地，后续扩展易演变为真实占用冲突。
- **建议**：仲裁器维护 `releasedKeys map[string]bool`，冲突判定与授权跳过；校验函数增加 TH-9；补共享锁/独占锁两组回归。

### ALG-004（P2）租约上限双来源导致热更新后持续降级

- **位置**：`newArbiter` 优先读 `Params["maxLeaseMs"]`，`ValidateTraffic` 按 `TrafficPolicy.MaxLeaseMs` 校验。
- **复现**：`Policy.MaxLeaseMs=5000`，`Params.maxLeaseMs=8000`。
- **期望**：输出 `LeaseMs ∈ (0, 5000]`（TH-6），或统一以热更新参数为准并同步校验。
- **实际**：`Grant.LeaseMs=8000`，`ValidateTraffic` 返回 `[TH-6]`，宿主降级。
- **影响**：契约 5.6 允许热更新 `maxLeaseMs`（500～30000）；一旦参数大于策略值，管制每周期全部降级，路权停摆。
- **建议**：`lease = min(Policy.MaxLeaseMs, Params.maxLeaseMs)`，或明确唯一事实源并让校验读取同一值；补参数冲突用例。

### ALG-005（P2）跨层 fallback 路径不合契约 / 不可用

- **位置**：[fallback.go](../../internal/algo/fallback.go) `defaultPlan/simplePath`。
- **复现**：1F `S→H1-1`、2F `I1-2→G`，连接器 `Halls/Inside` 完整，规划 S→G。
- **期望**：按 4.3.1 输出两段 + `ElevatorChoice`，通过 PH-1～PH-9；或明确返回无解由宿主挂起告警。
- **实际**：单段 `Stations=[S H1-1 I1-1 I1-2 G]`、`Edges=[E1 ELEV:EL-1 E2]`，`ValidatePlan` 返回 `[PH-2] Edges 3 与 Stations 5 不匹配`；若地图只有厅位（`Inside` 为空，符合 4.3.1-5），直接返回 `无可用电梯连接 1F → 2F`。
- **影响**：插件超时/非法输出后的兜底路径跨层不可执行或不可用；`Host.InvokePlan` 对 fallback 结果不做校验，问题被静默带出。
- **建议**：fallback 复用分段/电梯选择约定；宿主对 fallback 也执行 `ValidatePlan`，失败时挂起并告警。

### ALG-006（P2）管制 fallback 可输出违反 TH-8 的授权

- **位置**：`fallback.go` `defaultTraffic` 仅判断 `l.Mode=="exclusive"`，未按持有者模式与容量校验。
- **复现**：v1 请求 `edge E1 shared`，锁表 `E1` 被 v9 以 exclusive 持有且未过期。
- **期望**：拒绝（TH-8：不得授权已被他人 exclusive 持有且未过期的锁），给 `RetryAfterMs`。
- **实际**：`Grant(v1, E1 shared)`，无 Denial；`ValidateTraffic` 返回 `[TH-8]`。
- **影响**：插件失败后的兜底管制可能直接下发冲突授权；fallback 同样未校验电梯/区域容量、路口互斥。
- **建议**：fallback 复用与插件一致的冲突/容量判定；对外返回前执行 `ValidateTraffic`。

### ALG-007（P2）插件不可用/名称错误时静默回退

- **位置**：[host.go](../../internal/algo/host.go) `InvokeDispatch` 等 `p == nil` 直接调用 fallback；[registry.go](../../internal/algo/registry.go) `Get` 名称未命中返回 `list[0]`。
- **复现**：空 Registry 调用 `InvokeDispatch(ctx,"dispatch-nearest",in)` → 返回 fallback（vehicle=v2），`err=nil`，`OnDegrade` 未触发；注册 A 后请求不存在的名称 → 静默使用 A。
- **期望**：契约 7.3 “不可用插件启动时报错拒绝启动（fail fast），不静默回退”；至少记录降级告警（ALG-003 判据 2）。
- **影响**：配置错误、插件漏注册被掩盖，运维误以为已切换算法；排障困难。
- **建议**：`Registry.Get` 名称未命中返回 nil；`Host` 对 nil/类型不符返回错误或降级事件，启动期做注册校验。

### ALG-008（P2）决策耗时未采集

- **位置**：`host.go` 所有 `h.decision(..., 0, ...)`；`callWithRecover` 不返回耗时。
- **复现**：注册正常派单插件，`OnDecision` 收到 `cost=0ns`。
- **期望**：每次调用记录实际耗时，支撑契约 3.7/4.7/5.7/6.7 的 `algo_*_cost_ms` 与 NFR-002 验收。
- **影响**：决策日志 `cost_ms` 恒 0，无法观测 P99、无法做性能回归告警。
- **建议**：`callWithRecover` 返回 `time.Duration`，或 `Invoke*` 内计时后传入 `OnDecision`。

### ALG-009（P2）管制 2000 竞争者 P99 未达 3ms

- **数据**：`BenchmarkArbitrate2000Contenders` 均值 2.90～3.36ms；独立分布测量 p50 2.45～2.66ms、p95 3.52～4.84ms、p99 4.91～6.17ms、max 7.20ms。
- **期望**：契约 5.5/5.7 目标 P99 ≤3ms；硬超时 10ms。
- **实际**：P99 超目标约 1.6～2.1 倍，未超 10ms 硬超时。
- **影响**：500 车/2000 竞争者规模下管制阶段占用调度周期比例偏高，余量不足以覆盖生产负载抖动。
- **建议**：针对 9,150 allocs/op 做分配优化（复用 map/切片、减少 `Requested` 复制），在目标硬件与 500 车模拟器复测 P99；同时确认“3ms 目标”的硬件口径。

### ALG-010（P3）校验函数枚举与 CH-8 覆盖缺口

- **复现**：
  - `ValidatePlan` 接受 `DecisionReason.Code="unknown_code_xyz"`；
  - `ValidateTraffic` 接受 `Denial.Reason="not_an_enum"`；
  - `ValidateCharging` 对 `Charging=true、Battery=96 > Target=95` 的 `charge_now` 返回 nil（未执行 CH-8）。
- **期望**：契约 2.5 枚举越界应拒绝；7.2 要求 `ValidateCharging` 覆盖 CH-1～CH-9。
- **影响**：自研/替换插件输出可穿透校验，非法决策进入执行链的风险。
- **建议**：补充原因码白名单、Denial 原因白名单、CH-8 达标必须 `wait` 的校验。

### ALG-011（P3）单站路径缺少 Reasons

- **复现**：`Waypoints=[S,S]`，输出 1 段、`Reasons=[]`，`ValidatePlan` 返回 nil。
- **期望**：契约 2.4 要求 `PlanOutput.Reasons ≥1`；可输出“起终点相同”类原因，或宿主对同站任务短路不调用插件。
- **影响**：可解释性验收（9.2）不满足；日志无原因。
- **建议**：插件补 `same_station` 原因；校验增加非空断言。

### ALG-012（P3）单次分配量触及 7.4 红线口径

- **数据**：路径 10k 单层 8.76MB/op、跨 3 层 5.43MB/op；管制 2000 竞争者 2.18MB/op。
- **契约**：7.4 “插件内禁止分配大对象（>1MB/次）；禁止整图复制”。
- **分析**：未复制整图，但按站点数增长的多张 map/切片合计超过 1MB。是否属“单对象”红线需架构确认。
- **影响**：500 车高频调用时 GC 压力与延迟抖动；与 ALG-009 可能同源。
- **建议**：按图规模预分配/复用缓冲，评估 arena；请架构明确 7.4 口径。

### ALG-013（P4）契约/实现文档对齐项

1. `plan-hierarchical-astar.Params()` 多出 `maxExpansions`（契约 4.6 未定义），建议移入内部常量或补录契约。
2. `Denial.Reason` 契约列出 `retry_after`，代码无对应常量（`RetryAfterMs` 字段已存在），建议删除文档值或补常量。
3. fallback 派单评分与契约 §8 原式量纲不一致（电量项相差 100 倍，且多 idle 项）；`defaultDispatch` 使用 `time.Since` 而非 `Meta.Now`，破坏回放确定性。
4. `PlanInput.Budget` 未被插件使用（宿主固定 250ms），与默认值一致但字段语义未落地；充电批量 50ms 无入口。

---

## 7. 回归与放行建议

### 7.1 回归顺序与验收门槛

1. 修复 ALG-001（P1）→ 新增“电梯服务楼层不覆盖”用例 → 跨层规划返回可用梯或 `ErrNoPath`，`ValidatePlan` 通过。
2. 修复 ALG-002～ALG-004（P2）→ 新增 `AllowInterrupt=false` 排队、TH-9 共享/独占、租约参数冲突三组用例。
3. 修复 ALG-005～ALG-008（P2）→ fallback 输出逐例过 `Validate*`；缺失插件 fail-fast/降级；`OnDecision.cost > 0`。
4. ALG-009 在目标硬件/500 车环境复测 P99；未达标则做分配优化后再判。
5. P3/P4 随版本修复，不阻塞 P0 主流程，但需登记。

回归命令：

```bash
cd /workspace/RCS-5392sit0
go vet ./internal/algo/...
go test ./internal/algo/... -count=1
go test ./internal/algo/... -count=1 -race    # 需 gcc
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchmem
```

### 7.2 本次未覆盖（下一阶段）

- 500 车基线、调度指令 ≤200ms、接口 P99 ≤300ms 的端到端压测（需调度器 + 模拟器）。
- Redis 不可用、PostgreSQL 故障降级；99.9% 可用性与 RTO ≤60s 演练。
- 24h 稳定性/内存增长、`-race` 并发验证（当前环境无 gcc）。
- 宿主对 `Rollback/Yield` 的批次应用顺序（本次仅验证插件输出；`internal/sched/traffic.go` 当前只应用 Grants，未处理释放/回退，建议集成阶段专项验证）。

### 7.3 用例-需求对应

| 需求 | 本次覆盖 | 结果 |
| --- | --- | --- |
| REQ-ALG-001（接口/参数） | 3.1/3.5 参数快照与接口签名 | 通过（ALG-013 参数偏差） |
| REQ-ALG-003（隔离/降级/校验） | 超时/panic/非法输出、fallback | 部分通过（ALG-003/005/006/007/010） |
| REQ-SCH-001/005（派单/可解释） | 10 场景夹具、无候选、排序 | 通过 |
| REQ-SCH-002/006、FLR-003（路径/跨层） | 21 个路径用例、电梯边界 | 部分通过（ALG-001/005） |
| REQ-SCH-003/004、FLR-005（管制/死锁） | 4 车环、对向、路口、容量、老化、回退 | 部分通过（ALG-003/004/006/009） |
| REQ-CHG-001/002（充电） | 13 个充电用例、无桩三策略、可达性 | 部分通过（ALG-002） |
| REQ-NFR-002（性能） | 4 类基准 + P99 分布 | 部分通过（ALG-009/012） |

---

## 8. 附录：探针与原始记录索引

独立探针位于仓库外 `/tmp/algo-probe`（被测仓库副本 + 临时 `_test.go`），未提交、未修改实现。探针与结论对应：

| 探针 | 场景 | 结论 |
| --- | --- | --- |
| P-B1 | 电梯 `ServedFloors` 不含目标层 | ALG-001 |
| P-B2 | 电梯估计值为 0 | 符合 G-12 |
| P-B3 | Plan 未知原因码 | ALG-010 |
| P-B4 | 起点=终点 | ALG-011 |
| P-C1 | `AllowInterrupt=false` 排队 | ALG-002 |
| P-C2 | CH-4 校验（应拒绝 keep） | 校验有效 |
| P-C3 | 强制阈值 + 无桩 + keep_working | 符合 G-23 |
| P-T1/P-T2 | Held 与锁表不一致时释放+授权 | ALG-003 防御缺口 |
| P-T3 | Denial 表外原因 | ALG-010 |
| P-T4 | TH-8 校验 | 校验有效 |
| P-T5 | 租约双来源冲突 | ALG-004 |
| P-T6 | 输入自洽共享锁释放+授权 | ALG-003 主复现 |
| P-H1/H2 | 超时/panic 隔离 | 通过 |
| P-H3 | 派单无候选 | 通过 |
| P-H4 | CH-8 校验 | ALG-010 |
| P-H5 | fallback 跨层/大厅-only | ALG-005 |
| P-H6 | fallback shared 授权 | ALG-006 |
| P-H7 | 无插件静默回退 | ALG-007 |
| P-H8 | 决策耗时 | ALG-008 |
| P-P1～P-P5 | 派单/路径/管制/充电 P99 | 第 4.2 节 |

原始日志（本次执行机临时文件，供复核）：

```text
/tmp/algo-test-v.log     go test -v 完整输出（63 PASS / 0 FAIL）
/tmp/algo-bench.log      -benchtime=50x -count=3 原始基准
/tmp/algo-bench-mem.log  -benchmem 原始分配数据
```
