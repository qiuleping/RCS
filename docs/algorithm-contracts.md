# 中力 RCS 调度系统 v1.0 算法契约（四类插件）

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ALG-CT-001 |
| 版本 | v1.0（方案稿，待评审确认） |
| 日期 | 2026-12-17 |
| 读者 | 算法工程师（实现方）、调度核心开发（宿主实现方）、测试 |
| 上游依据 | REQ-ALG-001、REQ-ALG-003、REQ-SCH-002/003/005、REQ-CHG-001/002、REQ-NFR-002、RCS-SCOPE-001 |
| 配套文档 | [系统架构](architecture.md) ｜ [接口契约](api-contract.md) ｜ [数据模型](data-model.md) ｜ [需求落位](traceability.md) |
| 效力 | 本文件是四类算法的输入输出、约束、目标与边界的唯一事实源；算法实现与本文件不一致即视为缺陷 |

---

## 0. 一页速览

| 算法 | 插件接口 | 被谁调用 | 频率 | 硬超时 | 输出 | 失败降级 |
| --- | --- | --- | --- | --- | --- | --- |
| A 任务分配（派单） | `DispatchPlugin.Decide` | 调度核心 `dispatch` 模块 | 每周期 × 每个待派任务 | 20ms | 选中车辆 + 候选排序 + 理由 | 默认最近可用车策略 |
| B 路径规划 | `PathPlannerPlugin.Plan` | 调度核心 `plan` 模块（协程池） | 派单成功/重规划/预取 | 250ms | 分层路径段 + 电梯选择 + 代价 | 缓存路径 → 走廊段 → 挂起告警 |
| C 交通管制 | `TrafficPlugin.Arbitrate` | 调度核心 `traffic` 模块 | 每周期 1 次（批量） | 10ms | 授权/拒绝/让行/回退/解锁 | 默认优先级+FIFO+超时回退 |
| D 充电策略 | `ChargingPolicyPlugin.Decide` | 调度核心 `charge` 模块 | 电量变化/空闲/周期扫描 | 20ms | 充电/排队/待命/继续/中断 | 默认三段阈值策略 |

**四条不可协商的边界**：

1. 插件是**纯函数**：只读入参，不访问数据库/Redis/网络，不修改入参，不在返回后保留引用或起 goroutine。
2. 插件**不实现硬约束过滤**：车型、令牌、区域准入、可通行性、占用互斥、容量上限由宿主保证；插件在这些约束**之内**做优化。
3. 插件**输出必须可校验**：宿主逐字段校验，非法输出等同失败并降级（REQ-ALG-003 判据 3）。
4. 插件**不直接生效**：决策由宿主写入世界态/任务状态/资源占用；插件不得假定自己的输出已被执行。

---

## 1. 算法在调度周期中的位置

```mermaid
sequenceDiagram
  participant C as CycleLoop
  participant D as DispatchPlugin
  participant P as PathPlannerPlugin
  participant T as TrafficPlugin
  participant H as ChargingPolicyPlugin
  participant W as WorldState/Egress
  C->>C: ①摄入遥测 ②更新世界态
  C->>D: ③逐任务 Decide（≤20ms/次）
  D-->>C: 车辆/排序/理由
  C->>P: ④取路径（缓存命中即返回；未命中投递协程池）
  P-->>C: 路径段/代价/电梯选择（≤250ms）
  C->>T: ⑤Arbitrate（全量竞争者，≤10ms）
  T-->>C: Grants/Denials/Yields/Rollbacks
  C->>H: ⑥充电决策（电量事件触发）
  H-->>C: charge_now/queue/wait/keep_working
  C->>W: ⑦应用决策：状态机/占用/指令/事件
```

**调用次数**：派单每周期对每个 `wait` 任务调用一次（同周期任务按 `priority + created_at` 排序，单周期上限 200 个任务）；交通管制每周期调用一次（批量传入所有竞争者）；路径规划按需（不保证每周期）；充电按事件（电量更新、任务完成、周期扫描每 5s）。

---

## 2. 共同契约

### 2.1 Go 接口与公共类型

```go
package algo

import (
    "context"
    "time"
)

// 插件元信息：注册与降级告警都依赖它
type Meta struct {
    Name    string // 全局唯一，如 "dispatch-nearest"
    Version string // 语义化版本，如 "1.0.0"
    Kind    Kind   // dispatch | path_planner | traffic | charging
}

type Kind string

const (
    KindDispatch    Kind = "dispatch"
    KindPathPlanner Kind = "path_planner"
    KindTraffic     Kind = "traffic"
    KindCharging    Kind = "charging"
)

// 参数描述：宿主据此生成界面表单并校验（REQ-ALG-001 判据 3、REQ-SYS-006）
type ParamSpec struct {
    Key      string      // "etaWeight"
    Type     string      // int | float | bool | string | enum
    Default  any
    Min      *float64
    Max      *float64
    Enum     []string
    Title    string
    Unit     string
    HotReload bool       // true = 参数变更 ≤30s 生效
}

type Plugin interface {
    Meta() Meta
    Params() []ParamSpec
}
```

**参数生效**：`HotReload=true` 的参数由宿主在每次调用前从配置快照注入（`Input.Params`），插件不得自行读配置；`HotReload=false` 的参数需重启（如改变算法族）。插件选择变更在 v1.0 需重启（ALG-002 灰度在 v1.1）。

### 2.2 宿主调用约定

| 约定 | 内容 | 违反后果 |
| --- | --- | --- |
| 超时 | 宿主以 `context.WithTimeout` 包裹；超时即取消并降级 | 该次决策失败，任务/车辆保持原状态 |
| panic | 宿主 `defer recover()`；记录 `plugin_degrade_event` | 调度不中断（REQ-ALG-003 判据 1） |
| 并发 | 同一插件实例可能被多个任务并发调用，必须线程安全 | 数据竞争视为缺陷 |
| 确定性 | 相同输入 + 相同 `Input.Seed` → 相同输出（可复现回放） | 影响验收复算与问题定位 |
| 副作用 | 无 I/O、无全局可变状态、无日志副作用（只填 `Output.Meta`） | 评审不通过 |
| 内存 | 不得无界分配；不得持有 `Input` 内切片引用 | 长跑内存增长视为缺陷 |
| 精度 | 代价/时间使用 `float64`，输出稳定到 1e-6；时间单位秒 | — |

### 2.3 公共输入结构（只读视图）

> 宿主传入的是**快照**（不可变）。算法可以读任意字段，但不得写。

```go
type SnapshotMeta struct {
    MapID       string
    MapVersion  int
    CycleID     string
    Now         time.Time
    Seed        int64
}

type StationRef struct {
    MapID     string
    StationID string
    FloorID   int
    AreaID    string
    Type      string // normal/location/charger/standby/handover/elevator_hall/elevator_inside/buffer/safe_park
    X, Y      float64
    Yaw       float64
}

type VehicleProfile struct {
    VehicleID      string
    TypeCode       string // MachineType
    LengthMM       int
    WidthMM        int
    HeightMM       int
    PayloadKG      int
    MaxSpeedMPS    float64
    AccelMPS2      float64
    MinTurnRadiusMM int
    LiftCapable    bool
    Actions        []string
}

type VehicleSnapshot struct {
    VehicleID     string
    Code          string
    TypeCode      string
    Status        string   // 7 种对外状态
    Battery       int      // 0..100
    Position      StationRef
    Pose          [3]float64 // x,y,yaw
    CurrentTaskID string
    QueueLen      int
    IdleSince     time.Time
    Token         string
    Online        bool
    AreaID        string
    FloorID       int
}

type TaskSnapshot struct {
    TaskID       string
    ExtTaskID    string
    ClientID     string
    Priority     string // high/normal/low/none
    Status       string
    MapID        string
    FirstStation StationRef
    LastStation  StationRef
    Waypoints    []StationRef // 动作顺序（load/unload...）
    Actions      []ActionSnapshot
    MachineType  string
    VehicleCode  string // 指定车辆（硬约束已过滤）
    Token        string
    CarrierNos   []string
    CreatedAt    time.Time
    WaitedMs     int64
    SceneID      string
}

type ActionSnapshot struct {
    Seq       int
    Type      string
    Station   StationRef
    Layer     int
    Status    string
}
```

**注意**：`TaskSnapshot.FirstStation` 对首个动作为 `unload` 的任务即放货位；算法不需要理解动作语义，只用 `Waypoints` 顺序。

### 2.4 输出公共字段

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `Reason` | string | 是 | 人类可读的中文原因，≤200 字，进决策日志与界面（SCH-005 判据 1/2） |
| `Meta` | map[string]any | 否 | 结构化细节（评分、耗时、候选数），不得含敏感信息 |
| `ValidUntil` | time.Time | 否 | 决策有效期；过期宿主重新调用（防陈旧决策） |

### 2.5 非法输出判定（宿主统一执行）

| 判定 | 示例 | 处理 |
| --- | --- | --- |
| 枚举越界 | `Action="go_charge"`；`Priority="urgent"` | 拒绝 + 降级 + 告警 |
| 引用不存在对象 | 车辆 ID/站点 ID/边 ID 不在快照中 | 拒绝 + 降级（REQ-ALG-003 判据 3） |
| 违反硬约束 | 授权同一互斥锁给两车；把大车规划进禁行边 | 拒绝 + 降级 + 告警 |
| 数值非法 | NaN/Inf、负代价、超时长为 0、SOC 越界 | 拒绝 |
| 不完整 | 路径段不连通、缺起终点 | 拒绝 |
| 超时 | 超过 `Budget` | 取消 + 降级 |

降级统一行为：使用内置默认算法重算一次；仍失败则该任务本周期不决策（保持 `wait`/原状态），记 `plugin_degrade_event(kind, plugin, scene, reason, at)` 并产生告警（含插件名、场景、时间、原因）。

---

## 3. 算法 A：任务分配（派单）

### 3.1 职责与边界

| 项 | 内容 |
| --- | --- |
| 职责 | 在宿主给定的候选车辆中，为一个 `wait` 任务选择最合适的车辆，并给出候选排序与理由 |
| 不做 | 不做硬约束过滤（车型/令牌/指定车辆/动作能力/区域准入/队列上限/离线/电量安全线）；不做路径规划；不改任务状态 |
| 调用方 | `dispatch` 模块，每周期每任务一次 |
| 对应需求 | REQ-SCH-001、REQ-SCH-005、REQ-VEH-004、REQ-VEH-009、REQ-SCN-006(v1.1 场景覆盖由参数承载) |

**宿主预过滤（插件可信任）**：

1. 车辆在线、非 `offline`/`error`/`manual`、未处于不可中断充电（强制充电中）。
2. 车辆 `actions` 覆盖任务所需动作；`lift_capable` 满足 `load`。
3. 指定 `VehicleId` → 候选仅该车；指定 `MachineType` → 仅该车型；指定 `Token` → 仅同令牌。
4. 区域准入：目标区域未封锁、容量未满或允许排队；车辆可通行至首站点（静态能力）。
5. 单车队列未达上限（默认 3，可配）。
6. 电量高于安全线（默认 15，可配）；低于强制充电阈值不参与派单。
7. `priority=none` 的任务不进入派单（SCH-001 判据 2）。

### 3.2 输入

```go
type DispatchInput struct {
    Meta       SnapshotMeta
    Task       TaskSnapshot
    Candidates []VehicleSnapshot // 已过滤，≤200，按 VehicleID 稳定排序
    Map        DispatchMapView
    Load       LoadView
    History    DispatchHistory
    Params     map[string]any // 来自配置，见 3.6
}

type DispatchMapView struct {
    Areas        []AreaLoadView // 区域在车数/容量/状态
    StationArea  map[string]string // stationID -> areaID（预计算索引）
    TravelTimeFn func(from, to StationRef) (seconds float64, ok bool) // 仅静态距离/限速估算
}

type AreaLoadView struct {
    AreaID    string
    Vehicles  int
    Capacity  int // 0=不限
    State     string
}

type LoadView struct {
    ActiveTasksByVehicle map[string]int
    PendingTasksByArea   map[string]int
    PendingByType        map[string]int
}

type DispatchHistory struct {
    LastAssignedAt map[string]time.Time // 车辆最近被分配时间（公平性/防抖）
    AssignedCount1h map[string]int
}
```

JSON 示例（截断）：

```json
{
  "meta": {"mapId":"m1","mapVersion":7,"cycleId":"c-20261217-103158-001","now":"2026-12-17T10:31:58.120+08:00","seed":42},
  "task": {
    "taskId":"018f...","extTaskId":"WMS-T-0001","clientId":"WMS-SH-01",
    "priority":"high","status":"wait","mapId":"m1",
    "firstStation":{"stationId":"WH2F-001-01","floorId":2,"areaId":"A1","type":"location","x":12.34,"y":5.67},
    "waypoints":[{"stationId":"WH2F-001-01","floorId":2,"areaId":"A1"},{"stationId":"WH2F-012-03","floorId":2,"areaId":"A2"}],
    "actions":[{"seq":1,"type":"load","stationId":"WH2F-001-01","layer":2,"status":"pending"},
               {"seq":2,"type":"unload","stationId":"WH2F-012-03","layer":2,"status":"pending"}],
    "waitedMs": 1200
  },
  "candidates": [
    {"vehicleId":"v-07","code":"AGV-007","typeCode":"LIFT-1500","status":"idle","battery":78,
     "position":{"stationId":"WH2F-000-00","floorId":2,"areaId":"A1"},"queueLen":0,"idleSince":"2026-12-17T10:30:00+08:00"}
  ],
  "params": {"etaWeight":1.0,"queueWeight":0.3,"batteryWeight":0.2,"idleWeight":0.1,"areaBalanceWeight":0.2,"maxCandidates":200}
}
```

### 3.3 输出

```go
type DispatchOutput struct {
    VehicleID string           // 空 = 本周期不分配（任务保持 wait）
    Ranked    []CandidateScore // 必须覆盖全部候选或提供前 N（N≤20），降序
    Reason    string
    Meta      map[string]any
    ValidUntil time.Time
}

type CandidateScore struct {
    VehicleID string
    Score     float64 // 越大越优；宿主按此排序复核
    ETA       float64 // 秒，到首站点
    Breakdown map[string]float64 // 各分项，供解释与调参
}
```

```json
{
  "vehicleId": "v-07",
  "ranked": [
    {"vehicleId":"v-07","score":0.91,"eta":18.4,"breakdown":{"eta":-18.4,"queue":0,"batteryMiss":0,"idle":21.0,"areaBalance":0}},
    {"vehicleId":"v-12","score":0.77,"eta":24.0,"breakdown":{"eta":-24.0,"queue":0,"batteryMiss":0,"idle":9.0,"areaBalance":0}}
  ],
  "reason": "AGV-007 距取货位 18.4s、空闲 118s、电量 78%，综合最优",
  "meta": {"evaluated": 6, "costMs": 1.8}
}
```

### 3.4 约束

**硬约束（宿主已保证，插件必须不违反）**

| 编号 | 约束 |
| --- | --- |
| DH-1 | 输出 `VehicleID` 必须 ∈ `Candidates` |
| DH-2 | `Ranked` 内车辆必须 ∈ `Candidates`，且 `VehicleID` 若非空必须是 `Ranked[0]` |
| DH-3 | 不得改变任务优先级、不得指定未在候选中的车辆、不得返回多个车辆 |
| DH-4 | 不得因"更优但被过滤"的车辆而返回空（过滤已生效） |

**软约束（目标）**

1. 最小化任务预计完成时间（ETA 到首站点 + 动作时间估计）。
2. 避免把连续任务压给同一车：单车队列长度惩罚。
3. 电量安全：低电量车辆降权（但不得低于安全线的车已在候选外）。
4. 区域均衡：目标区域在车数接近容量时降权，避免局部拥堵（配合 ARE-002）。
5. 公平性：长时间空闲车优先（防饿死）。
6. 稳定性：避免同一任务在相邻周期反复换车（宿主只执行一次分配，但排序抖动会影响多任务竞争）。

**默认目标函数（可替换，但需在文档中写清）**

```
score(v) = w_eta      * (-ETA(v, task))
         + w_queue    * (-QueueLen(v))
         + w_battery  * (Battery(v) - SafeSOC) / 100
         + w_idle     * min(IdleSeconds(v), IdleCap) / IdleCap
         + w_area     * (-AreaPressure(targetArea, v))
```

默认权重：`w_eta=1.0, w_queue=0.3, w_battery=0.2, w_idle=0.1, w_area=0.2`；`IdleCap=300s`。权重全部可通过界面配置并热生效（REQ-ALG-001 判据 3）。

### 3.5 时间预算与失败语义

| 项 | 值 |
| --- | --- |
| 硬超时 | 20ms（宿主阶段预算 30ms，含过滤） |
| 目标耗时 | P99 ≤5ms（200 候选） |
| 超时/panic/非法 | 降级到默认"最近空闲车"（按 `TravelTimeFn` + 队列 + 电量） |
| 返回空 `VehicleID` | 合法：宿主保持 `wait`，`wait_reason` 取 `Reason`（如"无满足条件的车辆"），外部可查（SCH-005 判据 2） |
| 幂等 | 同一 `CycleID + TaskID` 重复调用结果一致（除 `Now` 变化） |

### 3.6 可配置参数

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| etaWeight | float | 1.0 | 0–10 | 是 | ETA 权重 |
| queueWeight | float | 0.3 | 0–10 | 是 | 单车队列惩罚 |
| batteryWeight | float | 0.2 | 0–10 | 是 | 电量权重 |
| idleWeight | float | 0.1 | 0–10 | 是 | 空闲时长权重 |
| areaBalanceWeight | float | 0.2 | 0–10 | 是 | 区域均衡权重 |
| idleCapSec | int | 300 | 30–3600 | 是 | 空闲时长归一化上限 |
| maxCandidates | int | 200 | 1–500 | 否 | 候选上限（宿主截断） |
| minBattery | int | 15 | 5–40 | 是 | 安全线（宿主过滤用，插件只读） |

### 3.7 观测与验收

| 指标 | 定义 | 目标 |
| --- | --- | --- |
| `algo_dispatch_cost_ms` | 单次决策耗时 | P99 ≤5ms，硬超时 20ms |
| `algo_dispatch_degraded_total` | 降级次数 | 0（稳定性验收） |
| 分派可复核 | `dispatch_log.score` 覆盖所有候选分项 | SCH-005 判据 1 |
| 无候选可解释 | `wait_reason` 非空且对外可见 | SCH-005 判据 2 |

**算法工程师交付物**：至少两种策略实现（最近空闲车、任务数最少）+ 一组夹具（10 个典型场景：同区/跨区/低电量/指定车型无车/令牌不匹配/队列满），断言选中车辆与理由。

---

## 4. 算法 B：路径规划

### 4.1 职责与边界

| 项 | 内容 |
| --- | --- |
| 职责 | 给定起终点（可含途经点）、车型、动态代价，输出可执行的分层路径（含跨层电梯选择）与代价 |
| 不做 | 不做锁的获取（只读锁状态作为代价/禁行输入）；不改地图；不做任务状态推进 |
| 调用方 | `plan` 模块：派单成功后预取、重规划触发（封锁/故障/优先级/地图发布）、跨层任务组合 |
| 对应需求 | REQ-SCH-002、REQ-FLR-003、REQ-MAP-005/011、REQ-SCH-006 |

### 4.2 输入

```go
type PlanInput struct {
    Meta       SnapshotMeta
    RequestID  string
    Reason     string // dispatch/replan/lock/vehicle_fault/priority/map_publish/prefetch
    Vehicle    VehicleProfile
    Waypoints  []Waypoint   // 至少 2 个（起点 + 终点），最多 8 个
    Graph      GraphView    // 只读地图快照
    Dynamic    DynamicView
    Elevators  []ElevatorOption
    Weights    PlanWeights
    Budget     time.Duration // 默认 250ms
    Params     map[string]any
}

type Waypoint struct {
    Station StationRef
    Kind    string // start/pick/drop/via/goal
}

type GraphView struct {
    MapID   string
    Version int
    // 只读访问器：避免把整图复制给插件
    Station(id string) (StationRef, bool)
    EdgesFrom(stationID string) []EdgeView
    Connectors() []ConnectorView // 电梯厅/梯内位连接关系
}

type EdgeView struct {
    EdgeID      string
    From, To    string
    Direction   string  // oneway/bidirectional
    LengthM     float64
    MaxSpeedMPS float64
    RoadClass   string  // main/branch
    CostWeight  float64
    AllowedTypes []string // 空=全部
    SpeedByType map[string]float64
}

type ConnectorView struct {
    Type        string // elevator（v1.1: ramp/lifter）
    ID          string // elevator id
    Halls       map[int]string // floor -> hall stationID
    Inside      map[int]string // floor -> inside stationID
    ServedFloors []int
}

type DynamicView struct {
    ClosedEdges   map[string]string // edgeID -> reason（临时封锁/区域封锁）
    ClosedStations map[string]string
    Congestion    map[string]float64 // edgeID -> 0..1 拥堵因子（1s 刷新）
    LockedBy      map[string]string  // stationID/edgeID -> vehicleID（只读）
    AreaState     map[string]string  // areaID -> normal/locking/locked/clearing/disabled
    ForbiddenTypes map[string][]string // edgeID -> 禁行车型（动态）
}

type ElevatorOption struct {
    ElevatorID   string
    ServedFloors []int
    State        string // idle/running/door_open/fault/offline/disabled
    CurrentFloor int
    Direction    string
    Capacity     int
    QueueLen     int
    EstWaitSec   float64 // 宿主估计等待（含排队）
    EstRideSec   float64 // 宿主估计乘梯时间
}

type PlanWeights struct {
    Length      float64 // 默认 1.0
    Time        float64 // 默认 1.0
    RoadClass   float64 // 默认 0.5（主干优先）
    Congestion  float64 // 默认 0.8
    Turn        float64 // 默认 0.3
    ElevatorWait float64 // 默认 1.0
    Reverse     float64 // 默认 5.0（掉头惩罚）
}
```

JSON 示例（截断）：

```json
{
  "meta": {"mapId":"m1","mapVersion":7,"cycleId":"c-001","now":"2026-12-17T10:31:59+08:00","seed":42},
  "requestId": "plan-018f-1",
  "reason": "dispatch",
  "vehicle": {"vehicleId":"v-07","typeCode":"LIFT-1500","lengthMm":1200,"widthMm":800,"maxSpeedMps":1.5,"liftCapable":true},
  "waypoints": [
    {"station":{"stationId":"WH1F-000-01","floorId":1,"areaId":"A0"},"kind":"start"},
    {"station":{"stationId":"WH2F-001-01","floorId":2,"areaId":"A1"},"kind":"pick"},
    {"station":{"stationId":"WH2F-012-03","floorId":2,"areaId":"A2"},"kind":"drop"}
  ],
  "dynamic": {"closedEdges":{"E-102":"maintenance"},"congestion":{"E-201":0.6},"areaState":{"A2":"normal"}},
  "elevators": [
    {"elevatorId":"EL-1","servedFloors":[1,2,3],"state":"idle","currentFloor":1,"capacity":1,"queueLen":2,"estWaitSec":35,"estRideSec":18},
    {"elevatorId":"EL-2","servedFloors":[1,3],"state":"running","currentFloor":3,"capacity":2,"queueLen":0,"estWaitSec":12,"estRideSec":20}
  ],
  "weights": {"length":1.0,"time":1.0,"roadClass":0.5,"congestion":0.8,"turn":0.3,"elevatorWait":1.0,"reverse":5.0},
  "budgetMs": 250
}
```

### 4.3 输出

```go
type PlanOutput struct {
    Segments    []PlanSegment
    TotalCost   float64
    LengthM     float64
    EtaSec      float64
    ElevatorChoices []ElevatorChoice
    Reasons     []DecisionReason
    Meta        map[string]any
}

type PlanSegment struct {
    FloorID    int
    Stations   []string // 有序，含首尾
    Edges      []string // len = len(Stations)-1
    EnterVia   string   // elevator_hall / elevator_inside / ""（同层）
    ExitVia    string
    Cost       float64
    EtaSec     float64
    LengthM    float64
}

type ElevatorChoice struct {
    ElevatorID   string
    FromFloor    int
    ToFloor      int
    HallStation  string
    InsideStation string
    EstWaitSec   float64
    EstRideSec   float64
    Reason       string // 为何选它（等待/距离/容量）
}

type DecisionReason struct {
    Code    string  // road_class_preferred/detour_congestion/elevator_low_wait/no_path
    Message string
    Detail  map[string]any
}
```

```json
{
  "segments": [
    {"floorId":1,"stations":["WH1F-000-01","WH1F-000-05","EL-1-HALL-1"],"edges":["E-1","E-2"],"enterVia":"","exitVia":"elevator_hall","cost":14.2,"etaSec":18.0,"lengthM":22.5},
    {"floorId":2,"stations":["EL-1-IN-2","WH2F-001-01","WH2F-012-03"],"edges":["E-11","E-12"],"enterVia":"elevator_inside","exitVia":"","cost":9.8,"etaSec":12.0,"lengthM":15.0}
  ],
  "totalCost": 24.0,
  "lengthM": 37.5,
  "etaSec": 30.0,
  "elevatorChoices": [
    {"elevatorId":"EL-2","fromFloor":1,"toFloor":2,"hallStation":"EL-2-HALL-1","insideStation":"EL-2-IN-2","estWaitSec":12,"estRideSec":20,"reason":"等待 12s、绕行 -3.5m，综合代价最低"}
  ],
  "reasons": [
    {"code":"road_class_preferred","message":"主干道代价权重 0.5，优先走 E-1/E-2"},
    {"code":"elevator_low_wait","message":"两部电梯可达 2F，EL-2 综合代价低 0.8"}
  ]
}
```

### 4.4 约束

**硬约束（宿主校验，违反即非法输出）**

| 编号 | 约束 | 校验点 |
| --- | --- | --- |
| PH-1 | 所有 `Stations` 必须存在于 `MapVersion` | 逐 ID 查图 |
| PH-2 | `Edges[i]` 必须连接 `Stations[i]`→`Stations[i+1]`，方向允许 | 邻接校验 |
| PH-3 | 边/站点不得在 `Dynamic.Closed*` 中 | 黑名单校验 |
| PH-4 | 车型必须可通行（`AllowedTypes`/`SpeedByType`/尺寸约束） | 能力校验 |
| PH-5 | 首段首站 = `Waypoints[0].Station`，末段末站 = 最后 `Waypoint` | 端点校验 |
| PH-6 | 途经点必须按顺序出现在路径中 | 序列校验 |
| PH-7 | 跨层段必须经 `ConnectorView` 且电梯服务该楼层；电梯不可用（fault/offline/disabled）不得选 | 连接器校验 |
| PH-8 | 不连通/无解必须返回 `ErrNoPath`，不得返回局部路径 | — |
| PH-9 | `TotalCost` = 各段 `Cost` 之和（±1e-6）；`LengthM`/`EtaSec` 同 | 数值校验 |

**软约束（目标）**

1. 主干优先：同等条件下 `roadClass=main` 更优（MAP-005 判据 1）。
2. 拥堵绕行：主干拥堵时绕分支，绕行代价在配置倍数内（判据 2），不允许为躲避轻微拥堵产生超长绕行。
3. 跨层择优：多梯可达时选综合代价最低（等待 + 行驶 + 乘梯），并在 `Reasons` 说明（FLR-003 判据 1）。
4. 平滑性：减少掉头/急转（`reverse`/`turn` 惩罚），便于车端执行。
5. 稳定性：同一任务在无外部变化时重复规划结果一致（便于复现与缓存）。
6. 预取友好：优先复用缓存路径的走廊段。

### 4.5 时间预算与失败语义

| 项 | 值 |
| --- | --- |
| 硬超时 | 250ms（宿主 + 校验 ≤50ms，端到端 P99 ≤300ms） |
| 目标 | 10000 站点单层 P99 ≤40ms；跨 3 层 P99 ≤150ms |
| 缓存命中 | 宿主直接返回，不调用插件（<5ms） |
| 超时/非法 | 降级：① 查缓存旧路径（若起终点一致且边未封锁）② 退化为"到最近安全停靠位"的短路径 ③ 仍失败 → 任务挂起 + 告警（SCH-006 判据 3） |
| 无解 | 返回 `ErrNoPath{Reason: 无连通路径/被封锁/车型不可通行}`，宿主据此给用户明确原因（SCH-002 判据 3） |
| 幂等 | 相同 `MapVersion + 起终点 + 权重 + Dynamic` 结果一致；`Seed` 仅用于平局打破 |

### 4.6 可配置参数

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| lengthWeight | float | 1.0 | 0–10 | 是 | 长度 |
| timeWeight | float | 1.0 | 0–10 | 是 | 时间 |
| roadClassWeight | float | 0.5 | 0–10 | 是 | 主干优先强度 |
| congestionWeight | float | 0.8 | 0–10 | 是 | 拥堵敏感度 |
| turnWeight | float | 0.3 | 0–10 | 是 | 转弯惩罚 |
| elevatorWaitWeight | float | 1.0 | 0–10 | 是 | 电梯等待权重 |
| reverseWeight | float | 5.0 | 0–20 | 是 | 掉头惩罚 |
| maxDetourRatio | float | 1.5 | 1.0–3.0 | 是 | 绕行上限（相对最短路） |
| cacheTTLSec | int | 5 | 1–60 | 是 | 路径缓存 TTL |
| maxWaypoints | int | 8 | 2–16 | 否 | 途经点上限 |

### 4.7 观测与验收

| 指标 | 目标 | 对应 |
| --- | --- | --- |
| `algo_plan_cost_ms` | P99 ≤250ms（10000 站点/3 层） | SCH-002 判据 2、NFR-002 |
| `algo_plan_cache_hit_ratio` | ≥70%（稳态） | 支撑 200ms 周期 |
| `algo_plan_no_path_total` | 可解释率 100% | SCH-002 判据 3 |
| 路线可解释 | `Reasons` 覆盖主干/绕行/电梯选择 | MAP-005、FLR-003 |

**算法工程师交付物**：实现 + 三组基准图（1k/10k/20k 站点，含 3 层与 2 部电梯）+ 基准测试报告 + 20 条金标准路径用例（含跨层、途经点、单向边、禁行边、无解）。

---

## 5. 算法 C：交通管制

### 5.1 职责与边界

| 项 | 内容 |
| --- | --- |
| 职责 | 在每周期对所有竞争"站点/路段/路口/区域/电梯轿厢"的车辆，裁决谁获得锁、谁等待、谁让行、谁回退，并给出死锁解除建议 |
| 不做 | 不修改锁表（由宿主执行 Grants/Releases）；不规划路径；不改变任务优先级 |
| 调用方 | `traffic` 模块，每周期一次批量调用 |
| 对应需求 | REQ-SCH-003、REQ-SCH-004、REQ-RES-006、REQ-FLR-005、REQ-NFR-002 |

**宿主保证**：竞争者集合是该周期所有"需要推进到下一段"的车辆；当前锁表、租约、等待时长由宿主提供；授权由宿主原子应用（单写者）。

### 5.2 输入

```go
type TrafficInput struct {
    Meta       SnapshotMeta
    Contenders []AccessRequest
    Locks      LockTableView
    Queues     []QueueView
    WaitGraph  []WaitForEdge // 宿主预检测的等待图（可为空）
    Policy     TrafficPolicy
    Params     map[string]any
}

type AccessRequest struct {
    VehicleID  string
    TaskID     string
    Priority   string  // high/normal/low
    Position   StationRef
    Heading    string  // 进入下一段的朝向（用于对向判定）
    Requested  []LockRef // 有序：站点 → 边 → 路口 → 区域 → 电梯
    Held       []LockRef
    WaitedMs   int64
    BlockedBy  []string // 宿主观测到的阻塞车辆（可空）
    DeadlineMs int64    // 任务级最迟推进时间（超时需升级）
}

type LockRef struct {
    Type string // station/edge/junction/area/elevator
    Key  string
    Mode string // exclusive/shared（area 可 shared 计数）
}

type LockTableView struct {
    Owners map[string][]LockHolder // key -> holders
    Leases map[string]time.Time    // key -> 租约到期
}

type LockHolder struct {
    VehicleID string
    TaskID    string
    Mode      string
    Since     time.Time
    LeaseUntil time.Time
}

type QueueView struct {
    Key       string
    Waiting   []QueueEntry // 按到达顺序
}

type QueueEntry struct {
    VehicleID string
    Priority  string
    Since     time.Time
    WaitedMs  int64
}

type WaitForEdge struct {
    From string // 等待方
    To   string // 被等待方（持有锁）
    Lock string
}

type TrafficPolicy struct {
    PriorityAgingSec   int      // 低优先级最长等待兜底（默认 60）
    MaxLeaseMs         int      // 单次授权租约上限（默认 5000）
    JunctionExclusive  bool     // 路口互斥（默认 true）
    OneWayEnforced     bool     // 单向边强制（默认 true）
    MaxWaitBeforeRollbackMs int // 超时回退（默认 60000）
    ElevatorCapacity   map[string]int // 电梯容量
    AreaCapacity       map[string]int // 区域容量（0=不限）
    ForbiddenPairs     [][2]string    // 对向互斥组合（可选）
}
```

JSON 示例（截断）：

```json
{
  "meta": {"mapId":"m1","cycleId":"c-001","now":"2026-12-17T10:32:00+08:00","seed":42},
  "contenders": [
    {"vehicleId":"v-07","taskId":"t-1","priority":"high","position":{"stationId":"S-100","floorId":2},
     "requested":[{"type":"edge","key":"E-100","mode":"exclusive"},{"type":"station","key":"S-101","mode":"exclusive"}],
     "held":[{"type":"station","key":"S-100","mode":"exclusive"}],"waitedMs":800},
    {"vehicleId":"v-12","taskId":"t-2","priority":"normal","position":{"stationId":"S-101","floorId":2},
     "requested":[{"type":"edge","key":"E-100","mode":"exclusive"}],
     "held":[{"type":"station","key":"S-101","mode":"exclusive"}],"waitedMs":2400}
  ],
  "locks": {"owners":{"E-100":[{"vehicleId":"v-12","taskId":"t-2","mode":"exclusive","leaseUntil":"2026-12-17T10:32:05+08:00"}]}},
  "policy": {"priorityAgingSec":60,"maxLeaseMs":5000,"junctionExclusive":true,"oneWayEnforced":true,
             "maxWaitBeforeRollbackMs":60000,"elevatorCapacity":{"EL-1":1},"areaCapacity":{"A1":30}}
}
```

### 5.3 输出

```go
type TrafficOutput struct {
    Grants   []Grant
    Denials  []Denial
    Yields   []Yield
    Rollbacks []Rollback
    Deadlocks []DeadlockResolution
    Reasons  map[string]string // vehicleID -> 原因（进任务时间线）
    Meta     map[string]any
}

type Grant struct {
    VehicleID string
    Locks     []LockRef
    LeaseMs   int
    Reason    string
}

type Denial struct {
    VehicleID string
    Lock      LockRef
    Reason    string // resource_busy/priority_lower/deadlock_avoid/capacity_full/oneway_conflict
    RetryAfterMs int
}

type Yield struct {
    VehicleID string
    Release   []LockRef
    ToStation string
    Reason    string
}

type Rollback struct {
    VehicleID string
    ToStation string
    Release   []LockRef
    Reason    string
}

type DeadlockResolution struct {
    Cycle     []string // 参与的 vehicleID（环）
    Strategy  string   // yield/reorder/rollback
    Victim    string   // 被要求让行/回退的车辆
    Reason    string
}
```

```json
{
  "grants": [{"vehicleId":"v-07","locks":[{"type":"edge","key":"E-100","mode":"exclusive"},{"type":"station","key":"S-101","mode":"exclusive"}],"leaseMs":5000,"reason":"高优先级且对向车辆已进入等待"}],
  "denials": [{"vehicleId":"v-12","lock":{"type":"edge","key":"E-100","mode":"exclusive"},"reason":"priority_lower","retryAfterMs":300}],
  "yields": [{"vehicleId":"v-12","release":[{"type":"station","key":"S-101","mode":"exclusive"}],"toStation":"S-099","reason":"让行高优先级对向任务"}],
  "rollbacks": [],
  "deadlocks": [],
  "reasons": {"v-07":"获得 E-100 与 S-101","v-12":"让行 high 优先级 v-07，退至 S-099"}
}
```

### 5.4 约束

**硬约束（宿主校验，违反即非法）**

| 编号 | 约束 | 说明 |
| --- | --- | --- |
| TH-1 | 同一 `exclusive` 锁不得同时授权给两车 | 互斥（SCH-003 判据 1） |
| TH-2 | `Grants` 中的锁必须 ∈ 该车 `Requested`；`Yields/Release` 中的锁必须 ∈ 该车 `Held` | 防越权释放 |
| TH-3 | 电梯授权数 ≤ `ElevatorCapacity`；区域在车数 ≤ `AreaCapacity` | FLR-005 判据 1、ARE-002 |
| TH-4 | 单向边不得逆向授权（`OneWayEnforced`） | SCH-003 |
| TH-5 | 路口互斥：同一 junction 同时仅一车（`JunctionExclusive`） | 判据 2 |
| TH-6 | `LeaseMs` ∈ (0, `MaxLeaseMs`] | 防永久占用 |
| TH-7 | 不得对同一车辆同时 `Grant` 与 `Denial` 同一锁 | 自相矛盾 |
| TH-8 | 不得授权已被他人持有且未过期的锁 | 复用 `LockTableView` |

**软约束（目标）**

1. 优先级优先：高优先级在同等条件下先获得路权（SCH-001 判据 1）。
2. 防饿死：等待超过 `PriorityAgingSec` 的低优先级请求必须被提升（FLR-005 判据 2）。
3. 吞吐：减少空等与抖动，避免授权后立刻让行。
4. 死锁可解：检测到环时选择代价最小的受害者（低优先级、等待短、可回退空间大），60s 内解开（SCH-004 判据 1、RES-006 判据 1）。
5. 公平：同一锁的等待队列按"优先级 + 等待时长"排序，不允许插队导致无限等待。
6. 局部性：优先授权"不会被自己已占锁阻塞"的请求，减少连锁等待。

### 5.5 时间预算与失败语义

| 项 | 值 |
| --- | --- |
| 硬超时 | 10ms（阶段预算 40ms，含宿主应用与事件写出） |
| 目标 | 500 车/2000 竞争者 P99 ≤3ms |
| 超时/panic/非法 | 降级默认策略：优先级 + FIFO + 60s 兜底回退；本周期不授权（保守） |
| 无授权 | 合法（全部 Denial），车辆停车等待；必须给 `RetryAfterMs` |
| 死锁 | 即使插件未输出，宿主仍执行兜底检测（每 5 周期）并强制解除，避免插件缺陷导致永久死锁 |

### 5.6 可配置参数

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| priorityAgingSec | int | 60 | 10–600 | 是 | 防饿死兜底 |
| maxLeaseMs | int | 5000 | 500–30000 | 是 | 租约上限 |
| junctionExclusive | bool | true | — | 是 | 路口互斥 |
| oneWayEnforced | bool | true | — | 是 | 单向强制 |
| maxWaitBeforeRollbackMs | int | 60000 | 10000–180000 | 是 | 超时回退 |
| deadlockCheckCycles | int | 5 | 1–20 | 是 | 宿主兜底检测频率 |
| retryBackoffMs | int | 300 | 100–5000 | 是 | 拒绝后的重试间隔基数 |
| elevatorCapacity.<id> | int | 1 | 1–10 | 是 | 单梯容量 |
| areaCapacity.<id> | int | 0 | 0–500 | 是 | 区域容量（0=不限） |

### 5.7 观测与验收

| 指标 | 目标 |
| --- | --- |
| `algo_traffic_cost_ms` | P99 ≤3ms，硬超时 10ms |
| 互斥违规 | 0（压测 + 演练） |
| 死锁自解 | 4 车环 60s 内解开（SCH-004 判据 1） |
| 饿死 | 0（最长等待 ≤ 配置兜底） |
| 可解释 | 每次 Denial/Yield 有 `Reason` 并进任务时间线（RES-006 判据 3） |

**算法工程师交付物**：默认实现 + 4 车环、对向单车道、路口四向、电梯容量 1、区域满 5 组夹具；断言无互斥违规、60s 内解开、优先级与兜底同时满足。

---

## 6. 算法 D：充电策略

### 6.1 职责与边界

| 项 | 内容 |
| --- | --- |
| 职责 | 对单车给出"现在充 / 排队 / 待命 / 继续接任务 / 中断机会充电"的决策，并选择充电桩与目标电量 |
| 不做 | 不直接占用充电桩（宿主经资源内核预约）；不做在途低电量处置（REQ-CHG-006 在 v1.1，本契约不覆盖）；不改变任务状态 |
| 调用方 | `charge` 模块：电量更新事件、任务完成事件、每 5s 扫描 |
| 对应需求 | REQ-CHG-001、REQ-CHG-002、REQ-RES-003 |

### 6.2 输入

```go
type ChargingInput struct {
    Meta       SnapshotMeta
    Vehicle    ChargingVehicle
    Thresholds ChargeThresholds
    Chargers   []ChargerView
    Policy     ChargePolicy
    Context    ChargeContext
    Params     map[string]any
}

type ChargingVehicle struct {
    VehicleID   string
    TypeCode    string
    Status      string // 7 种
    Battery     int
    CurrentTask *TaskSnapshot // 空闲为 nil
    IdleSince   time.Time
    Position    StationRef
    Charging    bool
    ChargerID   string // 正在使用的桩
    Interruptible bool // 当前机会充电是否可中断
}

type ChargeThresholds struct {
    Force       int // 强制充电阈值（默认 20）
    Opportunity int // 机会充电阈值（默认 60）
    Safe        int // 安全线（默认 15，任务中不得低于）
    Target      int // 目标电量（默认 95）
}

type ChargerView struct {
    ResourceID  string
    Code        string
    State       string // idle/occupied/charging/fault/offline/disabled
    ChargeType  string // fast/slow
    FloorID     int
    Station     StationRef
    QueueLen    int
    EtaFromVehicleSec float64 // 宿主估算到达时间
    PowerKW     float64
}

type ChargePolicy struct {
    NoChargerBehavior string // queue/standby/keep_working（REQ-CHG-002 判据 2）
    OpportunityEnabled bool
    AllowInterrupt    bool  // 机会充电可被任务打断
    MaxQueueLen       int
    PreferType        string // fast/slow/any
    ReserveBattery    int    // 到桩后至少保留电量（默认 5）
}

type ChargeContext struct {
    PendingTasksForVehicle int
    PendingTasksInArea     int
    GlobalIdleVehicles     int
    Now                    time.Time
}
```

```json
{
  "meta": {"mapId":"m1","cycleId":"c-001","now":"2026-12-17T10:32:00+08:00","seed":42},
  "vehicle": {"vehicleId":"v-07","typeCode":"LIFT-1500","status":"idle","battery":18,
              "idleSince":"2026-12-17T10:30:00+08:00","position":{"stationId":"S-100","floorId":2}},
  "thresholds": {"force":20,"opportunity":60,"safe":15,"target":95},
  "chargers": [
    {"resourceId":"r-1","code":"CH-01","state":"idle","chargeType":"fast","floorId":2,
     "station":{"stationId":"S-900","floorId":2},"queueLen":0,"etaFromVehicleSec":22,"powerKW":30},
    {"resourceId":"r-2","code":"CH-02","state":"charging","chargeType":"slow","floorId":2,"queueLen":2,"etaFromVehicleSec":35}
  ],
  "policy": {"noChargerBehavior":"queue","opportunityEnabled":true,"allowInterrupt":true,"maxQueueLen":3,"preferType":"fast","reserveBattery":5},
  "context": {"pendingTasksForVehicle":0,"pendingTasksInArea":4,"globalIdleVehicles":12}
}
```

### 6.3 输出

```go
type ChargingOutput struct {
    Action        string // charge_now/queue/wait/keep_working/interrupt
    ChargerID     string
    TargetSOC     int
    Interruptible bool
    Priority      int    // 充电任务优先级（数值越大越优先）
    Reason        string
    ValidUntil    time.Time
    Meta          map[string]any
}
```

```json
{ "action":"charge_now", "chargerId":"r-1", "targetSOC":95, "interruptible":false,
  "priority":100, "reason":"电量 18% 低于强制阈值 20%，优先充电且不接新任务",
  "validUntil":"2026-12-17T10:32:30+08:00" }
```

### 6.4 约束

**硬约束（宿主校验）**

| 编号 | 约束 |
| --- | --- |
| CH-1 | `Action` ∈ 5 种枚举 |
| CH-2 | `charge_now`/`queue` 必须给 `ChargerID` 且 ∈ `Chargers`，且 `State ∉ {fault,offline,disabled}` |
| CH-3 | `TargetSOC` ∈ (当前电量, 100]；`interruptible=false` 仅当 `Action=charge_now` |
| CH-4 | 电量 ≤ `Force` 时必须 `charge_now`（不得继续接任务） |
| CH-5 | 机会充电仅在 `CurrentTask==nil` 且电量 < `Opportunity` 时触发（CHG-001 判据 2） |
| CH-6 | 到桩所需电量不得低于 `ReserveBattery`（不可达则不得选该桩） |
| CH-7 | 同一充电桩不得同时分配给两车（宿主经 `resource_occupancy` 唯一约束保证） |

**软约束（目标）**

1. 最小化"抛锚风险"：低电量优先，且预留到桩余量。
2. 最小化等待：就近 + 队列短 + 快充优先（除非策略指定慢充/谷时）。
3. 均衡利用率：避免全部车挤向同一桩。
4. 不打断生产：机会充电可中断；有任务等待时优先派单而非充电（电量高于安全线）。
5. 减少无效移动：无桩时不反复挪车（`queue`/`standby` 明确）。

### 6.5 时间预算与失败语义

| 项 | 值 |
| --- | --- |
| 硬超时 | 20ms/车；批量扫描 50ms（≤50 车/批） |
| 目标 | P99 ≤3ms |
| 超时/非法 | 降级默认三段阈值策略：`battery ≤ force` → 最近可用桩 `charge_now`；空闲且 `< opportunity` → `queue/wait`；否则 `keep_working` |
| 无桩可用 | 按 `NoChargerBehavior`：`queue`（排队，位置保持）/`standby`（去待命位）/`keep_working`（继续接任务） |
| 桩故障 | 宿主将该桩置不可用并释放占用；插件下次调用重新选择（RES-003 判据 3） |

### 6.6 可配置参数

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| forceThreshold.<type> | int | 20 | 5–50 | 是 | 强制充电阈值（按车型，SYS-006 ≤30s 生效） |
| opportunityThreshold.<type> | int | 60 | 30–90 | 是 | 机会充电阈值 |
| safeThreshold.<type> | int | 15 | 5–40 | 是 | 安全线 |
| targetSOC.<type> | int | 95 | 50–100 | 是 | 目标电量 |
| reserveBattery | int | 5 | 0–20 | 是 | 到桩余量 |
| noChargerBehavior | enum | queue | queue/standby/keep_working | 是 | 无桩策略 |
| preferType | enum | any | fast/slow/any | 是 | 桩类型偏好 |
| allowInterruptOpportunity | bool | true | — | 是 | 机会充电可中断 |
| maxQueueLen | int | 3 | 0–20 | 是 | 排队上限 |

### 6.7 观测与验收

| 指标 | 目标 |
| --- | --- |
| 强制充电遵守率 | 100%（电量 ≤ force 时不接新任务） |
| 桩互斥 | 0 违规（DB 唯一约束 + 压测） |
| 分配记录 | 车辆/桩/起止/充电量可查（CHG-002 判据 3） |
| 无桩行为可观测 | 车辆状态与 `wait_reason` 可见（判据 2） |

**算法工程师交付物**：默认实现 + 6 组夹具（强制充电、机会充电、任务到来中断、无桩三策略、桩故障、低电量不可达）+ 断言。

---

## 7. 插件宿主实现要求（调度核心侧）

### 7.1 调用骨架

```go
func (h *Host) InvokeDispatch(ctx context.Context, in *DispatchInput) (out *DispatchOutput, err error) {
    p := h.registry.Get(algo.KindDispatch, h.sceneConfig(in.Task.SceneID).Dispatch)
    cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
    defer cancel()

    defer func() {
        if r := recover(); r != nil {
            h.degrade(p, in.Task.SceneID, "panic", fmt.Sprint(r))
            out, err = h.fallback.Dispatch(cctx, in)   // 默认策略
        }
    }()

    start := time.Now()
    out, err = p.Decide(cctx, in)
    h.metrics.Observe("algo_dispatch_cost_ms", time.Since(start))
    if err != nil || cctx.Err() != nil {
        h.degrade(p, in.Task.SceneID, "timeout_or_error", errString(err))
        return h.fallback.Dispatch(ctx, in)
    }
    if verr := ValidateDispatch(in, out); verr != nil {
        h.degrade(p, in.Task.SceneID, "invalid_output", verr.Error())
        return h.fallback.Dispatch(ctx, in)
    }
    h.decisionLog.Write(p, in, out)   // 异步批量落库
    return out, nil
}
```

**降级记录字段**：`kind`、`plugin`、`plugin_version`、`scene_id`、`reason`、`detail`、`occurred_at`；同时产生 `error`/`critical` 级告警，包含插件名、场景、时间、原因（ALG-003 判据 2）。

### 7.2 宿主必须提供的校验函数

| 函数 | 覆盖 |
| --- | --- |
| `ValidateDispatch` | 3.4 的 DH-1～DH-4 + 数值合法性 |
| `ValidatePlan` | 4.4 的 PH-1～PH-9（逐边连通、方向、封闭、能力、电梯服务楼层、代价一致性） |
| `ValidateTraffic` | 5.4 的 TH-1～TH-8（含容量与租约） |
| `ValidateCharging` | 6.4 的 CH-1～CH-7（含可达性） |

**校验失败即降级**，不得"部分采纳"（避免半正确决策引发交通问题）。

### 7.3 插件注册与选择（v1.0 范围）

| 项 | v1.0 行为 | 依据 |
| --- | --- | --- |
| 注册 | 启动期静态注册（`init()` 或显式 `Register`） | ALG-002 在 v1.1 |
| 选择 | 配置 `scene.algo.dispatch = "dispatch-nearest@1.0.0"`；变更需重启 | ALG-001 判据 1 |
| 参数 | 界面修改 → `config_item` → 广播 → 下次调用生效（≤30s） | ALG-001 判据 3、SYS-006 |
| 不可用插件 | 启动时报错拒绝启动（fail fast），不静默回退 | 避免"以为换了算法" |
| 隔离 | panic/timeout/非法输出 → 降级 + 告警，调度不中断 | ALG-003 判据 1 |

### 7.4 性能红线

1. 插件内禁止分配大对象（>1MB/次）；候选/图访问用只读访问器，禁止整图复制。
2. 禁止在插件内起 goroutine（返回后仍有活动即视为缺陷）。
3. 任何缓存必须由宿主提供（路径缓存、距离矩阵），插件不得自建全局缓存（会破坏多实例一致性与内存可控）。
4. 所有循环必须有上界（候选 ≤200、途经点 ≤8、电梯 ≤20）。

---

## 8. 默认实现基线（宿主内置 fallback）

| 算法 | 默认实现 | 复杂度 | 目标耗时 |
| --- | --- | --- | --- |
| 派单 | 最近空闲车：`ETA + 0.3×队列 + 0.2×(100-电量)` 最小 | O(n log n)，n≤200 | ≤2ms |
| 路径 | 分层 A*（ALT 启发），跨层枚举可用电梯组合（≤3 部） | O(E log V)，10k 站点 | 单层 ≤40ms，跨 3 层 ≤150ms |
| 管制 | 优先级 + FIFO + 60s 老化；路口互斥；环检测后低优先级回退 | O(V+E) | ≤3ms |
| 充电 | 三段阈值状态机 + 最近可用桩 | O(m)，m≤50 | ≤1ms |

**fallback 必须是独立实现**，不得调用同一插件（避免插件缺陷导致双重失败）。

---

## 9. 算法工程师交付物与验收口径

### 9.1 交付清单（每个插件）

| # | 交付物 | 要求 |
| --- | --- | --- |
| 1 | Go 实现（`internal/algo/plugins/<kind>/<name>/`） | 实现对应接口，`Params()` 完整 |
| 2 | 单元测试 + 夹具 | 覆盖本文档列出的场景；`go test ./...` 通过 |
| 3 | 基准测试 | `go test -bench` 报告，达到 4.5/3.5/5.5/6.5 的时间预算 |
| 4 | 参数说明 | 每个 `ParamSpec` 有标题、单位、默认、范围、调参建议 |
| 5 | 目标函数说明 | 公式、权重含义、边界行为（无解/无候选/无桩） |
| 6 | 回放验证 | 用模拟器 24h 轨迹回放，输出指标对比（完成时长、等待、死锁次数、充电次数） |
| 7 | 降级行为说明 | 明确超时/panic/非法输出时的表现 |
| 8 | 变更记录 | 版本号 + 变更点 |

### 9.2 验收口径（不得降级）

| 项 | 判定 |
| --- | --- |
| 契约符合 | 输入输出字段、枚举、单位与本文档一致；无越界字段 |
| 硬约束 | 校验函数 0 失败（压测与夹具） |
| 时间 | 达到各自硬超时与目标耗时 |
| 确定性 | 相同输入 + 相同 Seed 输出一致（回放复现） |
| 隔离 | 注入 panic/超时/非法输出后调度不中断、告警含插件名/场景/时间/原因 |
| 可解释 | 每个决策有中文 `Reason`，界面可见 |
| 参数 | 修改后 ≤30s 生效，非法值被拒并定位字段 |

### 9.3 与需求的对应

| 需求 | 本契约中的落点 |
| --- | --- |
| ALG-001 判据 1 | 四类插件接口 + 配置选择（7.3） |
| ALG-001 判据 2 | 输入输出契约 + 超时约定（2、3–6 章） |
| ALG-001 判据 3 | 参数 schema + 热生效（2.1、各 3.6/4.6/5.6/6.6） |
| ALG-003 判据 1 | panic 隔离（7.1） |
| ALG-003 判据 2 | 降级告警字段（7.1） |
| ALG-003 判据 3 | 非法输出校验（2.5、7.2） |
| SCH-002 判据 2 | 规划硬超时 250ms + 宿主 50ms |
| SCH-003/004 | 管制硬约束 TH-1～TH-8、死锁兜底 |
| SCH-005 | 派单候选评分与理由 |
| CHG-001/002 | 充电三段阈值与桩分配 |
| NFR-002 | 各插件预算与调度周期 200ms 分解 |

---

## 10. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：四类算法接口、输入输出结构、硬/软约束、目标函数、时间预算、降级与校验、参数表、交付与验收口径 |
