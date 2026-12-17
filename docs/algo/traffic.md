# 算法 C：交通管制

| 项 | 内容 |
| --- | --- |
| 插件 | `traffic-priority-fifo@1.0.0` |
| 代码 | `internal/algo/plugins/traffic/defaultpolicy` |
| 接口 | `algo.TrafficPlugin.Arbitrate(ctx, *TrafficInput) (*TrafficOutput, error)` |
| 调用方 | `traffic` 模块，每周期一次批量调用 |
| 硬超时 | 10ms（阶段预算 40ms） |
| 目标 | 500 车 / 2000 竞争者 P99 ≤3ms |
| 对应需求 | REQ-SCH-003、REQ-SCH-004、REQ-RES-006、REQ-FLR-005 |

## 1. 职责与边界

**做**：对本周期的全部竞争者裁决授权 / 拒绝 / 让行 / 回退，检测等待环并给出解除建议与受害者；为每个受影响车辆给出中文原因。

**不做**：不修改全局锁表（输出由宿主原子应用）；不规划路径；不改变任务优先级。

**信任宿主**：`Contenders` 是本周所有需要推进的车辆；`Locks` 是当前锁表与租约；`Requested/Held` 已按“站点→边→路口→区域→电梯”排序。

## 2. 接口层

**输入** `TrafficInput`：`Meta`、`Contenders`、`Locks`、`Queues`、`WaitGraph`、`Policy`、`Params`。

**输出** `TrafficOutput`：

- `Grants[]`：车辆 + 锁前缀子集 + 租约 + 理由；
- `Denials[]`：车辆 + 阻塞锁 + 机器原因 + `RetryAfterMs`；
- `Yields/Rollbacks[]`：释放的已持有锁 + 目标位 + 理由；
- `Deadlocks[]`：环成员、策略、受害者、理由；
- `Reasons`：`vehicleID → 中文原因`（进任务时间线）；
- `Meta`：策略名、竞争者数、授权/拒绝/死锁数、老化与租约参数。

`Denial.Reason` 为契约枚举（`resource_busy/priority_lower/deadlock_avoid/capacity_full`）；人类可读原因放 `Reasons` 与 `Grant/Yield/Rollback.Reason`，满足 RES-006 判据 3。

## 3. 策略层

### 3.1 锁表快照

- 复制 `Locks.Owners` 并按 `Meta.Now` 过滤**已过期租约**（`LeaseUntil <= Now` 视为空闲，但插件不删除，只影响本次裁决）；
- 本周期授权在插件本地副本上即时生效（version 内互斥），输出后不保留；
- `LeaseMs` 取 `min(Policy.MaxLeaseMs, Params.maxLeaseMs)`（Policy 缺省 5000）：租约上限只有
  一个事实源，热更新参数大于策略值时按策略值截断，保证输出恒满足 TH-6。

### 3.2 排序与老化

```
有效优先级 = PriorityRank(priority)             // high=2, normal=1, low=0
若 WaitedMs ≥ priorityAgingSec×1000 且 <2 → 提升为 2（防饿死）
排序：有效优先级 desc → WaitedMs desc → DeadlineMs asc（0 视为无穷）→ VehicleID asc
```

老化保证低优先级不会被无限插队（FLR-005 判据 2）；`DeadlineMs` 让接近任务截止的请求优先。

### 3.3 单请求裁决

按排序逐个处理（已被判为死锁受害者的跳过）：

1. **超时回退**：`WaitedMs ≥ maxWaitBeforeRollbackMs` → 输出 `Rollback`（释放全部 `Held`，目标位暂填当前位置），本周期不再授权。
   回退/让行释放的锁进入**本批次已释放集合**，本批次不再授权给任何车辆（TH-9 / G-20）；
   命中该集合的申请输出 `Denial(resource_busy)`，理由标注“本批次已释放，下一周期再申请”。
2. **顺序申请**：按 `Requested` 顺序逐锁检查冲突；遇到第一个冲突即停止，已通过的锁形成`Grant` 前缀。
3. **授权**：只要有前缀（即全部或部分请求）就输出 `Grant`，租约 = `maxLeaseMs`。
4. **拒绝**：对第一个阻塞锁输出 `Denial`，重试间隔 `retryBackoffMs × (3 − 有效优先级)`（高优先级 1×、普通 2×、低 3×）。

冲突规则：

| 锁类型 | 规则 |
| --- | --- |
| station / edge | `exclusive` 与任何持有者冲突；`shared` 仅与 `exclusive` 冲突 |
| junction | `junctionExclusive=true` 时同路口仅 1 车 |
| elevator | 容量取 `Policy.ElevatorCapacity[key]`（缺省 1）；`exclusive` 或有持有者即冲突；`shared` 按容量计数 |
| area | 容量取 `Policy.AreaCapacity[key]`（0=不限）；`exclusive` 排斥一切；`shared` 按容量计数 |

拒绝原因映射：容量超限 → `capacity_full`；持有者有效优先级更高 → `priority_lower`；其余 → `resource_busy`。**不做抢占**（不把已有持有者赶下车），避免授权后立即让行的抖动（软约束 3）。

### 3.4 死锁检测与解除

1. 构造等待图：`WaitGraph` + 由“请求锁的实际持有者”推导的边（每个请求取第一个被他人持有的锁）。
2. Tarjan 求强连通分量，忽略单点；按环内最小车辆 ID 稳定排序。
3. 每个环选一个受害者：

```
有效优先级最低 → 等待时间最短 → 车辆 ID 最大（稳定）
```

4. 策略：`WaitedMs ≥ maxWaitBeforeRollbackMs` → `rollback`（目标位=当前位置），否则 `yield`；同时对该车的阻塞锁输出 `Denial(deadlock_avoid)`。
5. 受害者从本周期仲裁中排除；**本周期不把受害者释放的锁再授权给其他车**，避免“先授权后释放”违反 TH-8（G-20）。宿主应用后，下一周期自然推进。
6. 一个 SCC 一周期只解一个环；宿主每 5 周期兜底检测，保证 60s 内解开（SCH-004 判据 1）。

### 3.5 与容量/区域/电梯的配合

- 电梯授权数 ≤ `ElevatorCapacity`；区域在车数 ≤ `AreaCapacity`（FLR-005 判据 1、ARE-002）；
- `AreaCapacity=0` 表示不限；
- 区域 `shared` 计数包含本周期已授权车辆与锁表现有持有者。

## 4. 数据 / 工具层

| 能力 | 实现 |
| --- | --- |
| 参数 | `priorityAgingSec/maxWaitBeforeRollbackMs/retryBackoffMs` 可由 `Params` 覆盖 `Policy`；`maxLeaseMs` 取 `min(Policy, Params)`；`junctionExclusive` 读 Params 否则读 Policy |
| 优先级 | 预计算 `ranks` 表，避免裁决循环中重复计算老化 |
| 锁计数 | 按锁键内联 `grantSet`（首车内联、多车共享才追加切片），不为每个锁键单独建 map；输出切片预分配 |
| 等待图 | `map[string]map[string]string`，节点排序稳定 |
| 数值 | 租约、重试间隔均为正整数毫秒 |

## 5. 复杂度

| 项 | 复杂度 | 说明 |
| --- | --- | --- |
| 排序 | O(c log c) | c = 竞争者数 |
| 单请求裁决 | O(请求锁数 × 持有者数) | 请求锁通常 ≤5 |
| 等待图 + SCC | O(V+E) | V≤c，E≤c+等待边 |
| 空间 | O(c + 锁数) | 锁表副本、排序切片、SCC 栈 |

基准（v1.3）：2000 竞争者 ≈0.67ms/次，**7 allocs/op、1.06KB/op**（v1.2 为 1.2–1.5ms、1064 allocs/op、
1.23MB/op；v1.1 为 2.9–3.4ms、9150 allocs/op、2.18MB/op）；独立探针 p99 0.70–1.15ms（5 次×300 样本，
目标 ≤3ms，硬超时 10ms）。

分配优化：**2 槽环形工作区**复用输出切片/Reasons 映射/锁定表/索引、锁键整数化（`lockIdx` + 每锁数组替代 map）、
`lockBuf`/`grantRest` 预分配、固定中文理由常量（去掉逐车字符串拼接）、等待图无边界时不分配、
`slices.SortStableFunc` 替代反射排序。单次分配上限见 `TestSingleAllocationBound`（≤375KiB）。

**输出生命周期（契约 v1.5 §2.6 OL-1～OL-6）**：工作区为 2 槽环形复用，满足 OL-2 的
“已返回输出至少在下一次同实例调用开始前不被改写”的一次调用宽限；第 3 次调用会改写第 1 次
返回的 `TrafficOutput`。槽位互斥**只保护调用期间**工作区不被并发改写，**返回后读取不受保护**。
宿主必须在同一调度周期内同步消费输出（OL-3），跨周期/异步保留必须深拷贝（OL-4），
同周期多次调用须先消费完上一次输出（OL-5）。生命周期夹具见
`TestOutputLifecycleGraceOL2`（取 O1 → 再调用 3 次 → 断言宿主深拷贝不变）。

**零值实例（G-34）**：插件必须由 `New()` 构造；`Plugin{}` 调用 `Arbitrate` 返回
`插件未初始化` 错误且不 panic，宿主注册时应校验非零值。

## 6. 边界条件

| 场景 | 行为 |
| --- | --- |
| 无竞争者 / 全部已过期锁 | 空输出、`Meta` 正常，合法 |
| 全部请求冲突 | 全 `Denial`（契约允许），每车均有 `RetryAfterMs` |
| 请求前缀可满足 | 授予前缀，阻塞锁单独 `Denial`，不出现“同车同锁既授权又拒绝” |
| 锁已被同车持有 | 不视为冲突（可重复申请） |
| 租约过期 | 视为空闲，可授权 |
| 电梯/区域容量未配置 | 电梯默认 1；区域默认不限 |
| 环形等待含非竞争者 | 该节点不能作为受害者（无法让行），跳过 |
| 一个 SCC 含多个独立环 | 本周期解一个受害者，后续周期继续 |
| 等待超阈值 | 回退并释放已持有锁 |
| `ctx` 取消 | 返回 `ctx.Err()` |

## 7. 参数（契约 5.6）

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| priorityAgingSec | int | 60 | 10–600 | 是 | 低优先级防饿死老化 |
| maxLeaseMs | int | 5000 | 500–30000 | 是 | 单次授权租约上限 |
| junctionExclusive | bool | true | — | 是 | 路口互斥 |
| oneWayEnforced | bool | true | — | 是 | 单向强制（插件无拓扑，宿主执行，见 G-17） |
| maxWaitBeforeRollbackMs | int | 60000 | 10000–180000 | 是 | 超时回退 |
| deadlockCheckCycles | int | 5 | 1–20 | 是 | 宿主兜底检测频率 |
| retryBackoffMs | int | 300 | 100–5000 | 是 | 拒绝重试基数 |
| elevatorCapacity.<id> | int | 1 | 1–10 | 是 | 由 `TrafficPolicy` 传入（ParamSpec 无法表达，G-19） |
| areaCapacity.<id> | int | 0 | 0–500 | 是 | 0=不限，由 `TrafficPolicy` 传入 |

调参建议：车间距小的现场降低 `maxLeaseMs`，加快释放；死锁频发时降低 `priorityAgingSec` 让低优先级更早提升；高优先级任务时限紧时缩短 `retryBackoffMs`。

## 8. 失败与降级

- 超时/panic/非法输出 → 宿主默认策略“优先级 + FIFO + 60s 回退”，本周期保守不授权（契约 5.5）；
- 插件不输出任何死锁结果时，宿主仍每 5 周期兜底检测，避免永久死锁；
- 输出保证 TH-1、TH-2、TH-3、TH-5、TH-6、TH-7、TH-8 可校验通过；TH-4 是宿主不变量（构造请求前过滤、应用授权前复核），插件不产出 `oneway_conflict`（v1.1 裁定 G-17，常量已删除）。

## 9. 测试与基准

夹具：4 车环形等待（含让行与环记录）、对向单车道（优先级裁决）、路口四向、电梯容量 1、区域满、老化提升、超时回退、过期租约不阻塞；每个输出都通过 `algo.ValidateTraffic`，并额外断言“同一互斥锁不重复授权”。

## 10. 相关契约缺口

G-17（TH-4 宿主不变量，v1.1 已裁定并删除 `oneway_conflict` 常量）、G-18（回退/让行目标位，v1.1 已补语义）、G-19（按 id 的容量参数）、G-20（TH-9 批次顺序，v1.1 已裁定）、G-21/G-22（v1.1 已补语义）。其余项接受实现口径，详见 [README 第 5 节](README.md#5-契约缺口与冲突不擅自修改契约)。
