# 算法 D：充电策略

| 项 | 内容 |
| --- | --- |
| 插件 | `charge-threshold@1.0.0` |
| 代码 | `internal/algo/plugins/charge/threshold` |
| 接口 | `algo.ChargingPolicyPlugin.Decide(ctx, *ChargingInput) (*ChargingOutput, error)` |
| 调用方 | `charge` 模块：电量更新、任务完成、每 5s 扫描 |
| 硬超时 | 20ms/车；批量扫描 50ms（≤50 车/批） |
| 目标 | P99 ≤3ms |
| 对应需求 | REQ-CHG-001、REQ-CHG-002、REQ-RES-003 |

## 1. 职责与边界

**做**：对单车给出 `charge_now / queue / wait / keep_working / interrupt` 之一，选择充电桩与目标电量，给出优先级与中文理由。

**不做**：不直接占用桩（宿主经资源内核预约）；不做在途低电量处置（CHG-006，v1.1）；不改任务状态。

## 2. 接口层

**输入** `ChargingInput`：`Vehicle`（状态/电量/当前任务/是否充电/当前桩/是否可中断）、`Thresholds`（force/opportunity/safe/target，宿主按车型解析）、`Chargers`、`Policy`（无桩行为、机会充电开关、可中断、排队上限、类型偏好、到桩预留）、`Context`（本车待执行任务、区域待执行、全局空闲车）、`Params`。

**输出** `ChargingOutput`：

- `Action`：5 种枚举；
- `ChargerID`：`charge_now/queue` 必填且必须存在；`interrupt` 携带当前桩；
- `TargetSOC`：充电动作时 ∈ (当前电量, 100]；
- `Interruptible`：强制充电为 `false`，机会充电按策略；
- `Priority`：见 3.4；
- `Reason`、`ValidUntil`（`Meta.Now + 30s`）、`Meta`（阈值、电量、桩数）。

## 3. 策略层

### 3.1 决策树

```
if Vehicle.Charging:
    if Battery >= Target            → wait（宿主结束会话）
    elif Interruptible && AllowInterrupt && Battery > Safe && PendingTasksForVehicle > 0
                                    → interrupt（机会充电被任务打断）
    else                            → charge_now（继续充，同一桩）

elif CurrentTask != nil:
    if Battery > Force              → keep_working
    elif 存在可达可用桩              → charge_now（不可中断）
    else                            → NoChargerBehavior

else（空闲）:
    if Battery <= Force             → charge_now（不可中断，即使桩忙也先占位）
    elif OpportunityEnabled && Battery < Opportunity:
        最优桩空闲                 → charge_now（可中断，随 AllowInterrupt）
        最优桩可排队               → queue（**恒为可中断**：尚未开始充电，CH-3）
        否则                       → NoChargerBehavior
    else                            → keep_working
```

三段阈值含义：`Force`（默认 20）强制充电、`Opportunity`（默认 60）机会充电、`Safe`（默认 15）任务中安全线；`Target`（默认 95）目标电量。任务中来任务时，只要电量高于 `Force` 就继续执行（CHG-001 判据 2）。

### 3.2 到桩可达性（CH-6）

```
到达电量 = 当前电量 − EtaFromVehicleSec × batteryDrainPerSec
到达电量 ≥ ReserveBattery 才可选该桩
```

`batteryDrainPerSec` 是契约未定义消耗模型时补充的参数（默认 0.01 %/s ≈ 0.6 %/min），见 G-25。`EtaFromVehicleSec<=0` 视为宿主未知，按可达处理。

### 3.3 桩选择评分

过滤 `fault/offline/disabled` 与不可达桩后：

```
score = -EtaFromVehicleSec
        - 30 × QueueLen
        + 0.5 × PowerKW
        + 100（ChargeType 匹配 PreferType）
        + 50 （State=idle 且 QueueLen=0）
```

排序：`score` 降序 → `ResourceID` 升序（稳定）。含义：就近优先、队列惩罚、快充偏好、空闲桩加成，避免全部车挤向同一桩（软约束 3）。

- 「空闲」= `State=idle && QueueLen=0`；
- 「可排队」= 空闲或 `QueueLen < MaxQueueLen`（`maxQueueLen=0` 表示不排队）；
- 强制充电时不看空闲/排队，直接返回最优可达桩的 `charge_now`（满足 CH-4）。

### 3.4 优先级映射

| 场景 | Priority |
| --- | --- |
| 强制充电（≤Force） | 100 |
| 机会充电中断（interrupt） | 90 |
| 机会充电立即充 | 80 |
| 机会充电排队 | 60 |
| 无桩等待/待命 | 50 |
| 继续执行/电量充足 | 0 |

契约只规定“数值越大越优先”（G-27），上表为本实现口径，可按现场调整。

### 3.5 无桩行为（REQ-CHG-002 判据 2）

| `NoChargerBehavior` | 输出 | 说明 |
| --- | --- | --- |
| `queue` | `wait` | CH-2 要求 queue 必须有 `ChargerID`，完全无可用桩时无法满足 → 原地等待，理由说明 |
| `standby` | `wait` | 理由提示宿主选待命位（输入无待命位字段） |
| `keep_working` | `keep_working` | 继续接任务 |

有可用桩但全部超出排队上限时同样走上述兜底。

## 4. 数据 / 工具层

| 能力 | 实现 |
| --- | --- |
| 参数 | `forceThreshold/opportunityThreshold/safeThreshold/targetSOC/reserveBattery/noChargerBehavior/preferType/allowInterruptOpportunity/maxQueueLen/batteryDrainPerSec` |
| 阈值兜底 | `Thresholds` 为 0 时取默认 20/60/15/95；`Policy` 为空取 queue/true/true/3/any/5 |
| 电量归一 | 所有比较用整数百分比；到达电量为浮点，仅用于可达判断 |
| 确定性 | 无随机、无时间读取（`ValidUntil` 由 `Meta.Now` 推导） |
| 并发 | 无状态，可并发调用 |

## 5. 复杂度

O(m log m)，m = 车可用桩数（≤50）；空间 O(m)。50 桩实测 ≈0.01ms/次。

## 6. 边界条件

| 场景 | 行为 |
| --- | --- |
| 电量 ≤ Force 且存在可达桩 | 必须 `charge_now`，`Interruptible=false` |
| 电量 ≤ Force 且无桩/桩全故障/全不可达 | 按 `NoChargerBehavior`，理由写明原因（CH-4 与 CH-2 冲突，见 G-23） |
| 电量 ≥ Opportunity 且空闲 | `keep_working` |
| 正在充电且 ≥ Target | `wait`，等宿主结束会话（G-28） |
| 正在充电且低于 Target | `charge_now` 继续充，携带当前桩 |
| 机会充电中且有任务到来 | 电量 > Safe 且可中断 → `interrupt` |
| 强制充电中（不可中断） | 不中断，继续 `charge_now` |
| 桩故障 | 跳过该桩；全故障按无桩行为 |
| 到桩电量不足 | 跳过该桩；无可达桩按无桩行为 |
| 目标电量 ≤ 当前电量 | 不输出充电动作 |
| `ChargerID` 在 `Chargers` 中不存在 | 视为无桩，重新选择 |
| `ctx` 取消 | 返回 `ctx.Err()` |

## 7. 参数（契约 6.6）

| Key | 类型 | 默认 | 范围 | 热生效 | 说明 |
| --- | --- | --- | --- | --- | --- |
| forceThreshold | int | 20 | 5–50 | 是 | 强制充电阈值（按车型由宿主解析） |
| opportunityThreshold | int | 60 | 30–90 | 是 | 机会充电阈值 |
| safeThreshold | int | 15 | 5–40 | 是 | 安全线 |
| targetSOC | int | 95 | 50–100 | 是 | 目标电量 |
| reserveBattery | int | 5 | 0–20 | 是 | 到桩余量 |
| noChargerBehavior | enum | queue | queue/standby/keep_working | 是 | 无桩策略 |
| preferType | enum | any | fast/slow/any | 是 | 桩类型偏好 |
| allowInterruptOpportunity | bool | true | — | 是 | 机会充电可中断 |
| maxQueueLen | int | 3 | 0–20 | 是 | 排队上限，0=不排队 |
| batteryDrainPerSec | float | 0.01 | 0–1 | 是 | 实现补充：到桩耗电估算 |

调参建议：换电/充电紧张时提高 `forceThreshold` 与 `reserveBattery`；夜间谷时用 `preferType=slow`；任务高峰把 `allowInterruptOpportunity=true`、`opportunityThreshold` 适当降低，减少“充到一半被叫走”的浪费。

## 8. 失败与降级

超时/panic/非法输出/未注册/名称不匹配 → 宿主先记录降级事件，再用默认三段阈值策略
（≤force 最近可达桩 charge_now；空闲低于 opportunity 排队/等待；否则继续），fallback 输出同样过
`ValidateCharging`，非法则本周期不决策。插件输出均通过 `algo.ValidateCharging`
（CH-1～CH-6 + CH-8；CH-7 跨车由宿主 `resource_occupancy` 唯一约束保证）。

CH-3 口径：`interruptible=false` 只允许 `charge_now`；`queue`/`wait`/`keep_working`/`interrupt`
一律 `interruptible=true`。`AllowInterrupt=false` 只影响“充电中是否允许被任务打断”，不影响排队态。
CH-8：`Charging=true && Battery >= Target` 必须返回 `wait`，由宿主结束会话。

## 9. 测试与基准

夹具：强制充电、机会充电、桩忙排队、**AllowInterrupt=false 排队仍可中断**、任务到来中断、无桩三策略、
桩故障跳过、低电量不可达、继续充电、达标收尾、任务中继续执行、任务中强制充电、快充偏好、电量充足，
以及 `ValidateCharging` 的 CH-3/CH-8 反例；每个插件输出通过 `algo.ValidateCharging`。

> 充电插件接口是**单车**决策（契约 6.2），v1.0 无批量入口；宿主 50ms 批量窗口由 `charge` 模块
> 逐车循环调用实现，插件侧无需批处理（ALG-013 说明项）。

## 10. 相关契约缺口

G-23（CH-4 与 CH-2 冲突）、G-24（queue 必须有桩）、G-25（无耗电模型）、G-26（interrupt 字段）、G-27（Priority 无区间）、G-28（达标无充电动作）。详见 [README 第 5 节](README.md#5-契约缺口与冲突不擅自修改契约)。
