# RCS 算法插件实现说明（RCS-ALG-CT-001 落地）

| 项目 | 内容 |
| --- | --- |
| 上游契约 | `algorithm-contracts.md`（RCS-ALG-CT-001 **v1.5**，含 2.6 输出生命周期、G-31～G-34、RG-01） |
| 上游需求 | REQ-ALG-001/003、REQ-SCH-001/002/003/004/005/006、REQ-CHG-001/002、REQ-NFR-002 |
| 代码位置 | `internal/algo`（公共契约/校验）、`internal/algo/plugins/<kind>/<name>`（四类插件） |
| 技术栈 | Golang 1.25，零第三方依赖 |
| 状态 | 四个算法已实现，`go test ./...`、`go vet ./...` 全绿；v1.1 需改两项（G-12、G-10）与可选清理（G-17）已完成；v1.2 的 G-30（ALG-011）已对齐；v1.3 已完成白名单修正（移除 `no_path`、补回 `detour_over_limit`）、`same_station` 三元组判等与 PH-10 零边校验，ALG-012 以分块扩容 + `-memprofile` 证据关闭 |

本文档索引：

- [派单 dispatch-nearest / dispatch-least-tasks](dispatch.md)
- [路径规划 plan-hierarchical-astar](path-planning.md)
- [交通管制 traffic-priority-fifo](traffic.md)
- [充电策略 charge-threshold](charging.md)

---

## 1. 交付物与代码结构

```
internal/algo/                         公共契约层（与契约 2.1～2.5 一一对应）
├── meta.go                             Meta/ParamSpec/Plugin 与四类接口
├── snapshot.go                         SnapshotMeta/StationRef/Vehicle/Task 快照
├── dispatch.go  plan.go                Dispatch/Plan 输入输出结构
├── traffic.go   charging.go            Traffic/Charging 输入输出结构
├── enums.go                            枚举常量与合法性判断
├── errors.go                           NoPathError / InvalidOutputError
├── params.go                           参数读取工具（int/float/bool/string）
├── validate_dispatch.go                宿主校验 DH-1～DH-4
├── validate_plan.go                    宿主校验 PH-1～PH-10
├── validate_traffic.go                 宿主校验 TH-1～TH-8（TH-4 不可校验，见缺口）
└── validate_charging.go                宿主校验 CH-1～CH-7（CH-7 跨车，宿主保证）
internal/algo/plugins/
├── dispatch/nearest/                   dispatch-nearest@1.0.0（加权评分）
├── dispatch/leasttasks/                dispatch-least-tasks@1.0.0（任务数最少）
├── plan/hierarchical/                  plan-hierarchical-astar@1.0.0（分层 A*）
├── traffic/defaultpolicy/              traffic-priority-fifo@1.0.0（优先级+FIFO+老化+死锁）
└── charge/threshold/                   charge-threshold@1.0.0（三段阈值+最近可用桩）
```

**分层约定**：每个插件按“接口层（Decide/Plan/Arbitrate）—策略层（评分/搜索/裁决/阈值）—数据与工具层（参数、代价、几何、堆、锁表副本）”组织；接口层只做入参校验与输出组装，不做算法细节；策略层不访问 I/O。

**纯函数约束落实**：无 DB/Redis/网络访问；不修改入参；不保留入参切片引用；不起 goroutine；无包级可变状态；随机性只来自 `Input.Seed`（当前四个默认算法均不需要随机）。

## 2. 与契约的接口对应

| 契约 | 插件实现 | 接口方法 | 硬超时 |
| --- | --- | --- | --- |
| 算法 A 派单 | `dispatch-nearest` / `dispatch-least-tasks` | `Decide(ctx, *DispatchInput) (*DispatchOutput, error)` | 20ms |
| 算法 B 路径 | `plan-hierarchical-astar` | `Plan(ctx, *PlanInput) (*PlanOutput, error)` | 250ms |
| 算法 C 管制 | `traffic-priority-fifo` | `Arbitrate(ctx, *TrafficInput) (*TrafficOutput, error)` | 10ms |
| 算法 D 充电 | `charge-threshold` | `Decide(ctx, *ChargingInput) (*ChargingOutput, error)` | 20ms |

字段、枚举、单位（秒/米/百分比）与契约一致；输出 `Reason` 均为中文且 ≤200 字。所有输出在单元测试中都会调用 `algo.Validate*` 复核硬约束，等价于宿主 7.2 的校验函数。

## 3. 运行与验证

```bash
go vet ./...
go test ./... -count=1
go test ./... -run '^$' -bench . -benchtime=20x
```

基准结果（Go 1.25.1，AMD EPYC 9Y24 单线程，2026-12-17）：

| 基准 | 实测 | 契约目标 | 结论 |
| --- | --- | --- | --- |
| `BenchmarkDecide200Candidates` | ≈0.10 ms/次 | P99 ≤5ms，硬超时 20ms | 达标 |
| `BenchmarkPlan10kSingleFloor` | ≈25 ms/次 | P99 ≤40ms（10k 站点） | 达标 |
| `BenchmarkPlanThreeFloors` | ≈15 ms/次 | P99 ≤150ms（跨 3 层） | 达标 |
| `BenchmarkArbitrate2000Contenders` | ≈2.3 ms/次（2.3–3.3 波动） | P99 ≤3ms，硬超时 10ms | 达标（余量随负载波动） |
| `BenchmarkDecide50Chargers` | ≈0.007 ms/次 | P99 ≤3ms，硬超时 20ms | 达标 |

> 说明：基准是均值，P99 需在 500 车压测环境复测；traffic 在 2000 竞争者时已贴近 3ms，属于需要重点观察的余量项。

## 4. 夹具与测试覆盖

| 算法 | 契约要求夹具 | 已覆盖 |
| --- | --- | --- |
| 派单 | 10 个典型场景（同区/跨区/低电量/指定车型无车/令牌不匹配/队列满）+ 两种策略 | 10 个场景 + 平局确定性 + 参数字段完整性 |
| 路径 | 20 条金标准（跨层、途经点、单向、禁行、无解）+ 三组基准图 | 21 个用例（含跨层双梯、电梯缺失/故障、封锁改道、动态禁行、单向、无解）+ 10k/3 层基准图 |
| 管制 | 4 车环、对向单车道、路口四向、电梯容量 1、区域满 | 全部覆盖 + 老化、超时回退、过期租约 |
| 充电 | 强制、机会、任务中断、无桩三策略、桩故障、低电量不可达 | 全部覆盖 + 继续充电/达标收尾/快充偏好 |

## 5. 契约缺口与冲突（不擅自修改契约）

以下是实现过程中发现、并已在契约 v1.1 第 10 章逐项裁定的缺口。G-12/G-10 为需算法侧修改项（已完成），G-17 为可选清理（已完成），其余接受实现口径；契约由架构师维护，实现侧未自行修改。

| 编号 | 位置 | 问题 | 实现口径 / 建议 |
| --- | --- | --- | --- |
| G-01 | 2.4 | 表要求所有输出都有 `Reason string`，但 `PlanOutput` 只有 `Reasons []DecisionReason`、`TrafficOutput` 只有 `Reasons map` | 按结构体定义输出；请契约统一“公共字段”与各算法结构 |
| G-02 | 2.2 vs 3.3 | 要求同输入同输出，但示例 `Meta.costMs` 是运行耗时会破坏确定性 | 插件不输出耗时字段，由宿主指标记录；建议示例修正 |
| G-03 | 2.1 | `GraphView` 被写成带函数字段的 struct（Go 非法） | 实现为仅含 `Station/EdgesFrom/Connectors` 的 interface；地图 ID/版本取 `Meta` |
| G-04 | 2.1 | 未定义 `EdgesFrom` 是否返回双向边的反向副本 | 实现两种都支持；宿主校验 PH-2 需接受反向双向边 |
| G-05 | 4.4 PH-4 | `EdgeView` 无宽/高/载重限制，“尺寸约束”不可校验 | 由宿主前置过滤；契约需补边通行尺寸字段 |
| G-06 | 3.4 | `AreaPressure(targetArea, v)` 与 `v` 无关，对所有候选是常数，区域均衡项无法改变排序 | 实现为“目标区域压力 + 跨区车辆当前区域压力”，同区时退化为原式；建议契约补 `v` 的依赖定义 |
| G-07 | 3.4 | `SafeSOC` 未给来源 | 取 `minBattery` 参数（默认 15） |
| G-08 | 3.4 软约束 1 | 目标含“动作时间估计”，但输入无动作耗时字段 | 仅用 ETA 到首站点；动作时间由宿主另行折算或扩字段 |
| G-09 | 3.3 | 示例 breakdown `idle=21.0`、`score=0.91` 与归一化公式和权重不自洽 | 以实现公式为准；建议修正示例 |
| G-10 | 4.5/4.6 | `cacheTTLSec` 声明为插件参数，但 7.4 禁止插件自建缓存 | **v1.1 裁定：改（P3）**。已从 `Params()` 移除，缓存 TTL 归宿主参数表；`Params()` 快照断言不含该键 |
| G-11 | 4.3/4.5 | `PlanOutput` 无 `ValidUntil`，无法表达决策有效期 | 由宿主按缓存 TTL 管理 |
| G-12 | 4.2/4.4 PH-7(c) | `Elevators` 缺少某 `ConnectorView.ID` 时语义未定 | **v1.1 裁定：改（P1）**。缺失 = 不可用：跳过缺失连接器；全部不可用/缺失返回 `ErrNoPath("无可用电梯")`；15s/10s 仅用于估计值为 0 的补齐 |
| G-13 | 4.3/4.4 PH-9 | 未定义电梯等待/乘梯代价计入哪一段 | 计入乘车后新段的 `Cost/EtaSec`，保证 `TotalCost=Σ段 Cost` |
| G-14 | 4.3/PH-2 | `Edges` 长度=站点数-1，无法表达厅位↔梯内位这类连接器移动 | 换层只出现在段边界：段内全是真实边，`ElevatorChoice` 记录厅/梯内位；建议契约补连接器移位的表示 |
| G-15 | 4.6 | `maxDetourRatio` 未定义“最短路”的口径（长度/代价） | 用“仅长度权重”的 A* 作基线；超限时去拥堵/道路权重重规划一次 |
| G-16 | 4.7/8 | 目标提到 ALT 预处理，但 7.4 禁止插件自建全局缓存 | 用欧氏下界启发式（可采纳、无预处理），状态仅站点 |
| G-17 | 5.2/5.4 TH-4 | `TrafficInput` 无图/边方向，`oneWayEnforced` 无法在插件内执行 | **v1.1 裁定：宿主不变量（P4 可选清理）**。插件不产出 `oneway_conflict`，常量已删除；单向由宿主在构造请求与应用授权前复核 |
| G-18 | 5.3/5.2 | `Yield.ToStation`/`Rollback.ToStation` 需要安全停靠位，但输入无候选位或拓扑 | 回退填当前位（宿主替换为最近安全位），让行留空；建议输入补 `SafeParkCandidates` |
| G-19 | 5.6/2.1 | `elevatorCapacity.<id>`、`areaCapacity.<id>` 这类按 id 展开的参数无法用 `ParamSpec` 表达 | 从 `TrafficPolicy` 读取；建议契约补 map 类型参数 |
| G-20 | 5.4 TH-8 vs 5.3 | 同批次“让行释放”与“授权”顺序未定义，TH-8 会与复用被释放锁冲突 | 本周期不把受害者释放的锁再授权；待宿主明确批次内“先释放后授权”语义 |
| G-21 | 5.2 | `ForbiddenPairs` 语义（锁组合/车辆组合）未定义 | 未实现，保留字段；建议契约给示例 |
| G-22 | 5.2 | `Queues` 与 `WaitedMs` 信息重叠，未说明优先级 | 按优先级+等待时长+截止时间排序，未使用队列到达序；`Queues` 仅作观测 |
| G-23 | 6.4 CH-4 | “电量 ≤ Force 必须 charge_now”与 CH-2（必须引用可用桩）/6.5（无桩走 NoChargerBehavior）矛盾 | 仅当存在可达可用桩时强制 `charge_now`；无桩按策略返回 |
| G-24 | 6.4 CH-2 / 6.5 | `queue` 必须给 ChargerID，但完全无桩时无法满足 | 无桩时统一返回 `wait`（队列语义由宿主队列承接），理由中说明 |
| G-25 | 6.4 CH-6 | “到桩所需电量”无消耗模型 | 新增参数 `batteryDrainPerSec`（默认 0.01 %/s）线性估算 |
| G-26 | 6.3 | `interrupt` 是否带 `ChargerID/TargetSOC` 未定义 | 带当前桩、TargetSOC=0；校验允许非充电动作携带已存在桩 |
| G-27 | 6.3 | `Priority` 仅说明“越大越优先”，无区间 | 采用 100/90/80/60/50 五档，见 charging.md |
| G-28 | 6.4 CH-3 | 已充至目标时不存在满足 `(current,100]` 的充电动作 | 返回 `wait` 等待宿主结束会话 |

> 上述 G-01～G-28 已由架构师在契约 v1.1 第 10 章逐项裁定：26 项接受实现口径，G-12/G-10 按裁定修改（已完成），G-17 常量为可选清理（已完成）。
>
> v1.2 追加：G-29（ALG-012）7.4 拆为“单对象 ≤1MiB + 单次累计预算”；G-30（ALG-011）新增
> `same_station` 原因码与 PH-10。
>
> v1.3 追加：ALG-011 白名单移除 `no_path`、补回 `detour_over_limit`（Detail 含
> baselineLengthM/actualLengthM/maxDetourRatio），`same_station` 按 `(mapId,stationId,floorId)` 判等，
> PH-10 增加零边结构校验；ALG-012 单对象改为代码审查判据，A* 状态表/路径步/队列均分块扩容
> （单次 ≤448KiB），配套 `TestSingleAllocationBound` 与 `-memprofile` 证据。

## 6. 变更记录

| 版本 | 日期 | 变更 |
| --- | --- | --- |
| v1.0 | 2026-12-17 | 首版：四类算法 Go 实现、单元测试/夹具/基准、分层说明与契约缺口清单 |
| v1.1 | 2026-12-17 | 对齐契约 v1.1 裁定：G-12 电梯缺失=不可用（跳过 + 无可用电梯无解 + 兜底仅补 0 值）、G-10 移除 `cacheTTLSec`、G-17 删除 `oneway_conflict` 常量；新增 4 个路径夹具与 1 个参数快照断言 |
| v1.2 | 2026-12-17 | 对齐契约 v1.2：新增 `same_station` 原因码与 PH-10（Reasons ≥1/白名单/同站必含、非全同不得含），同站返回单段零边；ALG-012 按“单对象 ≤1MiB + 累计预算”判定通过 |
| v1.3 | 2026-12-17 | 对齐契约 v1.3：白名单移除 `no_path`、补回 `detour_over_limit`（Detail 三键）；`same_station` 按三元组判等；PH-10 增加零边结构校验；管制改 2 槽环形工作区（稳态 7 allocs/op、1.06KB/op、p99 0.70–1.15ms）；A* 分块扩容单次 ≤448KiB 并补 `-memprofile` 证据 |
| v1.5 | 2026-12-17 | 对齐契约 v1.5：输出生命周期 OL-1～OL-6（OL-2 一次调用宽限夹具、OL-3/OL-4 同周期消费或深拷贝）；零值插件返回错误不 panic（G-34）；`docs/algorithm-contracts.md` 同步 v1.5 且 MD5 与共享一致（RG-01） |
