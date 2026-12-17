# 算法 A：任务分配（派单）

| 项 | 内容 |
| --- | --- |
| 插件 | `dispatch-nearest@1.0.0`（默认）、`dispatch-least-tasks@1.0.0`（第二策略） |
| 代码 | `internal/algo/plugins/dispatch/nearest`、`.../dispatch/leasttasks` |
| 接口 | `algo.DispatchPlugin.Decide(ctx, *DispatchInput) (*DispatchOutput, error)` |
| 调用方 | `dispatch` 模块，每周期每任务一次；单周期 ≤200 任务 |
| 硬超时 | 20ms（阶段预算 30ms） |
| 目标耗时 | P99 ≤5ms（200 候选） |
| 对应需求 | REQ-SCH-001、REQ-SCH-005、REQ-VEH-004/009 |

## 1. 职责与边界

**做**：在宿主已过滤的候选车辆中，为一个 `wait` 任务选择最合适的车，给出候选排序、分项评分与中文理由。

**不做**（契约 3.1）：车型/令牌/指定车辆/动作能力/区域准入/队列上限/离线/安全线等硬约束过滤；不做路径规划；不修改任务状态；不假定决策已执行。

**信任宿主**：`Candidates` 已满足 3.1 的 7 条预过滤；`priority=none` 不会进入。

## 2. 接口层

输入 `DispatchInput`（契约 3.2）：`Meta`、`Task`、`Candidates`、`Map`（区域负载、站点→区域索引、静态通行时间函数）、`Load`、`History`、`Params`。

输出 `DispatchOutput`（契约 3.3）：

- `VehicleID`：空表示本周期不分配（任务保持 `wait`，`Reason` 作为 `wait_reason` 对外可见）；
- `Ranked`：按 `Score` 降序，最多 20 条（契约允许“全部候选或前 N，N≤20”）；
- `Reason`：中文 ≤200 字；
- `Meta`：`strategy`、`evaluated`、`skippedUnreachable`、`targetArea`、`areaPressure`。

接口层只做：入参空值/`ctx` 检查 → 读取参数 → 调策略层 → 组装输出。**不输出耗时字段**（避免破坏 2.2 确定性，见 G-02）。

## 3. 策略层

### 3.1 dispatch-nearest：加权评分

```
score(v) = w_eta     * (-ETA)
         + w_queue   * (-QueueLen)
         + w_battery * (Battery - SafeSOC) / 100
         + w_idle    * min(IdleSeconds, IdleCap) / IdleCap
         + w_area    * (-AreaPressure)
```

- 默认权重 `1.0 / 0.3 / 0.2 / 0.1 / 0.2`，`IdleCap=300s`，`SafeSOC=minBattery=15`。
- `ETA` 来自 `Map.TravelTimeFn`；返回 `!ok`、NaN、Inf、负数视为**不可达**，不参与排序。若全部不可达，返回空 `VehicleID` 并说明原因（契约 3.5 允许）。
- `IdleSeconds = Meta.Now - IdleSince`，负值截 0。
- `AreaPressure` 契约原式只与目标区域有关，对所有候选是常数（G-06）。实现为：

```
AreaPressure = pressure(targetArea) + (车辆不在目标区域 ? pressure(车辆当前区域) : 0)
pressure(area) = capacity > 0 ? (vehicles + 1) / capacity : 0
```

  即：目标区域越满越降权；跨区车辆额外承担其当前区域压力，鼓励“就地消化”。同区候选时退化为契约原式。

- 排序：`Score` 降序 → `ETA` 升序 → `VehicleID` 升序（稳定、可复现，不依赖 `Seed`）。
- `Ranked` 取前 `min(20, N)`；`VehicleID` 恒为 `Ranked[0]`（DH-2）。
- 理由示例：`AGV-007 到首站 18.4s、空闲 118s、电量 78%、排队 0 个，综合评分 -3.271 最优；目标区域 A1 压力 0.20`。

### 3.2 dispatch-least-tasks：任务数最少

用于产线任务密集、需要压均衡队列的场景：

```
score(v) = -taskPenalty * (ActiveTasksByVehicle[v] + QueueLen(v)) - etaWeight * ETA
```

默认 `taskPenalty=1000`、`etaWeight=0.001`，即先把“在途+排队任务数”压到最少，再用 ETA 破平。排序与输出结构与 nearest 相同。

### 3.3 明确不参与评分的量

- `History.LastAssignedAt/AssignedCount1h`：契约列为公平性/防抖输入，但默认策略用 `IdleSince` 已覆盖“长期空闲优先”；历史仅保留给后续策略（如“1 小时分配次数上限”），当前不读，避免与空闲项重复计权。
- 任务优先级：派单候选已按 `priority + created_at` 排序，插件不改优先级（DH-3）。

## 4. 数据 / 工具层

| 能力 | 实现 |
| --- | --- |
| 参数读取 | `algo.FloatParam/IntParam/BoolParam/StringParam`，支持 JSON number/字符串；非法值回退默认 |
| ETA | `TravelTimeFn`；未注入时以欧氏距离/1 m·s⁻¹ 兜底（仅测试与降级场景） |
| 区域索引 | 优先 `Task.FirstStation.AreaID`，缺失时查 `Map.StationArea` |
| 数值稳定 | 输出 `Score/ETA` 保留 1e-6；分项与总分同精度 |
| 并发安全 | 插件无状态，仅读入参；可被多任务并发调用 |

## 5. 复杂度

| 阶段 | 复杂度 | 说明 |
| --- | --- | --- |
| 评分 | O(n) | n = `min(len(Candidates), maxCandidates)` |
| 排序 | O(n log n) | 三键稳定排序 |
| 空间 | O(n) | `Ranked` ≤20 + 评分切片 n |
| 上界 | n ≤ 200（参数上限 500） | 契约 7.4 有界循环 |

200 候选实测 ≈0.10ms/次，远低于 5ms 目标。

## 6. 边界条件

| 场景 | 行为 |
| --- | --- |
| 候选为空（指定车型无车/令牌不匹配/队列满） | 空 `VehicleID`，理由“宿主预过滤后无候选车辆，任务保持等待” |
| 全部候选 ETA 不可用 | 空 `VehicleID`，理由说明 N 辆均无法估算；`Meta.skippedUnreachable=N` |
| 目标区域容量 0（不限） | 压力 0，不降权 |
| 目标区域在 `Map.Areas` 中缺失 | 压力 0 |
| `IdleSince` 为零 | 空闲项 0 |
| 同分 | ETA 升序 → VehicleID 升序，保证同输入同输出 |
| `maxCandidates` < 候选数 | 宿主应截断；插件再按该值防御性截断 |
| `ctx` 已取消 | 返回 `ctx.Err()`，宿主按超时降级 |

## 7. 参数（契约 3.6）

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| etaWeight | float | 1.0 | 0–10 | 是 | ETA 权重，越大越“就近” |
| queueWeight | float | 0.3 | 0–10 | 是 | 单车队列惩罚；现场任务密集可调大 |
| batteryWeight | float | 0.2 | 0–10 | 是 | 电量权重；换电/充电紧张时调大 |
| idleWeight | float | 0.1 | 0–10 | 是 | 空闲时长权重，防饿死 |
| areaBalanceWeight | float | 0.2 | 0–10 | 是 | 区域均衡；区域拥堵严重时调大 |
| idleCapSec | int | 300 | 30–3600 | 是 | 空闲归一化上限；大于该值视为同等空闲 |
| maxCandidates | int | 200 | 1–500 | 否 | 候选上限（宿主截断，插件防御） |
| minBattery | int | 15 | 5–40 | 是 | 安全线，仅用于电量项归一化 |
| taskPenalty | float | 1000 | 1–10000 | 是 | 仅 least-tasks：每个在途任务的扣分 |
| etaWeight（least-tasks） | float | 0.001 | 0–1 | 是 | 仅 least-tasks：ETA 破平权重 |

调参建议：`etaWeight` 与 `queueWeight` 决定“就近 vs 均衡”；区域拥堵时提高 `areaBalanceWeight`；低电量车较多时提高 `batteryWeight`，但不应替代宿主 `minBattery` 硬过滤。

## 8. 失败与降级

- 插件 panic/超时/输出非法/未注册/名称不匹配 → 宿主先记录 `plugin_degrade_event`（不静默），再降级到
  内置“最近空闲车”（契约 8）。
- 内置 fallback 评分与契约 §8 原式一致：`cost = ETA + 0.3×队列 + 0.2×(100 − 电量)`，取最小；
  `Ranked` 按契约 3.3 截断到前 20 条。评分只用 `Meta.Now` 与快照字段，不含 `time.Since` 等当前时间，
  保证回放确定性。
- fallback 结果在返回前同样执行 `ValidateDispatch`；非法则本周期不决策并记 `fallback_invalid` 降级。
- `Decide` 返回错误仅限：入参为空、`ctx` 取消。其余情况一律返回**合法输出**（含空 `VehicleID`），避免无谓降级。
- 输出保证满足 DH-1～DH-4 与数值合法性，单元测试逐例调用 `algo.ValidateDispatch`。

## 9. 测试与基准

```bash
go test ./internal/algo/plugins/dispatch/... -count=1 -v
go test ./internal/algo/plugins/dispatch/nearest -run '^$' -bench . -benchtime=20x
```

覆盖：同区最近、队列惩罚、低电量降权、长时间空闲、跨区区域压力、指定车型无车、令牌不匹配、队列满、无 ETA 函数兜底、全部不可达、三车同分确定性、参数完整性、`ValidateDispatch`。

## 10. 相关契约缺口

G-06（区域压力项与车辆无关）、G-07（SafeSOC 来源）、G-08（动作时间无输入）、G-09（示例数值不自洽）、G-02（costMs 与确定性）。详见 [README 第 5 节](README.md#5-契约缺口与冲突不擅自修改契约)。
