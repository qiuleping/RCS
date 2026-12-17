# 中力 RCS 调度系统 v1.0 算法契约（四类插件）

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ALG-CT-001 |
| 版本 | v1.5（登记输出生命周期 G-33、零值插件 G-34 与发布门禁 R3） |
| 日期 | 2026-12-17 |
| 缺口裁定 | 算法侧 34 项（G-01～G-34）逐项裁定见附录 A；需算法侧修改：G-12（P1）、G-10/G-30（P3）、G-34（进行中）；G-31/G-32 已在 b365558 闭环；G-17 常量清理为可选 |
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
| 输出所有权 | 输出所有权在返回时转移宿主；允许插件复用缓冲，但须满足 2.7 的最短生命周期；宿主跨周期/异步保留必须深拷贝 | 宿主违反=P1；插件违反=P2 |
| 确定性 | 相同输入 + 相同 `Input.Seed` → 相同输出（不含耗时/时间戳/随机值，可复现回放） | 影响验收复算与问题定位 |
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

> 修订（裁定 G-01/G-02）：并非所有输出都有顶层 `Reason`。公共字段按下表定义，具体结构以 3.3/4.3/5.3/6.3 为准。

| 输出 | 原因字段 | 有效期字段 | `Meta` 内容 |
| --- | --- | --- | --- |
| `DispatchOutput` | `Reason string`（必填） | `ValidUntil`（可选） | 候选数、评分项、目标区域等确定性值 |
| `PlanOutput` | `Reasons []DecisionReason`（≥1 条；同站场景为 `same_station`，见 4.3） | **无**：由宿主按缓存 TTL 与 `MapVersion` 管理 | 搜索节点数、电梯候选等确定性值 |
| `TrafficOutput` | 每条 `Grant/Denial/Yield/Rollback/DeadlockResolution` 自带 `Reason`，另有 `Reasons map[vehicleID]string` 汇总 | 无：按周期有效 | 竞争者数、授权数等确定性值 |
| `ChargingOutput` | `Reason string`（必填） | `ValidUntil`（可选） | 阈值、桩数、策略名等确定性值 |

**`Reason` 要求**：中文、≤200 字、可直接展示给运维；不含堆栈与实现细节。

**`Meta` 确定性要求**：只允许由输入推导出的确定性值（计数、评分、阈值、策略名、目标区域）。**禁止**写入耗时（如 `costMs`）、当前时间戳、随机数、内存/协程信息——耗时统一由宿主指标 `algo_*_cost_ms` 记录，写入 `Meta` 会破坏"同输入同输出"（裁定 G-02）。

### 2.5 非法输出判定（宿主统一执行）

| 判定 | 示例 | 处理 |
| --- | --- | --- |
| 枚举越界 | `Action="go_charge"`；`Priority="urgent"`；原因码不在 4.3 白名单 | 拒绝 + 降级 + 告警 |
| 引用不存在对象 | 车辆 ID/站点 ID/边 ID 不在快照中 | 拒绝 + 降级（REQ-ALG-003 判据 3） |
| 违反硬约束 | 授权同一互斥锁给两车；把大车规划进禁行边 | 拒绝 + 降级 + 告警 |
| 数值非法 | NaN/Inf、负代价、超时长为 0、SOC 越界 | 拒绝 |
| 不完整 | 路径段不连通、缺起终点 | 拒绝 |
| 超时 | 超过 `Budget` | 取消 + 降级 |

降级统一行为：使用内置默认算法重算一次；仍失败则该任务本周期不决策（保持 `wait`/原状态），记 `plugin_degrade_event(kind, plugin, scene, reason, at)` 并产生告警（含插件名、场景、时间、原因）。

### 2.6 输出生命周期与所有权（G-33）

> 背景：为降低分配，插件可用固定槽位复用输出缓冲（管制为 2 槽环形工作区）。此时返回的 `Grants/Denials` 等切片在下一次同实例调用时可能被覆盖。**槽位互斥只保证"调用期间"该槽不被其他调用占用，不保证"返回后"内容可变性**；宿主不得据此长期持有输出。

| 编号 | 规则 | 责任方 |
| --- | --- | --- |
| OL-1 | 输出所有权在返回时转移宿主；插件不得在返回后由任何 goroutine 改写已返回对象 | 插件 |
| OL-2 | 插件可复用缓冲，但必须保证已返回输出**在下一次同实例调用开始前不被改写**；采用 K 槽（K≥2）可延长，但契约只保证 1 次调用的宽限，宿主不得依赖更多 | 插件 |
| OL-3 | 宿主必须在**同一调度周期内同步消费**输出（`CycleID` 对应的决策应用完成前）；不得跨周期、跨 goroutine 或投递到异步队列后继续读 | 宿主 |
| OL-4 | 宿主如需保留（决策日志、事件、回调、重试、跨周期比较），必须**深拷贝**：切片重建、元素值复制、嵌套 map/切片递归复制；仅复制切片头不算 | 宿主 |
| OL-5 | 同周期多次调用同一插件时，宿主应消费完上一次输出后再发起下一次；若必须并行，各自在返回后立即深拷贝 | 宿主 |
| OL-6 | 插件无法保证 OL-2（如单槽缓冲）时，必须每次返回新分配对象 | 插件 |

```go
// 错误：异步日志/事件持有插件输出指针，后续调用会改写（实测 Grants 1000 → 1）
go decisionLog.Write(out)
// 正确：同周期消费，或返回后立即深拷贝再异步
go decisionLog.Write(cloneTrafficOutput(out))
```

**违反后果**

| 违反方 | 后果 | 定级 |
| --- | --- | --- |
| 宿主违反 OL-3/OL-4 | 读到被改写/已释放的锁集合，可能把失效授权写入世界态 → 互斥失效、两车同一路段 | **P1 安全缺陷**，阻断发布 |
| 插件违反 OL-1/OL-2 | 返回后改写或宽限不足，宿主无法安全消费 | **P2 契约违约**，改实现或降为单槽即复制 |

**校验方式**

1. `go test -race`：并发调用插件 + 宿主延迟读取旧输出；未拷贝应触发数据竞争。
2. 生命周期夹具：取得输出 `O1` → 再调用 3 次 → 断言**宿主保存的副本**与 `O1` 原值一致；不得直接断言 `O1`（复用是允许的）。
3. 代码审查：宿主不得把 `*TrafficOutput`、`[]Grant` 等存入跨周期结构、channel 或异步日志队列；入队/落库前必须已完成深拷贝。
4. 插件侧：连续调用 3 次，在第 2 次调用开始前读取第 1 次输出并断言未被改写；禁止后台 goroutine 写输出。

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
    {"vehicleId":"v-07","score":-18.235,"eta":18.4,"breakdown":{"eta":-18.4,"queue":0,"batteryMiss":0.126,"idle":0.039,"areaBalance":0}},
    {"vehicleId":"v-12","score":-23.871,"eta":24.0,"breakdown":{"eta":-24.0,"queue":0,"batteryMiss":0.126,"idle":0.003,"areaBalance":0}}
  ],
  "reason": "AGV-007 距取货位 18.4s、空闲 118s、电量 78%，综合最优",
  "meta": {"evaluated": 6, "targetArea": "A1", "areaPressure": 0.1}
}
```

> 示例数值按 3.4 的公式与默认权重自洽（`idleCapSec=300`、`SafeSOC=15`）；评分绝对值无业务含义，只有相对排序有意义（裁定 G-09）。

### 3.4 约束

**硬约束（宿主已保证，插件必须不违反）**

| 编号 | 约束 |
| --- | --- |
| DH-1 | 输出 `VehicleID` 必须 ∈ `Candidates` |
| DH-2 | `Ranked` 内车辆必须 ∈ `Candidates`，且 `VehicleID` 若非空必须是 `Ranked[0]` |
| DH-3 | 不得改变任务优先级、不得指定未在候选中的车辆、不得返回多个车辆 |
| DH-4 | 不得因"更优但被过滤"的车辆而返回空（过滤已生效） |

**软约束（目标）**

1. 最小化任务开始执行时间：以 ETA（车辆到首站点）衡量；**动作耗时不在插件职责内**（输入无动作耗时字段），由宿主用于展示与统计（裁定 G-08）。
2. 避免把连续任务压给同一车：单车队列长度惩罚。
3. 电量安全：低电量车辆降权（但不得低于安全线的车已在候选外）；安全线 `SafeSOC` 取宿主注入的 `params.minBattery`（默认 15，裁定 G-07）。
4. 区域均衡：目标区域压力高时降权，且优先选"当前所在区域压力低"的车，避免局部拥堵（配合 ARE-002，公式见下，裁定 G-06）。
5. 公平性：长时间空闲车优先（防饿死）。
6. 稳定性：避免同一任务在相邻周期反复换车（宿主只执行一次分配，但排序抖动会影响多任务竞争）。

**默认目标函数（可替换，但需在文档中写清）**

```
score(v) = w_eta      * (-ETA(v, task))
         + w_queue    * (-QueueLen(v))
         + w_battery  * (Battery(v) - SafeSOC) / 100
         + w_idle     * min(IdleSeconds(v), IdleCap) / IdleCap
         + w_area     * (-Pressure(targetArea, v))

Pressure(a, v) = P(a) + (P(area(v)) if area(v) != a else 0)
P(x) = (Vehicles(x) + 1) / Capacity(x)   , Capacity(x) > 0
P(x) = 0                                 , Capacity(x) = 0（不限）
```

默认权重：`w_eta=1.0, w_queue=0.3, w_battery=0.2, w_idle=0.1, w_area=0.2`；`IdleCap=300s`。权重全部可通过界面配置并热生效（REQ-ALG-001 判据 3）。

> **裁定 G-06**：原式 `AreaPressure(targetArea, v)` 与 `v` 无关，对全部候选是常数，区域均衡项实际不改变排序。现改为"目标区压力 + 车辆当前区压力（跨区时）"，同区候选退化为原式，使该项真正参与排序；`AreaLoadView` 已含所需字段，无需新增输入。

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

// GraphView 只读地图访问器（必须是 interface，不能是带函数字段的 struct）。
// 地图标识与版本由 PlanInput.Meta 提供。
type GraphView interface {
    Station(id string) (StationRef, bool)
    // EdgesFrom 返回"从 s 出发可通行"的边：宿主已按 direction 展开双向边的反向副本，
    // 返回项的 From 恒等于 s；插件不得假设能看到未展开的反向边。
    EdgesFrom(s string) []EdgeView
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

**输入契约补充**

1. **`GraphView` 是接口**（裁定 G-03）：按上签名实现；`MapID/MapVersion` 一律取 `Meta`，不在地图访问器上重复暴露。
2. **`EdgesFrom` 语义**（裁定 G-04）：宿主负责展开双向边，返回项 `From == s`。宿主校验 PH-2 可容忍"原始方向"的写法（`direction=bidirectional` 且 `From/To` 反向），但插件应优先按展开后的视图实现。
3. **`EdgeView` 不含宽/高/载重**（裁定 G-05）：v1.0 的边级通行闸门是 `AllowedTypes` + 动态 `ForbiddenTypes`；几何尺寸（巷道宽、转弯半径、轿厢尺寸）由地图静态校验（MAP-006 八类 + G-11 几何校验）和宿主派单前置过滤承担，不进入规划插件输入。v1.1 如需按边限高限宽，再增 `MinWidthMM/MaxHeightMM`。
4. **`Elevators` 必须完整**（裁定 G-12）：宿主为图中每个 `ConnectorView` 提供 `ElevatorOption`。**缺失 = 不可用**（unknown ≠ available）：插件必须跳过缺失电梯的连接器；若所有可达连接器均不可用或缺失，返回 `ErrNoPath{Reason:"无可用电梯"}` 并等待，**不得用默认等待/乘梯时间兜底**（FLR-003 判据 2）。兜底常量 `15s/10s` 仅可用于"电梯存在但 `EstWaitSec/EstRideSec` 为 0"的估计补齐，不可用于缺失电梯。
5. **服务楼层前置过滤**（裁定 G-31/ALG-001）：插件在枚举跨层候选时必须按 `ServedFloors` 过滤，要求该段换层的**两端楼层都在服务楼层内**；不得依赖宿主 PH-7 拒绝——PH-7 仅作兜底校验，一旦触发即记非法输出并降级（会造成可见的降级抖动）。该场景须有夹具：`ServedFloors` 不含目标层 → 不选该梯；全部不满足 → `ErrNoPath`。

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
    Code    string  // 见 4.3 白名单：road_class_preferred/detour_congestion/detour_over_limit/elevator_low_wait/same_station
    Message string
    Detail  map[string]any
}
```

```json
{
  "segments": [
    {"floorId":1,"stations":["WH1F-000-01","WH1F-000-05","EL-2-HALL-1"],"edges":["E-1","E-2"],"enterVia":"","exitVia":"elevator_hall","cost":14.2,"etaSec":18.0,"lengthM":22.5},
    {"floorId":2,"stations":["EL-2-IN-2","WH2F-001-01","WH2F-012-03"],"edges":["E-11","E-12"],"enterVia":"elevator_inside","exitVia":"","cost":9.8,"etaSec":12.0,"lengthM":15.0}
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

**原因码白名单（裁定 G-30/ALG-011）**

| `code` | 适用条件 | 语义/要求 |
| --- | --- | --- |
| `road_class_preferred` | 同层选路 | 主干道权重更低，说明优先的边 |
| `detour_congestion` | 拥堵绕行 | 说明绕行路段与代价增量，不得超过 `maxDetourRatio` |
| `detour_over_limit` | 按 4.6 重算后仍超过 `maxDetourRatio` | 必须返回基线路径与绕行路径中代价更优者；`Detail` 至少含 `baselineLengthM/actualLengthM/maxDetourRatio`（G-15） |
| `elevator_low_wait` | 跨层多梯可达 | 说明综合代价差；`Detail` 至少含 `elevatorId/estWaitSec/estRideSec` |
| `same_station` | 全部途经点相同（含起点=终点） | 返回**单段零边**路径（`Stations=[S]`、`Edges=[]`、`Cost/EtaSec/LengthM=0`、`ElevatorChoices=[]`），`Reasons` 至少一条 `same_station`，Message 例：“起点与终点相同，无需移动” |

- `PlanOutput.Reasons` 必须 **≥1 条**，且 `code` 必须在上表白名单内；未知 code 视为非法输出（2.5）。
- **无解不得用 `PlanOutput` 表达**：必须返回 `ErrNoPath`（PH-8），诊断文字放 `ErrNoPath.Reason`；v1.2 草案中的 `no_path` 原因码与 PH-8 冲突，v1.3 起从白名单移除。
- **同站判定**：全部途经点的 `(mapId, stationId, floorId)` 完全相同；仅比较 `stationId` 会把跨层同名站点误判为同站。
- `same_station` 只允许在全部途经点相同时出现；起终点不同却返回 `same_station` → 非法输出。
- 宿主可在调用插件前对同站任务短路，但必须构造与插件一致的 `PlanOutput`（单段零边 + `same_station` 原因）并写入决策日志，不得只写日志而返回空 `Reasons`、也不得落库空 `Reasons`。
- **白名单扩展**：新增原因码须登记本表并更新变更记录，算法与宿主按同一契约版本发布；宿主不得接受白名单外的 code。

### 4.3.1 跨层表示约定（裁定 G-13/G-14）

1. **连接器内移动不是边**：厅位→梯内位、乘梯、梯内位→厅位的位移不写入 `Edges`；`Edges` 只表示同一楼层内的真实路径边，长度恒为 `len(Stations)-1`（与 PH-2 一致）。
2. **换层只发生在段边界**：离开段（`fromFloor`）的末站是电梯厅位且 `ExitVia="elevator_hall"`；进入段（`toFloor`）的首站是梯内位且 `EnterVia="elevator_inside"`。
3. **`ElevatorChoice` 与段端点一一对应**：`HallStation` = 离开段末站，`InsideStation` = 进入段首站，`FromFloor/ToFloor` = 相邻两段楼层；一部电梯一次换层对应且仅对应一条 `ElevatorChoice`。
4. **电梯代价归属**：等待 + 乘梯的时间与代价计入**进入段**（`segments[i+1].Cost/EtaSec/LengthM` 中的 Cost/EtaSec；`LengthM` 不含垂直位移），从而 `TotalCost = Σ Segment.Cost`、`EtaSec = Σ Segment.EtaSec` 恒成立（PH-9）。
5. **地图建模例外**：若现场地图只在每层建"梯内位"而未建厅位，宿主可放宽 `ExitVia="elevator_inside"` 并把该约定写入 `Meta.mapConvention`；校验以 `ConnectorView.Halls/Inside` 的并集为准，不强制字面值。

### 4.4 约束

**硬约束（宿主校验，违反即非法输出）**

| 编号 | 约束 | 校验点 |
| --- | --- | --- |
| PH-1 | 所有 `Stations` 必须存在于 `MapVersion` | 逐 ID 查图 |
| PH-2 | `Edges[i]` 必须连接 `Stations[i]`→`Stations[i+1]`（双向边允许以反向形式引用）；段内不得出现连接器移位 | 邻接校验 |
| PH-3 | 边/站点不得在 `Dynamic.Closed*` 中 | 黑名单校验 |
| PH-4 | 车型可通行：`AllowedTypes` + 动态 `ForbiddenTypes` + `SpeedByType`（宽高/载重不在边视图，由宿主前置过滤，见 4.2 补充 3） | 能力校验 |
| PH-5 | 首段首站 = `Waypoints[0].Station`，末段末站 = 最后 `Waypoint` | 端点校验 |
| PH-6 | 途经点必须按顺序出现在路径中 | 序列校验 |
| PH-7 | 跨层：(a) 段间楼层不同时 `ExitVia/EnterVia` 非空且符合 4.3.1；(b) 每个换层有且仅有一条 `ElevatorChoice`，电梯存在、可用、服务两楼层；(c) `Elevators` 缺失的电梯视为不可用 | 连接器校验 |
| PH-8 | 不连通/无解必须返回 `ErrNoPath`，不得返回局部路径 | — |
| PH-9 | `TotalCost` = 各段 `Cost` 之和（±1e-6）；`LengthM`/`EtaSec` 同 | 数值校验 |
| PH-10 | `Reasons` ≥1 条且 `Code` 在 4.3 白名单；全部途经点相同时必须含 `same_station` 且路径为单段零边，非全同不得含 `same_station` | 原因与同站结构校验 |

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
| 有效期 | `PlanOutput` 无 `ValidUntil`；有效期由宿主按缓存键 `(MapVersion, from, to, type, weights, budget)` 与 TTL（默认 5s）管理（裁定 G-11） |
| 超时/非法 | 降级：① 查缓存旧路径（若起终点一致且边未封锁）② 退化为"到最近安全停靠位"的短路径 ③ 仍失败 → 任务挂起 + 告警（SCH-006 判据 3） |
| 预算 | `PlanInput.Budget` 为宿主给定预算（默认 250ms，且不大于宿主硬超时）；插件须以 `min(ctx deadline, Meta.Now+Budget)` 作为内部子超时并据此收敛搜索，不得忽略；`Budget≤0` 按 250ms 处理；预算耗尽且无完整可行解 → 返回错误由宿主降级，**不得返回局部路径**（G-32） |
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
| maxDetourRatio | float | 1.5 | 1.0–3.0 | 是 | 绕行上限（基线见下） |
| maxWaypoints | int | 8 | 2–16 | 否 | 途经点上限 |

**宿主参数（不属于插件 `Params()`）**

| Key | 默认 | 说明 |
| --- | --- | --- |
| cacheTTLSec | 5 | 路径缓存 TTL，由宿主维护；插件**不得**声明该参数或实现缓存（裁定 G-10） |
| maxCacheEntries | 50000 | 宿主任 LRU 容量 |

**`maxDetourRatio` 口径（裁定 G-15）**：基线最短路 = 仅 `lengthWeight=1`、其余权重为 0 的 A*（不计拥堵、道路等级、电梯等待）。当结果 `LengthM > ratio × baseline.LengthM` 时，插件须以"去拥堵、去道路等级权重"的纯长度最优重算一次；若重算仍超限，返回两者中更优者并在 `Reasons` 标注 `detour_over_limit`，由宿主按现场策略决定接受或延后。

**实现常量（裁定 G-32）**：搜索扩展上限（原 `maxExpansions`）、迭代轮数等实现细节常量**不得**作为 `ParamSpec` 暴露；确需现场可调时，须先登记本节（类型/默认/范围/热生效）并评审，否则由实现内部固定。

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

**输入语义补充（裁定 G-17/G-21/G-22）**

1. **单向/逆行由宿主保证**：`TrafficInput` 不含图拓扑。宿主在构造 `Requested` 时已按边方向过滤，只提交"方向合法"的下一组锁；`OneWayEnforced` 在宿主应用授权前复核。插件不产出 `oneway_conflict`，该值在 v1.0 仅作宿主侧拒绝原因（G-17）。
2. **`ForbiddenPairs` v1.0 可忽略**：宿主应把"对向互斥/路口禁组合"建模为 `junction` 锁，或拆成不可同时持有的 `edge` 锁。v1.1 若启用，语义为"`[keyA,keyB]` 不得同时被两车以 exclusive 持有"，插件须在裁决中排除该组合。
3. **`Queues` 仅用于观测**：`WaitedMs` 是老化与优先级判定的唯一权威字段；`Queues` 只用于解释与排障，插件不得以队列到达序替代 `WaitedMs`（G-22）。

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
    Reason    string // resource_busy/priority_lower/deadlock_avoid/capacity_full/retry_after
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

**`ToStation` 语义（裁定 G-18）**：`Yield.ToStation` / `Rollback.ToStation` 是**建议目标**，不是插件必算结果：

| 取值 | 含义 | 宿主行为 |
| --- | --- | --- |
| 空字符串，或等于车辆当前位置 | "无指定目标" | 宿主按策略选最近安全停靠位（距离 ≤ 配置上限），并写任务时间线 |
| 非空且存在于地图 | 指定回退点 | 宿主校验可达后执行；不可达则退回上一条规则 |
| 不存在于地图 | 非法输出 | 拒绝 + 降级（2.5） |

v1.0 不向插件传拓扑或候选停车位，避免每周期为每车计算候选集；插件不得编造站点 ID。

**`Denial.Reason` 白名单（裁定 G-32/ALG-013）**

| `reason` | 语义 | 附加要求 |
| --- | --- | --- |
| `resource_busy` | 目标锁/资源被他人持有 | `RetryAfterMs` > 0 |
| `priority_lower` | 请求方优先级低于持有方 | 持有方优先级更高且未超过老化兜底 |
| `deadlock_avoid` | 为解除/避免环而拒绝 | 应同时出现在 `Deadlocks` 或 `Reasons` 说明环 |
| `capacity_full` | 区域/电梯容量已满 | 需给 `Lock` 与容量依据 |
| `retry_after` | 无具体冲突，仅要求按 `RetryAfterMs` 重试（瞬时容量/策略节流） | `RetryAfterMs` > 0；对应实现常量 `DenialRetryAfter` |

- `Denial.Reason` 必须 ∈ 上表白名单；未知值按非法输出处理（2.5）。
- 白名单扩展规则同 4.3：登记本表 + 变更记录，算法与宿主同版本发布。

### 5.4 约束

**硬约束（宿主校验，违反即非法）**

| 编号 | 约束 | 说明 |
| --- | --- | --- |
| TH-1 | 同一 `exclusive` 锁不得同时授权给两车 | 互斥（SCH-003 判据 1） |
| TH-2 | `Grants` 中的锁必须 ∈ 该车 `Requested`；`Yields/Release` 中的锁必须 ∈ 该车 `Held` | 防越权释放 |
| TH-3 | 电梯授权数 ≤ `ElevatorCapacity`；区域在车数 ≤ `AreaCapacity` | FLR-005 判据 1、ARE-002 |
| TH-4 | 单向边不得逆向授权 | **宿主不变量**（G-17）：构造 `Requested` 前过滤、应用授权前复核；插件输出层不校验，也不产出 `oneway_conflict` |
| TH-5 | 路口互斥：同一 junction 同时仅一车（`JunctionExclusive`） | 判据 2 |
| TH-6 | `LeaseMs` ∈ (0, `MaxLeaseMs`] | 防永久占用 |
| TH-7 | 不得对同一车辆同时 `Grant` 与 `Denial` 同一锁 | 自相矛盾 |
| TH-8 | 不得授权已被他人持有且未过期的锁 | 复用 `LockTableView` |
| TH-9 | 同批次被 `Yield/Rollback` 释放的锁不得在本批次再授权 | 车辆尚未驶离，释放 ≠ 清空；须等下一周期位置更新（G-20） |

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
| 批次应用顺序 | 宿主按 **① Rollbacks/Yields 释放 → ② Grants 授权 → ③ Denials 记录** 原子应用；本批次释放的锁下一周期才可再授权（TH-9，G-20） |
| 死锁 | 即使插件未输出，宿主仍执行兜底检测（每 5 周期）并强制解除，避免插件缺陷导致永久死锁 |
| 输出消费 | 本周期内消费完毕；跨周期/异步保留必须深拷贝（2.6 OL-3/OL-4），2 槽复用下第 3 次调用会覆盖第 1 次输出 |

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

**策略入参与插件参数分离（裁定 G-19）**：`elevatorCapacity`、`areaCapacity`、`forbiddenPairs`、`oneWayEnforced` 等按 id/集合展开的项属于 `TrafficPolicy`，由宿主从配置解析后随输入下发；插件 `Params()` 只声明标量可调项（上表 7 行）。界面按"策略配置"与"算法参数"两组展示，不对 map 类型生成表单。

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
    Priority      int    // 充电任务优先级 0–100，越大越优先；v1.0 五档见下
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

**字段语义（裁定 G-26/G-27）**

| 字段 | 规则 |
| --- | --- |
| `Priority` | 0–100，越大越优先。v1.0 五档：**100** 强制充电 / **90** 中断机会充电 / **80** 机会充电 / **60** 排队 / **50** 待命等待；宿主直接按该值与其他任务比较，不做二次映射 |
| `interrupt` 的 `ChargerID` | 可为当前桩 ID；`TargetSOC` 固定 0（不要求大于当前电量） |
| `interrupt` 的 `Interruptible` | 固定 `true` |
| `wait` 的 `ChargerID` | 可为空；若携带则必须存在于 `Chargers` |

### 6.4 约束

**硬约束（宿主校验）**

| 编号 | 约束 |
| --- | --- |
| CH-1 | `Action` ∈ 5 种枚举 |
| CH-2 | `charge_now`/`queue` 必须给 `ChargerID` 且 ∈ `Chargers`，且 `State ∉ {fault,offline,disabled}` |
| CH-3 | `TargetSOC` ∈ (当前电量, 100] **仅对 `charge_now`/`queue` 生效**；`interruptible=false` 仅当 `Action=charge_now` |
| CH-4 | 电量 ≤ `Force` 时：**存在可达可用桩**则必须 `charge_now` 且不接新任务；**无可用桩**时按 6.5 兜底（裁定 G-23） |
| CH-5 | 机会充电仅在 `CurrentTask==nil` 且电量 < `Opportunity` 时触发（CHG-001 判据 2） |
| CH-6 | 到桩剩余电量 ≥ `ReserveBattery`：`Battery - EtaFromVehicleSec × batteryDrainPerSec`，不可达则不选该桩（G-25） |
| CH-7 | 同一充电桩不得同时分配给两车（宿主经 `resource_occupancy` 唯一约束保证） |
| CH-8 | 已充电至/超过 `Target` 且 `Charging=true` → 返回 `wait`，由宿主结束会话；此分支不校验 `TargetSOC`（G-28） |
| CH-9 | `queue` 必须有 `ChargerID`；**完全无可用桩时不得返回 `queue`**，统一 `wait` 或按策略 `standby/keep_working`（G-24） |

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
| 无桩可用 | 按 `NoChargerBehavior`：`standby`（去待命位）/`keep_working`（继续接任务）；`queue` 因无 `ChargerID` 退化为 `wait`，由宿主区域队列承接（G-24）。**强制阈值下同样适用**：不产生假充电任务、不空等（G-23） |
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
| batteryDrainPerSec | float | 0.01 | 0–1 | 是 | 到桩途中电量消耗（%/s），用于 CH-6 可达性估算（G-25） |

**参数分组**：`forceThreshold/opportunityThreshold/safeThreshold/targetSOC` 的**按车型键**（`forceThreshold.<type>` 等）由宿主解析后放入 `ChargeThresholds` 传入；插件 `Params()` 只声明默认标量键，用于界面兜底展示与默认值（与 G-19 同一规则）。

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
    h.decisionLog.Write(p, in, cloneDispatchOutput(out))   // 异步落库前深拷贝（2.6 OL-4）
    return out, nil
}
```

**降级记录字段**：`kind`、`plugin`、`plugin_version`、`scene_id`、`reason`、`detail`、`occurred_at`；同时产生 `error`/`critical` 级告警，包含插件名、场景、时间、原因（ALG-003 判据 2）。

### 7.2 宿主必须提供的校验函数

| 函数 | 覆盖 |
| --- | --- |
| `ValidateDispatch` | 3.4 的 DH-1～DH-4 + 数值合法性 |
| `ValidatePlan` | 4.4 的 PH-1～PH-10（逐边连通、方向、封闭、能力、电梯服务楼层、代价一致性、原因码与 `same_station`） |
| `ValidateTraffic` | 5.4 的 TH-1～TH-9；其中 TH-4 由宿主在构造请求与应用授权时校验，TH-9 由宿主的批次顺序（先释放后授权）保证 |
| `ValidateCharging` | 6.4 的 CH-1～CH-9（含可达性、无桩退化、达标等待） |

**校验失败即降级**，不得"部分采纳"（避免半正确决策引发交通问题）。

### 7.3 插件注册与选择（v1.0 范围）

| 项 | v1.0 行为 | 依据 |
| --- | --- | --- |
| 注册 | 启动期静态注册（`init()` 或显式 `Register`） | ALG-002 在 v1.1 |
| 选择 | 配置 `scene.algo.dispatch = "dispatch-nearest@1.0.0"`；变更需重启 | ALG-001 判据 1 |
| 参数 | 界面修改 → `config_item` → 广播 → 下次调用生效（≤30s） | ALG-001 判据 3、SYS-006 |
| 不可用插件 | 启动时报错拒绝启动（fail fast），不静默回退 | 避免"以为换了算法" |
| 零值实例 | 插件必须由构造函数创建；宿主注册时校验非零值。插件方法对零值/未初始化实例必须返回错误而非 panic（G-34） | 避免单点崩溃拖垮调度周期 |
| 隔离 | panic/timeout/非法输出 → 降级 + 告警，调度不中断 | ALG-003 判据 1 |

### 7.4 性能红线

> 修订（v1.3 复核 G-29/ALG-012）：原“禁止分配大对象（>1MB/次）”口径模糊，现拆为**单对象上限（代码审查判据）**与**单次调用累计分配预算（基准判据）**，两条独立判定。

1. **单对象上限（硬，代码审查判据）**：插件单次 `make/new` 产生的任何**单个连续分配**（切片/映射/结构体）不得超过 **1MiB（1,048,576B）**；候选/图访问必须只读，禁止整图复制（全量 `GraphView` 副本、全量 map 重建必违规）。
   - 宿主传入的只读快照（`GraphView`、`PlanInput` 各视图）由宿主分配，**不计入插件分配**；插件对其深拷贝的部分计入。
   - Go 不暴露单对象大小，本项**不做运行时校验**：以代码审查 + `-memprofile` 分配点核对为证据；违反记 **P1 实现缺陷**，修复后方可发布。
2. **单次调用累计分配预算（性能红线，不触发降级）**：

| 算法 | 基准场景 | 累计预算 | 实测 `B/op` | 判定 |
| --- | --- | --- | --- | --- |
| 派单 | 200 候选 | ≤1MiB | 60,300 | 通过 |
| 路径 | 10k 站点单层 | ≤12MiB | 8,764,639（8.36MiB） | 通过 |
| 路径 | 10k 站点跨 3 层 | ≤8MiB | 5,427,597（5.18MiB） | 通过 |
| 管制 | 2000 竞争者 | ≤4MiB | 2,184,349（2.08MiB） | 通过 |
| 充电 | 单车（≤50 桩） | ≤1MiB | 3,410 | 通过 |
| 充电 | 批量 ≤50 车/批 | ≤4MiB | 未测（v1.0 未启用批调用） | 待测 |

   - 判定以 `go test -bench . -benchmem` 的 `B/op` 为准，1MiB=1,048,576B；测试报告的“8.76MB/5.43MB/2.18MB”为十进制标注，折算 MiB 后仍在预算内，ALG-012 累计口径**判定通过**。
   - **跨层预算低于单层**的原因：跨层按“逐层分段规划、段间释放”实现，峰值取单层最大段而非三层叠加（实测 5.18MiB）；若改为三层并发展开，须重新裁定预算。
   - **单对象证据状态**：测试报告只给 `B/op` 与 `allocs/op`，未附 pprof/代码审查结论；按“累计预算通过 + 无整图复制”暂判**有条件通过**，算法侧补 1 份“最大单次分配及大小”清单后关闭。
   - 超累计预算或 `allocs/op` 明显偏高（如管制 9,150 次/op）：记 **P2 性能缺陷**，下迭代通过预分配/复用缓冲/减少临时 map 优化；**不判定非法输出、不触发降级**。
   - 预算不构成对 200ms 周期的豁免：宿主并发上限=CPU 核数、路径缓存命中率 ≥70%；若周期 P99 受影响，先收紧预算或降低分配，不得以“未超预算”放行。
   - 预算为首版基线，按目标硬件复测调整；调整须更新本表与变更记录。基准报告须附 `B/op`、`allocs/op`、P99 与最大单次分配。
3. 禁止在插件内起 goroutine（返回后仍有活动即视为缺陷）。
4. 任何缓存必须由宿主提供（路径缓存、距离矩阵），插件不得自建全局缓存（会破坏多实例一致性与内存可控）。
5. 所有循环必须有上界（候选 ≤200、途经点 ≤8、电梯 ≤20）。

---

## 8. 默认实现基线（宿主内置 fallback）

| 算法 | 默认实现 | 复杂度 | 目标耗时 |
| --- | --- | --- | --- |
| 派单 | 最近可用车：按 3.4 默认权重与公式评分取最大（eta1.0 / queue0.3 / battery0.2 / idle0.1 / area0.2，`SafeSOC=minBattery`） | O(n log n)，n≤200 | ≤2ms |
| 路径 | 分层 A*（欧氏距离可采纳启发；ALT 为可选优化，不要求预处理与全局缓存），跨层枚举可用电梯组合（≤3 部） | O(E log V)，10k 站点 | 单层 ≤40ms，跨 3 层 ≤150ms |
| 管制 | 优先级 + FIFO + 60s 老化；路口互斥；环检测后低优先级回退 | O(V+E) | ≤3ms |
| 充电 | 三段阈值状态机 + 最近可用桩 | O(m)，m≤50 | ≤1ms |

**fallback 确定性（裁定 G-32/ALG-013）**：内置 fallback 必须与主算法同口径——使用 §3.4 默认权重与公式、`SafeSOC=minBattery`，时间只取 `Meta.Now`（禁止 `time.Now`/`time.Since`）；相同输入 + Seed 结果一致。路径/管制/充电 fallback 同样不得读取墙钟或全局状态。

**fallback 必须是独立实现**，不得调用同一插件（避免插件缺陷导致双重失败）。

---

## 9. 算法工程师交付物与验收口径

### 9.1 交付清单（每个插件）

| # | 交付物 | 要求 |
| --- | --- | --- |
| 1 | Go 实现（`internal/algo/plugins/<kind>/<name>/`） | 实现对应接口，`Params()` 完整 |
| 2 | 单元测试 + 夹具 | 覆盖本文档列出的场景；`go test ./...` 通过 |
| 3 | 基准测试 | `go test -bench . -benchmem` 报告，达到 4.5/3.5/5.5/6.5 的时间预算与 7.4 的分配预算 |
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
| 内存 | 单对象 ≤1MiB（代码审查；违反=P1 实现缺陷）；`B/op` 不超 7.4 累计预算（超出=P2，不降级）；证据须含 `-benchmem`、`-memprofile` 与最大单次分配 |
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

## 10. 附录 A 契约缺口裁定表（G-01～G-34）

> 裁定对象：算法侧 `docs/algo/README.md` 第 5 节 28 项缺口 + 算法回归 ALG-011/ALG-012（G-29/G-30）+ 实现偏差 ALG-001/ALG-013（G-31/G-32）+ 复测遗留 R1/R2（G-33/G-34）。裁定原则：① 验收判据（安全、互斥、时长）优先于实现便利；② 契约不把插件无法执行的责任强加给插件（图拓扑、缓存、批次顺序归宿主）；③ 尽量接受实现口径，把返工压到最小；④ 已修复项也登记编号与证据，避免"修了但没入契约"再次漏出。

**统计**：34 项 = **30 项接受并修订契约（算法侧不改代码）** + **3 项需算法侧修改**（G-12 P1、G-10 P3、G-30 P3）+ **1 项待算法分支修复**（G-34，进行中）；G-17 另附可选清理（P4）；**G-31/G-32 已在 `b365558` 闭环**。

| 编号 | 缺口摘要 | 裁定 | 契约落点 | 算法侧动作 |
| --- | --- | --- | --- | --- |
| G-01 | 并非所有输出都有顶层 `Reason` | 接受 | 2.4 改为按输出类型定义原因字段 | 无 |
| G-02 | `Meta.costMs` 破坏确定性 | 接受 | 2.2/2.4 禁止耗时字段；3.3 示例已删 | 无（现有 `Meta` 均为确定性值） |
| G-03 | `GraphView` 写成带函数字段的 struct（非法） | 接受 | 4.2 改为 interface | 无（实现已如此） |
| G-04 | `EdgesFrom` 是否返回双向边反向副本未定义 | 接受 | 4.2 补充 2：宿主展开，`From==s`；PH-2 容忍原始方向 | 无（校验已兼容） |
| G-05 | `EdgeView` 无宽高/载重，尺寸约束不可校验 | 接受 | 4.2 补充 3 + PH-4：边能力以 `AllowedTypes` 为闸门，几何由地图校验与宿主前置过滤 | 无 |
| G-06 | 区域均衡项与候选无关、排序失效 | 接受 | 3.4 压力公式改为"目标区 + 车辆当前区" | 无（实现已如此） |
| G-07 | `SafeSOC` 来源未定义 | 接受 | 3.4：`SafeSOC = params.minBattery`（默认 15） | 无 |
| G-08 | 目标含动作耗时但输入无该字段 | 接受 | 3.4 软约束 1 改为仅 ETA，动作耗时归宿主 | 无 |
| G-09 | 评分示例与公式不自洽 | 接受 | 3.3 示例按默认权重重算并加说明 | 无 |
| G-10 | `cacheTTLSec` 声明为插件参数但插件不许缓存 | **接受 + 需算法改（P3）** | 4.6 移入"宿主参数"，插件 `Params()` 不得声明 | **从 `Params()` 删除 `cacheTTLSec`**（planner.go:51） |
| G-11 | `PlanOutput` 无 `ValidUntil` | 接受 | 2.4/4.5：由宿主按缓存 TTL 与 `MapVersion` 管理 | 无 |
| G-12 | `Elevators` 缺失某电梯时语义未定，实现按"可用+兜底 15s/10s" | **不接受"缺失=可用"** | 4.2 补充 4 + PH-7(c)：缺失 = 不可用；全不可用返回 `ErrNoPath("无可用电梯")` | **改（P1）**：跳过缺失连接器；删除"缺失按可用兜底"；仅 `EstWait/RideSec=0` 时用兜底估算（cost.go:17-18 用途收窄） |
| G-13 | 电梯等待/乘梯代价归属哪一段未定义 | 接受 | 4.3.1-4：计入进入段，保证 `TotalCost=Σ段` | 无（实现已如此） |
| G-14 | `Edges` 无法表达厅↔梯内位连接器移动 | 接受 | 4.3.1-1/2/3：连接器不是边，换层在段边界，厅→梯内位由 `ElevatorChoice` 表达 | 无（实现已如此） |
| G-15 | `maxDetourRatio` 的"最短路"口径未定义 | 接受 | 4.6 脚注：基线=纯长度 A*；超限去拥堵/等级权重重算一次；仍超限标注 `detour_over_limit` | 无 |
| G-16 | 目标称 ALT 预处理，但与"禁止全局缓存"冲突 | 接受 | 第 8 章：欧氏可采纳启发为默认，ALT 可选不强制 | 无（实现用欧氏） |
| G-17 | `TrafficInput` 无图，TH-4 不可在插件执行 | 接受（责任归宿主） | 5.2 补充 1 + TH-4 改宿主不变量；Denial 原因删除 `oneway_conflict` | 无；**可选清理（P4）**：删除未使用的 `DenialOneWayConflict` 常量 |
| G-18 | `Yield/Rollback.ToStation` 缺候选安全位 | 接受 | 5.3 `ToStation` 语义表：空/原位=宿主选最近安全位；非空须存在 | 无（实现填当前位置，符合"无指定目标"） |
| G-19 | `elevatorCapacity.<id>` 等无法用 `ParamSpec` 表达 | 接受 | 5.6：map 类参数走 `TrafficPolicy`，插件只声明标量 | 无 |
| G-20 | 同批次"释放"与"授权"顺序未定义 | 接受（安全优先） | 5.4 TH-9 + 5.5 批次顺序：先释放后授权；**本批释放的锁本批不再授权** | 无（实现已不重用） |
| G-21 | `ForbiddenPairs` 语义未定义 | 接受"v1.0 忽略" | 5.2 补充 2：宿主用 junction 锁建模；v1.1 再启用并定义语义 | 无（保留字段） |
| G-22 | `Queues` 与 `WaitedMs` 信息重叠 | 接受 | 5.2 补充 3：`WaitedMs` 权威，`Queues` 仅观测 | 无 |
| G-23 | CH-4"必须充电"与 CH-2"须有桩"冲突 | 接受 | 6.4 CH-4：以"存在可达可用桩"为前提；无桩走 6.5 | 无（实现已如此） |
| G-24 | 无桩时 `queue` 无法给 `ChargerID` | 接受 | 6.4 CH-9 + 6.5：无桩统一 `wait`，`queue` 退化 | 无（实现已如此） |
| G-25 | "到桩所需电量"缺消耗模型 | 接受 | 6.4 CH-6 + 6.6：新增 `batteryDrainPerSec`（默认 0.01 %/s） | 无（实现已加参数） |
| G-26 | `interrupt` 是否带桩与目标电量未定义 | 接受 | 6.3 字段语义：可带当前桩，`TargetSOC=0` | 无 |
| G-27 | 充电优先级无区间 | 接受 | 6.3：0–100，五档 100/90/80/60/50 | 无 |
| G-28 | 已充至目标时 `(current,100]` 无解 | 接受 | 6.4 CH-8：达标返回 `wait`，不校验 `TargetSOC` | 无 |
| G-29 | 7.4“单对象 >1MB”口径与实测 `B/op` 混淆（ALG-012） | 接受双层口径；**累计判定通过，单对象有条件通过** | 7.4：单对象 ≤1MiB（代码审查判据，P1）；累计预算：派单/充电单车 ≤1MiB、路径 10k 单层 ≤12MiB、跨 3 层 ≤8MiB、管制 2000 ≤4MiB、充电批量 ≤4MiB；超预算=P2，不降级 | 无必改；实测 8,764,639/5,427,597/2,184,349B 均达标；补“最大单次分配及大小”清单关闭单对象项；可选预分配优化 |
| G-30 | 单站路径 `Reasons` 为空，校验未拦截（ALG-011） | 接受纳入；**owner 修正白名单** | 2.5/4.3/4.4 PH-10/7.2：新增 `same_station` 与白名单；**移除与 PH-8 冲突的 `no_path`、补回 v1.1 已引入的 `detour_over_limit`**；同站按 `(mapId,stationId,floorId)` 判等并返回单段零边；宿主短路须产出同等 `PlanOutput` | **改（P3）**：单站输出补 `same_station`；`ValidatePlan` 校验非空、白名单与同站零边结构 |
| G-31 | 电梯未按 `ServedFloors` 过滤，选出不服务目标层的梯，靠 PH-7 拒绝（ALG-001） | 接受为**实现偏差**，契约口径不变、补前置义务 | 4.2 补充 5：插件枚举跨层候选时必须按 `ServedFloors` 过滤（两端楼层都在内），PH-7 仅兜底；新增夹具 | 已在 `b365558` 修复（过滤 + 夹具），契约固化，无新增返工 |
| G-32 | 4 项 P4：`maxExpansions` 外露、`retry_after` 无常量、fallback 公式/时间源不一致、`Budget` 未落地（ALG-013） | 接受为**实现偏差 + 契约补明确** | 4.6 实现常量不外露；5.3 `Denial.Reason` 白名单（含 `retry_after`）；§8 fallback 用 3.4 公式与 `Meta.Now`；4.5 `Budget`=内部子超时、不得返回局部路径 | 已在 `b365558` 修复（移除 `maxExpansions`、补 `DenialRetryAfter`、fallback 对齐、Budget 落子超时），契约固化 |
| G-33 | 管制 2 槽环形工作区：输出生命周期仅 2 周期，第 3 次调用覆盖第 1 次 Grants（R1，P2） | 接受缓冲复用，**限定生命周期**；"槽位互斥"只保护调用期间，不保护返回后读取 | 2.2/2.6/5.5/7.1：OL-1～OL-6（最短生命周期=至下一次同实例调用、同周期消费、跨周期/异步必须深拷贝）；违反定级（宿主 P1/插件 P2）；4 种校验方式 | 无必改（2 槽 ≥ OL-2 宽限）；补生命周期夹具与 `-race`；删除"并发调用由槽位互斥保护"的过度表述 |
| G-34 | 零值插件实例调用 panic（R2，P3） | 接受为**实现偏差**；契约补零值边界 | 7.3：插件须由构造函数创建、宿主注册时校验非零、方法对零值返回错误而非 panic | 算法分支修复中；夹具：零值调用返回错误且不 panic |

**需算法侧修改清单（按优先级）**

| 优先级 | 条目 | 修改内容 | 验收证据 |
| --- | --- | --- | --- |
| P1（安全，必改） | G-12 | 电梯缺失视为不可用；不可用连接器跳过；全部不可用时 `ErrNoPath("无可用电梯")`；兜底常量仅用于估计字段为 0 的情形 | 新增夹具：`Elevators` 为空 + 图有电梯连接器 → 返回 `ErrNoPath`；单梯缺失 → 路径绕用另一部或返回无解，不生成含缺失电梯的路径 |
| P3（契约一致性） | G-10 | 从 `Params()` 移除 `cacheTTLSec`（宿主参数），保留 `maxDetourRatio` 等 | `Params()` 快照断言不含 `cacheTTLSec`；宿主表单只从宿主参数表读取 |
| P3（契约一致性） | G-30 | 单站路径输出 `Reasons=[{code:"same_station",...}]`；`ValidatePlan` 校验 `Reasons` 非空、code 白名单、同站必含 `same_station` | 新增夹具：`Waypoints=[S,S]` → 1 段零边且 reason 非空；未知 code → 校验失败；非全同含 `same_station` → 校验失败 |
| P4（可选清理） | G-17 | 删除未使用的 `DenialOneWayConflict` 常量，避免误用 | `grep oneway_conflict` 无代码引用（文档/宿主错误码除外） |

**已闭环项（实现偏差，已在算法分支 `b365558` 修复）**

| 编号 | 修复内容 | 契约侧动作 | 复核证据 |
| --- | --- | --- | --- |
| G-31（ALG-001） | 按 `ServedFloors` 过滤候选电梯 + 夹具 | 4.2 补充 5 固化"插件前置过滤、PH-7 仅兜底" | `ServedFloors` 不含目标层 → 不选该梯；全部不满足 → `ErrNoPath` |
| G-32（ALG-013） | 移除 `maxExpansions`；补 `DenialRetryAfter`；fallback 改用 3.4 公式且仅用 `Meta.Now`；`Budget` 落为子超时 | 4.5 预算语义、4.6 实现常量、5.3 Denial 白名单、第 8 章 fallback 确定性 | `Params()` 不含 `maxExpansions`；fallback 回放一致；`Budget` 截断生效 |

**发布前关闭清单（R1/R2/R3）**

| 编号 | 项 | 关闭条件 | 证据/归属 |
| --- | --- | --- | --- |
| R1 | 管制输出生命周期（P2） | 2.6 OL-1～OL-6 生效；宿主改为同周期消费或深拷贝；`-race` + 生命周期夹具通过 | G-33；宿主 + 算法共同确认 |
| R2 | 零值插件 panic（P3） | 算法分支修复合入；零值调用返回错误且不 panic | G-34；算法分支 |
| R3 | 文档版本错位（发布门禁） | 集成分支 `docs/algorithm-contracts.md` = **v1.5**：含 2.6、PH-10、5 值原因码白名单（无 `no_path`）、G-01～G-34、`Denial.Reason` 白名单 | RG-01；集成分支负责人 |
| RG-01 | 版本校验命令 | `grep -q 'v1.5' docs/algorithm-contracts.md && grep -q '### 2.6 输出生命周期' … && grep -q 'PH-10' … && grep -q 'OL-4' … && grep -q 'Denial.Reason' …` 全部为真；且与共享同名文件 MD5 一致 | 发布流水线 |

**不需要修改的确认项**：其余 30 项的实现口径与本契约一致；其中 G-01/G-02/G-09/G-13/G-14/G-15/G-16/G-18/G-21/G-22/G-26/G-27/G-29/G-31/G-32/G-33 属"文档已明确或实现偏差已修复、代码无需再动"，G-03/G-04/G-05/G-06/G-07/G-08/G-11/G-17/G-19/G-20/G-23/G-24/G-25/G-28 属"实现已按合理口径落地、契约补齐定义"。

---

## 11. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：四类算法接口、输入输出结构、硬/软约束、目标函数、时间预算、降级与校验、参数表、交付与验收口径 |
| v1.1 | 2026-12-17 | 架构师 | 裁定算法侧 28 项缺口（附录 A）：修订 2.2/2.4 输出字段与确定性、3.3/3.4 派单示例与区域压力公式、4.2 图访问器与电梯完整性、4.3.1 跨层表示、4.4 PH-2/4/7、4.5 有效期、4.6 参数归属与绕行口径、5.2/5.3 管制输入与回退语义、5.4 TH-4/TH-9、5.5 批次顺序、5.6 参数分离、6.3 充电字段语义、6.4 CH-1～CH-9、6.5 无桩、6.6 参数；新增需算法侧修改 2 项（G-12、G-10） |
| v1.2 | 2026-12-17 | 架构师 | 裁定算法回归 2 项（G-29/ALG-012、G-30/ALG-011）：7.4 拆为单对象 <1MiB 硬上限与单次累计分配预算（含实测判定）；4.3 新增 `same_station` 原因码与白名单、4.4 新增 PH-10、2.5/7.2 增加原因码校验；9.1/9.2 补内存验收口径 |
| v1.3 | 2026-12-17 | 架构师 | 契约 owner 复核 v1.2 两项裁决：① ALG-012 接受双层口径，累计预算判定通过（实测 8,764,639/5,427,597/2,184,349B，折算 8.36/5.18/2.08MiB）；单对象改为代码审查判据（违反=P1），证据待补故“有条件通过”，补充电批量 ≤4MiB、跨层预算依据与“不豁免 200ms 周期”；② ALG-011 接受，但白名单移除与 PH-8 冲突的 `no_path`、补回 v1.1 已引入的 `detour_over_limit`；`same_station` 按 `(mapId,stationId,floorId)` 判等、宿主短路须产出同等 `PlanOutput`；PH-10 增加零边结构校验 |
| v1.4 | 2026-12-17 | 架构师 | 登记 G-31（ALG-001 电梯 `ServedFloors` 过滤，实现偏差）与 G-32（ALG-013 四项 P4，实现偏差）并固化：4.2 补充 5 增加插件前置过滤义务、4.5 明确 `Budget` 为内部子超时且不得返回局部路径、4.6 禁止实现常量外露、5.3 新增 `Denial.Reason` 白名单（含 `retry_after`）、第 8 章 fallback 统一用 3.4 公式与 `Meta.Now`；两项均已在 `b365558` 修复闭环，契约侧无新增返工 |
| v1.5 | 2026-12-17 | 架构师 | 登记复测遗留 R1/R2/R3：G-33（R1，管制 2 槽复用导致输出跨调用改写）新增 2.6 输出生命周期与所有权（OL-1～OL-6、同周期消费或深拷贝、宿主违反=P1/插件违反=P2、`-race` 与生命周期夹具校验），同步 2.2/5.5/7.1；G-34（R2，零值插件 panic）在 7.3 补零值边界；R3（文档版本错位）登记为发布门禁 RG-01，集成分支须合入本版 v1.5；附录统计更新为 34 项 |
