# 算法 B：路径规划

| 项 | 内容 |
| --- | --- |
| 插件 | `plan-hierarchical-astar@1.0.0` |
| 代码 | `internal/algo/plugins/plan/hierarchical` |
| 接口 | `algo.PathPlannerPlugin.Plan(ctx, *PlanInput) (*PlanOutput, error)` |
| 调用方 | `plan` 模块（协程池）：派单后预取、重规划、跨层组合 |
| 硬超时 | 250ms（宿主+校验 ≤50ms，端到端 P99 ≤300ms） |
| 目标 | 10k 站点单层 ≤40ms；跨 3 层 ≤150ms |
| 对应需求 | REQ-SCH-002、REQ-SCH-006、REQ-FLR-003、REQ-MAP-005/011 |

## 1. 职责与边界

**做**：给定起点、途经点、终点、车型与动态代价，输出可执行的分层路径段、电梯选择、总代价/长度/ETA 与可解释理由。

**不做**：锁的获取（只读 `LockedBy` 作为代价）、地图修改、任务状态推进、缓存（宿主负责，契约 7.4）。

## 2. 接口层

**输入** `PlanInput`：`Meta`、`RequestID`、`Reason`（dispatch/replan/lock/...）、`Vehicle`、`Waypoints`（2–8）、`Graph`（只读访问器）、`Dynamic`（封锁/拥堵/占用/区域状态/动态禁行）、`Elevators`、`Weights`、`Budget`、`Params`。

**输出** `PlanOutput`：

- `Segments[]`：同层路径段；`Edges` 长度 = `Stations` 长度 − 1；换层只发生在段边界；
- `TotalCost / LengthM / EtaSec`：等于各段之和（±1e-6，PH-9）；
- `ElevatorChoices[]`：电梯、起止层、厅位/梯内位、等待/乘梯、理由；
- `Reasons[]`：`road_class_preferred` / `detour_congestion` / `elevator_low_wait`；
- `Meta`：算法名、腿数、扩展节点数、地图版本、绕行上限。

错误：无解返回 `*algo.NoPathError{Reason, Detail}`（供宿主给用户明确原因，SCH-002 判据 3）；入参非法返回普通 error。

## 3. 策略层

### 3.1 图与状态

- 楼层内用 `GraphView.EdgesFrom` 邻接表搜索，不复制整图。
- **状态 = 站点**（`stateRec`），用整型 ID 索引，避免每个状态多次 `map[string]` 查找。
- 转弯/掉头惩罚使用“到达该站点的最优路径朝向”。这是为达到 40ms/10k 的取舍：状态空间 O(V) 而非 O(V×入度)；代价是最优性对转弯项退化为“按最优到达朝向近似”，在多前驱等高场景可能牺牲少量平滑性。契约未要求严格最优，且平滑性属软约束。
- 双向边以反向形式出现在邻接表时，交换通行终点并给朝向 +π；单向边只允许 `From == 当前站`。
- **直连跨层边一律跳过**：v1.0 跨层只能经电梯（PH-7），坡道/提升机属 v1.1。

### 3.2 A* 与启发式

- 手写二叉堆：`f` 升序；`f` 相同按 `g` 降序（沿最优走廊深入，减少平台扩展）；再按状态 ID 稳定排序。
- 启发式：`h = w_length·d + w_time·d/maxSpeed`，`d` 为到终点的欧氏距离，`maxSpeed` 取车型上限。可采纳、无需预处理（ALT 需要预处理/全局缓存，与 7.4 冲突，见 G-16）。
- 终止：弹出终点即返回；单腿扩展上界（内部常量 20 万）、`ctx` 与 `Budget` 三重上界。`Budget>0` 时插件
  自建更严格的子超时（与宿主 250ms 硬超时取小），使 4.2 的 `Budget` 字段语义落地。
- 多途经点：按顺序逐腿搜索并拼接，腿间重复站点去重。

### 3.3 代价模型

单条真实边：

```
speed  = SpeedByType[typeCode] > 0 ? 它 : MaxSpeedMPS（缺失用 1.0），且不超过车型 MaxSpeedMPS
travel = LengthM / speed
cost   = w_length · LengthM · CostWeight(0 视为 1)
       + w_time   · travel
       + w_road   · LengthM                       （RoadClass != "main" 时）
       + w_cong   · clamp(Congestion,0,1) · LengthM（拥堵）
       + w_cong   · LengthM                       （LockedBy 非空，按满拥堵）
       + turn/reverse 惩罚
```

转弯/掉头：

```
θ = |bearing(上一条边) − bearing(当前边)| 归一化到 [0, π]
θ > 120°：cost += w_reverse
否则    ：cost += w_turn · θ/π
```

电梯换层（只在 ConnectorView 的厅位/梯内位之间）：

```
cost = w_time · EstRideSec + w_elevator_wait · EstWaitSec
eta  = EstWaitSec + EstRideSec
```

- 电梯 `fault/offline/disabled` 不可选；**`Elevators` 缺失该 ID 视为不可用**（裁定 G-12，unknown ≠ available），对应连接器直接跳过；若跨层腿不存在任何“有 Option 且可用”的电梯，返回 `ErrNoPath{Reason:"无可用电梯"}`。
- 兜底常量 15s/10s 仅用于“电梯存在但 `EstWaitSec/EstRideSec` 为 0”的估计补齐，不用于缺失电梯。
- 多部电梯可达时 A* 自然比较各自 `cost`，输出 `elevator_low_wait` 理由。

### 3.4 绕行上限

仅当本腿确实经过拥堵或被占用边、或走过分支路时才复核（避免每腿双倍搜索）：

1. 以“仅长度权重”再搜一次得到 `shortest`；
2. 若 `LengthM > maxDetourRatio × shortest.LengthM`，去掉拥堵/道路权重重规划一次；
3. 若新路径更短且满足上限 → 采用并输出 `detour_congestion`；否则保留原路径并说明“仍取综合代价最优”。

### 3.5 分段与电梯边界

- 从步骤序列生成段：遇到电梯转移 → 结束当前段（`ExitVia=elevator_hall`），新段从目标层厅位开始（`EnterVia=elevator_inside`）；
- 电梯转移的代价/时间计入**乘车后新段**，保证 `TotalCost = Σ段 Cost`（G-13）；
- 段内只出现真实边，绝不出现空 `EdgeID`（G-14）；
- 路径全程要求站点/边存在、未被封锁、车型可通行、方向允许（与 PH-1～PH-8 对齐）。

### 3.6 可解释理由

| Code | 触发 |
| --- | --- |
| `road_class_preferred` | 路径含主干边：输出主干/分支里程 |
| `detour_congestion` | 避开 ≥1 条拥堵/占用边；或绕行超限被约束 |
| `elevator_low_wait` | 同起止层可用的电梯 >1 台，说明选择与等待 |

## 4. 数据 / 工具层

| 能力 | 实现 |
| --- | --- |
| 参数读取 | `FloatParam/IntParam`，权重优先级：`Weights(>0) > Params > 默认` |
| 方位角 | `Atan2(Δy,Δx)`；反向通行 +π |
| 缓存 | 腿内缓存站点启发式、站点楼层、边朝向，避免重复查图（不跨调用保留） |
| 数值 | 输出 1e-6；`Cost/EtaSec/LengthM` 非负有限 |
| 上界 | 途经点 ≤16、电梯 ≤20（`Elevators`）、扩展节点 ≤200 万 |

## 5. 复杂度

| 项 | 复杂度 | 说明 |
| --- | --- | --- |
| 单腿 A* | O(E log V) | 状态 O(V)，边按需访问 |
| 多途经点 | O(k · E log V) | k ≤ 8 |
| 绕行复核 | +O(E log V) | 仅拥堵/分支路径触发 |
| 空间 | O(V) | 状态、父指针、启发式缓存 |

基准（20 次均值）：10k 站点单层 ≈25ms（目标 40ms）；3 层×3600 站点双梯 ≈14ms（目标 150ms）；≈394 allocs/次。

## 6. 边界条件

| 场景 | 行为 |
| --- | --- |
| 起/终点不存在 | `NoPathError{起点/终点站点不存在}` |
| 起点被封锁 | `NoPathError{起点站点已封锁}` |
| 不连通/全部封锁 | `NoPathError{无可达路径（不连通或被封锁）}` |
| 途经点少于 2 / 超过 `maxWaypoints` | 入参错误（非无解） |
| 电梯全部故障/离线 | 跨层不可达 → `NoPathError` |
| 电梯未在 `Elevators` 中 | 视为不可用，跳过；跨层时若无可用的带 Option 电梯 → `NoPathError{无可用电梯}` |
| 终点在另一层但无电梯 | `NoPathError` |
| `CostWeight=0` | 视为 1，避免整条边零代价 |
| `LengthM<=0`/NaN | 该边不可用 |
| 地图 `FloorID=0` | 无法换层，只做同层搜索 |
| 单腿扩展超过内部上界 | `NoPathError{搜索规模超过上限}` |
| `ctx` 取消 | 返回 `ctx.Err()`，宿主降级 |

## 7. 参数（契约 4.6）

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| lengthWeight | float | 1.0 | 0–10 | 是 | 长度权重 |
| timeWeight | float | 1.0 | 0–10 | 是 | 时间权重（含乘梯时间） |
| roadClassWeight | float | 0.5 | 0–10 | 是 | 分支路每米附加代价，越大越偏主干 |
| congestionWeight | float | 0.8 | 0–10 | 是 | 拥堵/占用敏感度 |
| turnWeight | float | 0.3 | 0–10 | 是 | 转弯惩罚 |
| elevatorWaitWeight | float | 1.0 | 0–10 | 是 | 电梯等待权重 |
| reverseWeight | float | 5.0 | 0–20 | 是 | 掉头惩罚（>120°） |
| maxDetourRatio | float | 1.5 | 1.0–3.0 | 是 | 绕行上限（相对仅长度最短路） |
| maxWaypoints | int | 8 | 2–16 | 否 | 途经点上限 |

> 单腿扩展上界（默认 20 万）是实现内部的安全上界（契约 7.4 要求所有循环有上界），不属于契约 4.6
> 的可配置参数，因此**不在 `Params()` 中声明**。`cacheTTLSec` 按裁定 G-10 属宿主参数，也不声明。

调参建议：现场道路窄、拥堵多时提高 `congestionWeight`；车端转弯困难时提高 `turnWeight/reverseWeight`；需要严格主干时提高 `roadClassWeight`；`maxDetourRatio` 降低可抑制“为躲轻微拥堵的长绕行”。

> `cacheTTLSec` 按裁定 G-10 属**宿主参数**，不在插件 `Params()` 中声明（`Params()` 快照断言已覆盖），缓存 TTL 与失效由宿主按 `MapVersion` 管理。

### 7.1 电梯服务楼层过滤（ALG-001）

`ConnectorView.ServedFloors` 与 `ElevatorOption.ServedFloors` 都是服务楼层声明，取**交集**：
`ElevatorOption.ServedFloors` 非空时，必须同时包含当前层与目标层，否则该梯不生成换层转移；
`ElevatorOption` 缺失或状态为 `fault/offline/disabled` 一律跳过（G-12）。这样可保证电梯分层服务、
检修或两处数据不一致时不会选到“不服务目标楼层”的梯，避免输出被 PH-7 拒绝后降级。

### 7.2 同站路径与 PH-10（契约 v1.3 / ALG-011）

**判等口径**：全部途经点按 `(mapId, stationId, floorId)` 三元组判等（缺失字段回退 `Meta.MapID` 与
图快照），跨层同名站不视为同站。

全部相同时插件直接返回**单段零边**路径：`Stations=[S]`、`Edges=[]`、
`Cost/EtaSec/LengthM=0`、`ElevatorChoices=[]`，并在 `Reasons` 中给出 `same_station`
（Message 例：“起点与终点相同，无需移动”）。非全同路径**不得**返回 `same_station`。

`ValidatePlan` 的 PH-10 校验（v1.3）：

1. `Reasons ≥1` 条，`Message` 非空；
2. `Code` ∈ 白名单 `road_class_preferred/detour_congestion/detour_over_limit/elevator_low_wait/same_station`
   （v1.3 移除与 PH-8 冲突的 `no_path`，补回 `detour_over_limit`）；
3. `detour_over_limit` 的 `Detail` 必须含 `baselineLengthM/actualLengthM/maxDetourRatio` 且为数值；
4. 全部途经点相同必须含 `same_station`；非全同含 `same_station` 判非法；
5. 全同时结构须为单段零边、无 `ElevatorChoices`、代价/时间/长度均为 0。

内置 fallback 同口径（同样输出单段零边 + `same_station`），宿主对 fallback 也执行 `ValidatePlan`。

## 8. 失败与降级

契约 4.5 的降级链（缓存旧路径 → 最近安全停靠位 → 任务挂起告警）由**宿主**执行；插件只负责在预算内返回合法路径或 `NoPathError`。插件内部无兜底路径，避免与宿主 fallback 重复。

## 9. 测试与基准

夹具覆盖：同层最短路、主干优先、拥堵绕行、**绕行超限 `detour_over_limit`（Detail 三键）**、封锁改道、全封锁、单向边、动态禁行车型、静态车型限制、跨层单梯、双梯择优、电梯故障切换、全部故障、**Elevators 为空 → 无可用电梯**、**单梯缺失改用另一部**、**唯一电梯缺失无解**、多途经点顺序、途经点超限、终点不存在、起点封锁、结果确定性、取消上下文、段汇总一致性、**Params 不含 cacheTTLSec**、同站 `same_station`、全同多途经点、**同名站不同楼层不算同站**。每个成功输出均通过 `algo.ValidatePlan`（PH-1～PH-10）；PH-10 另有 5 组校验反例：空 Reasons、`no_path`/未知 code、`detour_over_limit` 缺 Detail、非全同含 `same_station`、同站多段/带边/非零代价/带电梯选择。

## 10. 相关契约缺口（v1.1 已裁定）

G-03/G-04/G-05/G-11/G-13/G-14/G-15/G-16 接受实现口径；**G-12（电梯缺失=不可用）与 G-10（移除 cacheTTLSec）已按裁定修改代码**。详见 [README 第 5 节](README.md#5-契约缺口与冲突不擅自修改契约)。
