# 中力 RCS 调度系统 v1.0 需求落位与追溯

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-TRC-001 |
| 版本 | v1.0（方案稿，待评审确认） |
| 日期 | 2026-12-17 |
| 追溯基准 | RCS-SCOPE-001 第 3 章：v1.0 锁定 116 条（72 P0 + 44 P1） |
| 配套文档 | [系统架构](architecture.md) ｜ [接口契约](api-contract.md) ｜ [数据模型](data-model.md) ｜ [算法契约](algorithm-contracts.md) |
| 用途 | 证明架构对 116 条**逐条**有承载位置；研发排期、测试用例、验收清单均以此为索引 |

**阅读方式**："承载模块"给出主责模块（辅责在括号）；"接口/契约"给出对外或模块间入口；"数据与机制"给出落库位置或架构机制；"支撑要点"给出满足判据的结构性理由。

模块代号见 [architecture.md](architecture.md) 6.1：`space` `mapdoc` `scn` `are` `fleet` `vgw` `task` `dispatch` `plan` `traffic` `res` `elev` `charge` `extgw` `realtime` `alarm` `cfg` `iam` `obs` `algo`。

---

## 1. SYS 系统总体（6 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-SYS-001 统一资源调度内核 | `res`（`dispatch`/`elev`） | `ResourceDriver` 统一接口（gRPC） | `resource`、`resource_occupancy`（部分唯一索引） | 五类资源同一状态/预约/占用/释放语义；新增资源仅实现接口；冲突由数据库唯一约束在调度阶段拦截 |
| REQ-SYS-002 统一空间模型 | `space` | 库内寻址 API；`StationRef{map,floor,area,station}` | `map_floor`/`map_area`/`map_station`/`map_edge`/`map_location` | 唯一寻址四元组贯穿任务、路径、前端；跨层跨区由模型推导，无硬编码 |
| REQ-SYS-003 服务分层与无状态扩展 | 全部进程（`platform`） | gRPC + Redis Stream + 共享 Redis | 无业务表；Redis 会话/限流/幂等/缓存键 | API/接入/推送无状态可扩容；调度按地图分片单写者；层间只经契约通信 |
| REQ-SYS-004 前后端契约先行 | `extgw`/`api`/前端 | OpenAPI 3 + Proto + `oasdiff breaking` | `contracts/*`；无表 | 前端类型由契约生成；破坏性变更 CI 拦截；变更记录在 `contracts/CHANGELOG.md` |
| REQ-SYS-005 统一时间与状态出口 | `task`（`extgw`/`realtime`） | `TaskService.ApplyStage`（唯一写入口）+ 协议查询 + WS | `task`、`task_event`；`cache:task` 3s | 单写者 + 乐观锁；查询与反馈同源 `status_seq`；清 Redis 回源 PG |
| REQ-SYS-006 配置化与热生效 | `cfg` | `/api/v1/config`；配置广播 | `config_item`、`config_change_log`；`cache:config` TTL 30s | 校验（类型/越界）拒绝并定位字段；≤30s 生效；变更留痕 |

## 2. MAP 多地图（10 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-MAP-001 地图数据模型 | `space`/`mapdoc` | `/api/v1/maps/{id}/graph` | `map_station/edge/area/floor/location` + `map_version.snapshot` | 双向主干道/单向支线/禁行/限速可表达；库位唯一绑站点；JSON 无损导入导出 |
| REQ-MAP-002 多地图并存 | `mapdoc`（`fleet`） | `/api/v1/maps` | `map`、`vehicle.map_id`、`task.map_id` | ≥5 图；`map+station` 唯一；跨图任务在 `extgw` 前置拒绝并给原因 |
| REQ-MAP-003 版本管理与发布 | `mapdoc` | `/publish`、`/rollback`、`/versions` | `map_version`（不可变快照、`version_no` 唯一、`published_by`） | 发布即快照；回滚切 `current_version_id`；阻断问题禁发；发布记录可查 |
| REQ-MAP-004 可视化地图编辑器 | 前端（`mapdoc`） | `PUT /maps/{id}/graph` 增量 diff + 乐观锁 | 草稿规范化表；前端撤销栈 | 界面完成主干→分支→站点→库位；≥20 步撤销；批量 100 站点单请求 ≤2s |
| REQ-MAP-005 主干与分支区分 | `plan`（`mapdoc`） | `PlanWeights.roadClass`；`/maps/{id}/stats` | `map_edge.road_class`、`cost_weight` | 规划按等级加权优先主干；绕行代价上限可配；统计分主干/分支里程与站点 |
| REQ-MAP-006 地图静态校验 | `mapdoc` | `POST /maps/{id}/validate` | `map_version.validation`（blocking/warnings） | 八类阻断规则（孤立/不可达/重复坐标/重合边/库位未绑/电梯厅未绑/边界交叉/单向不连通）；结果分级可定位；10k 站点 ≤10s |
| REQ-MAP-007 导入导出 | `mapdoc` | `/export`、`/import` | `map_version.snapshot` + `snapshot_sha256` | 导出再导入等价（哈希校验）；底图对齐；非法文件整体拒绝，不留半成品 |
| REQ-MAP-008 点位映射 | `mapdoc`（`extgw`） | `/maps/{id}/point-mappings`；下发时解析 | `map_point_mapping`（`map+client+ext_code` 唯一） | 缺失/重复给明确错误码并指出编码；批量 5000 条 ≤10s 并输出明细 |
| REQ-MAP-009 在线地图变更处置 | `mapdoc`+`dispatch`+`traffic` | `map.published` 事件；发布接口返回受影响清单 | `map_version`、`task.fail_reason`、`replan_event` | 发布后 ≤3s 受影响车待命/重规划；引用被删站点任务置 failed 并给原因 |
| REQ-MAP-011 车型通行能力绑定 | `plan`/`mapdoc` | `EdgeView.AllowedTypes/SpeedByType` | `map_edge.allowed_vehicle_types`、`speed_by_type` | 规划过滤不可通行边；按车型限速影响 ETA；改后新任务立即生效 |

## 3. FLR 跨楼层（7 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-FLR-001 电梯资源建模 | `elev`+`res` | `/api/v1/elevators` | `elevator`（`served_floors`、门态、方向、通信态）、`resource(type=elevator)` | 支持跳层电梯；状态 ≤1s 经 WS 反映；停用后规划不选 |
| REQ-FLR-002 电梯调度全流程 | `elev` | `ElevatorService`（call/enter/select/exit） | `elevator_trip.phase`（七阶段）+ `phase_times` | 七阶段全部有时间戳；失败挂起并告警；不无限等待（阶段超时可配） |
| REQ-FLR-003 跨楼层路径规划 | `plan` | `PlanInput.Elevators`/`ConnectorView` → `PlanSegment`+`ElevatorChoice` | `replan_event`、`plugin_decision_log` | 多梯可选时按综合代价择优并给原因；全不可用返回 `ErrNoPath` 并等待；途经点与跨层组合正确 |
| REQ-FLR-004 电梯异常处置 | `elev`（`alarm`） | 挂起/改派接口 + 告警 | `elevator_trip.status/fail_reason`、`alarm` | 离线/超时/超载触发挂起告警；改派后从未完成阶段继续；阈值按梯配置可查 |
| REQ-FLR-005 容量与排队 | `traffic`+`elev` | `TrafficPolicy.elevatorCapacity`、`elevator` 轿厢锁 | `elevator_trip` 活跃行程、`lock:...:elevator` | 容量 1 不双车进梯；优先级 + 60s 老化防饿死；反向请求不死锁（回退兜底） |
| REQ-FLR-006 楼层可视化 | `realtime`+前端 | WS `floorIds` 过滤；`vehicle.position`/`elevator.state` | `cache:vehicle`、`rt:stream` | 楼层切换 ≤500ms（快照分片 + Canvas）；车辆不串层（floorId 必带）；跨层任务显示阶段/下一层 |
| REQ-FLR-007 人工介入 | `api`+`elev` | `/elevators/{id}/manual`、`/tasks/{id}/manual-finish` | `audit_log`、`task_event(source=manual)` | 强制完成/呼叫/放行可推进状态；二次确认 + RBAC；介入进时间线与审计 |

## 4. ARE 多区域（5 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-ARE-001 区域层级与边界 | `mapdoc`/`space` | `/api/v1/areas` | `map_area`（`parent_area_id`、`boundary` Polygon） | 站点唯一归属；边界变更同步统计；重叠/自相交在校验中报错 |
| REQ-ARE-002 容量与准入 | `dispatch`（`are`） | `DispatchInput.AreaLoadView`；`task.wait_reason` | `map_area.capacity`、`lock:...:area` 计数 | 满时排队显示"等待区域容量"不失败；驶出后 ≤5s 准入（计数 + 周期重试）；改容量不驱逐在区车辆 |
| REQ-ARE-003 跨区域任务 | `plan`+`dispatch` | `PlanInput.Waypoints` 跨区；`task` 统计字段 | `task.map_id`、动作站点 area | 交接点无死锁（路口互斥 + 优先级）；目标区满时源区等待位排队且不占目标容量 |
| REQ-ARE-004 区域状态控制 | `are`（`mapdoc`） | `/areas/{id}/state`、`/areas/{id}/vehicles` | `map_area.state` 五态、`area.state` 事件 | 封锁 ≤3s 生效（配置广播 + 规划禁用）；清场进度可见；变更留操作人/原因/时间 |
| REQ-ARE-005 区域级权限 | `iam`+`api`+`realtime` | JWT + `area_acl` 过滤；WS 订阅裁剪 | `area_acl` | 列表/地图/接口/推送四处均过滤；越权拒绝并提示；授权 ≤1min 生效（缓存 30s） |

## 5. SCN 多场景（4 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-SCN-001 场景配置与隔离 | `scn` | `/api/v1/scenes` | `scene`（地图/区域/车型/策略/外部系统绑定） | ≥3 场景并行；任务带 `scene_id` 不串场景；策略按场景取值；停用后不接新任务 |
| REQ-SCN-002 任务类型支持 | `task`（`vgw`） | 协议 `/task`；`task_action.type` 9 类 | `task_action`、`task.ext_payload`（透传留痕） | `load`/`unload` 直接执行；其余 7 类受理透传，车端不支持返回明确拒绝，不建假任务 |
| REQ-SCN-003 多动作任务 | `task` | `/api/v1/tasks/{id}` 的 `actions[]` | `task_action`（seq 顺序、独立状态与时间） | 动作按序执行且独立校验库位/层数；中途失败最终 failed（或按策略继续并标记） |
| REQ-SCN-007 典型场景端到端 | 全链路（`rcs-sim`） | 三类用例集 + 压测/演练记录 | 运行记录、压测报告 | 三类场景并行互不阻塞；连续 ≥2h 无悬挂/泄漏；指标可分别统计 |

## 6. VEH 多车型与接入（9 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-VEH-001 车型能力模型 | `fleet` | `/api/v1/vehicle-types` | `vehicle_type`（尺寸/载重/速度/动作/可通行地图） | ≥3 车型可配；参数参与匹配与 ETA；不可执行动作下发即拒并说明 |
| REQ-VEH-002 VDA5050 统一接入 | `vgw` | MQTT 主题 + `FleetService` | `vehicle_session`、`vehicle_order` | 连接/断连/重连可观测；订单确认与失败处理；重连恢复未完成订单；错误码映射告警 |
| REQ-VEH-003 协议适配层 | `vgw` | `VehicleAdapter` 插件接口 | `vehicle.protocol`、`protocol_meta` | 新增私有协议仅加插件与配置；插件异常隔离；提供一种私有协议样例 |
| REQ-VEH-004 车型-任务匹配 | `dispatch` | 协议 `MachineType`/`VehicleId`/`Token` | `task.machine_type/requested_vehicle_code/token` | 硬约束过滤在宿主；无候选排队并给原因；指定车辆不可用不静默改派 |
| REQ-VEH-005 车辆生命周期 | `fleet` | 心跳 + `/vehicles` | `vehicle.status`、`last_heartbeat_at`、`vehicle_state_history` | 心跳超时 ≤3s 置 offline；离线释放占用；恢复可续跑或重派 |
| REQ-VEH-006 状态映射 | `fleet` | `/vehicles/{id}/state-mapping` | `vehicle_type.state_map` | 私有状态收敛为 7 种；过渡态归 transition；映射可配可查 |
| REQ-VEH-007 控制指令 | `fleet` | `/vehicles/{id}/control` + WS 三态 | `vehicle_command`（issued/acked/failed/timeout） | 指令三态可见；超时可配并重试；与派单冲突时挂起任务并解释 |
| REQ-VEH-009 指定车辆与令牌 | `dispatch` | 协议可选字段组合 | `task.requested_vehicle_code/machine_type/token` | 三种限定可组合；无候选记录"无满足条件车辆"；`modify_token` 后按新令牌匹配 |
| REQ-VEH-010 大规模接入 | `vgw`+`dispatch` | 压测（模拟器） | `vehicle_session`、分片 `sched_shard` | 500 车 5 分钟接入限速；分片消费；单车上报洪峰不影响他车 |

## 7. RES 统一资源（9 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-RES-001 资源抽象与统一接口 | `res` | `ResourceDriver`（状态/预约/占用/释放/故障/复位） | `resource`、`resource_occupancy` | 五类资源同一语义与日志；接口带超时；插件可扩展不改内核 |
| REQ-RES-002 自动门 | `res` | `ResourceDriver`（开门请求/确认/超时） | `resource(type=door)` + 占用 | 开门耗时与超时可配；故障不强行通过；多车按序不互阻 |
| REQ-RES-003 充电桩 | `res`+`charge` | `/resources`；充电会话 | `resource(type=charger)`、`charging_session` | 桩状态与现场一致；占用期不分配；充满自动释放；故障挂起告警 |
| REQ-RES-004 滚筒线 | `res` | `ResourceDriver` 五信号 | `resource(type=conveyor)` + 占用 | 每个信号有成功/失败/超时；无响应挂起告警；状态实时可见 |
| REQ-RES-005 电梯资源 | `res`+`elev` | 统一资源接口 + `/elevators` | `resource(type=elevator)`、`elevator_trip` | 与其他资源同一日志/监控；长时间占用被检测告警 |
| REQ-RES-006 预约与死锁避免 | `res`+`traffic` | `TrafficPlugin` + 预约超时回滚 | `resource_occupancy.lease_expires_at`、`deadlock_event` | 按序申请 + 全局超时 + 逆序回滚；两车两资源 60s 解开；让行记时间线 |
| REQ-RES-007 动态分配与释放 | `res` | 释放接口 + 巡检 | `resource_occupancy.released_at`、`compensation_task` | 四类场景均释放；超阈值标记告警；占用明细可查；缓存与库一致、无幽灵占用 |
| REQ-RES-008 资源监控 | `api`+`realtime` | `/resources` + WS | `resource_state_history`（30 天） | 按类型/楼层/区域/状态筛选；历史可追溯；异常高亮 |
| REQ-RES-009 库位资源状态 | `res`+`mapdoc` | `/api/v1/locations`；EXT-008 | `map_location.status/version` | 取货后 free、放货后 occupied；锁定不分配；变更可查有记录 |

## 8. SCH 调度与交通管制（9 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-SCH-001 优先级调度 | `dispatch`+`task` | 协议 `/priority`；`task.priority` | `task(priority, created_at)` 索引 | 高优先级先获车与路权；`none` 不分派但仍 wait；非 wait 调整被拒并给原因 |
| REQ-SCH-002 全局路径规划 | `plan` | `PathPlannerPlugin.Plan` | 路径缓存（LRU 5 万）、`replan_event` | 权重可配且可解释；10k 站点跨 3 层 P99 ≤300ms；不可达给三类明确原因 |
| REQ-SCH-003 交通管制 | `traffic` | `TrafficPlugin.Arbitrate` | `traffic_lock_event`；WS 可视化 | 点/段/区/路口互斥；对向让行；规则在地图/区域配置；占用可视化 |
| REQ-SCH-004 死锁检测解除 | `traffic` | 环检测 + 插件解除建议 | `deadlock_event`（参与车/策略/耗时） | 4 车环 60s 内解开；不让高优先级无限推迟；解除可查 |
| REQ-SCH-005 派单策略 | `dispatch` | `DispatchPlugin.Decide` | `dispatch_log`（候选与评分） | 策略结果可复核；无车时排队原因对内外可见；在线切换不影响在途 |
| REQ-SCH-006 动态重规划 | `plan`+`traffic` | `PlanInput.Reason=replan` | `replan_event`、`task_action` 已完成标记 | 封锁后 ≤5s 新路径；不重复取放；无解挂起告警不空转 |
| REQ-SCH-007 任务状态机 | `task` | `TaskService.ApplyStage` | `task.status/status_seq`、`task_event` | 8 状态迁移表；非法流转拒绝并记日志；终态不可变；每次带时间与来源 |
| REQ-SCH-008 幂等与去重 | `task`+`extgw` | `UNIQUE(client_id, ext_task_id)` + Redis | `task` 唯一约束、`idempotency_record` | 同 ClientId 同 ID 10 次仅 1 任务；不同 ClientId 互不影响；重复响应一致；清 Redis 仍不重复 |
| REQ-SCH-009 队列与并发 | `task`+`dispatch` | 单车队列上限（配置） | `task.status=wait` + 车辆队列计数 | 达上限不再分派；排队不预占资源；车辆故障队列任务重派或失败不悬挂 |

## 9. CHG 智能充电（2 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-CHG-001 电量与充电策略 | `charge` | `ChargingPolicyPlugin.Decide` | `charging_session`、`vehicle_type.charge_policy` | 三段阈值（强制/机会/目标）；强制时不接新任务；机会仅空闲且可中断；按车型配置 ≤30s 生效 |
| REQ-CHG-002 桩分配与排队 | `charge`+`res` | 桩分配 + 占用预约 | `charging_session`、`resource_occupancy` 唯一索引 | 一桩一车（DB 互斥）；无桩按 queue/standby/keep_working；分配记录（车/桩/起止/电量）可查 |

## 10. ALG 算法插件化（2 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-ALG-001 插件接口 | `algo` | 4 类 Go 接口（派单/规划/管制/充电）+ `/algorithms` | `algo_plugin`、`plugin_decision_log` | 四类可替换且行为随之变化；输入输出契约与超时明确；参数界面配置生效 |
| REQ-ALG-003 隔离与降级 | `algo` | panic recover + context 超时 + 输出校验 | `plugin_degrade_event` | 注入 panic 调度继续；降级告警含插件/场景/时间/原因；非法路径被拦截并视为失败 |

## 11. NET 网络监控（5 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-NET-001 连接监控 | `alarm`+`vgw` | `/api/v1/alarms` + 心跳 | `vehicle.last_heartbeat_at`、`vehicle_session`、`alarm` | 任一设备离线 ≤10s 告警；按类型/楼层/区域筛选并显示最后心跳；离线任务挂起或改派 |
| REQ-NET-002 网络质量指标 | `alarm`+`obs` | 设备详情指标 | `device_heartbeat_stat`（5min 桶，30 天） | 近 24h 延迟/重连趋势；持续升高触发预警；指标保留 ≥30 天 |
| REQ-NET-003 预警规则与分级 | `alarm` | `/api/v1/alarm-rules` | `alarm_rule`（指标/阈值/时长/等级/抑制） | 规则可配立即生效；抑制窗口内不重复；分级体现在渠道与颜色 |
| REQ-NET-004 通知渠道 | `alarm`+`worker` | 渠道配置 + `/alarms/{id}` | `notify_channel`、`notify_record` | Webhook 地址/重试/超时可配；失败可见可重发；严重告警页面显著提示 |
| REQ-NET-005 告警生命周期 | `alarm` | `/alarms/{id}/ack`、`/alarms/{id}/close` | `alarm`、`alarm_event` | 产生/确认/处理/关闭全程留人时间；屏蔽到期自动失效；升级通知到更高层级 |

## 12. EXT 外部对接（15 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-EXT-001 接口总体规范 | `extgw` | 统一信封 `ReqId/ClientId/ReqTime/Data` | `ext_message_log` | 全 POST+JSON、大驼峰（显式 tag）；统一响应；校验失败非 500；两种 `ReqTime` 兼容、输出 ISO 8601 |
| REQ-EXT-002 发布任务 | `extgw`+`task` | `POST /ep/rcs/v2.0/task` | `task`、`task_action`、`task.ext_payload` | 九必填项校验；动作顺序执行；层/站点/映射非法整体拒绝；可选字段空自动派车；车端参数透传留痕；复合幂等 |
| REQ-EXT-003 取消任务 | `extgw`+`task` | `POST /task/cancel` | `task_event`、占用释放 | 仅 wait 可取消；非 wait 说明状态与原因；不存在明确错误码；取消后无残留占用 |
| REQ-EXT-005 调整优先级 | `extgw`+`task` | `POST /task/priority` | `task_event`（前后值） | 调整后队列重排可观测；`none` 不分派仍 wait；非 wait 拒绝并说明 |
| REQ-EXT-006 状态查询 | `extgw` | `POST /task/status` | `task` + `cache:task` 3s | 与状态机一致；未分派 VehicleId 合法为空；不存在返回失败；P99 ≤300ms@500 车 |
| REQ-EXT-007 状态反馈 | `extgw`+`worker` | RCS → `/external/v2.0/task/status` | `ext_callback`（`UNIQUE(task_id,status_seq)`） | 每次变化一次；终态必有且仅一次成功；失败退避重试；`IsSuccess=false` 视为失败；ReqId 唯一 |
| REQ-EXT-008 资源控制 | `extgw`+`res` | RCS → `/external/v2.0/resource/ctrl` | `map_location`、`ext_message_log` | 四动作语义正确；非法 ResType/Action 不下发；外部失败告警；ResId 按 C-02 转换 |
| REQ-EXT-010 字典与枚举一致 | `dict`+`extgw` | `/api/v1/dict/enums` | 代码常量单一出处（`internal/dict`） | 8/9/4/7/2 枚举唯一出处；查询、反馈、界面一致；内部状态不外泄 |
| REQ-EXT-011 接口可靠性 | `extgw`+`worker` | outbox + 重试 + 补偿 | `outbox_event`、`ext_callback`、`compensation_task` | 超时/重试可配；外部不可用不阻塞调度（异步）；乱序不倒退；对账；重启从 PG 续跑 |
| REQ-EXT-012 多外部系统并存 | `extgw` | `client_id` 隔离 | `ext_client`、`task.client_id` | 反馈只回来源；未注册拒绝并记录；单系统故障不影响其他 |
| REQ-EXT-013 联调工具 | `extgw`+前端 | `/ext/messages`、`/mock/scenario`、`/replay` | `ext_message_log`（脱敏） | 请求/响应原文与耗时可查；Mock 四场景；重放复现幂等 |
| REQ-EXT-014 安全与鉴权 | `extgw`+`iam` | 白名单 + HMAC + TLS | `ext_client`（`secret_hash`、`secret_version`） | 白名单外拒绝；签名错误无副作用；密钥轮换并存窗口；配置改动有审计 |
| REQ-EXT-015 编码映射与校验 | `mapdoc`+`extgw` | `/point-mappings`；下发解析 | `map_point_mapping` 唯一约束 | 一编码一点位；未映射指出具体编码；变更新任务生效、历史保留原编码 |
| REQ-EXT-017 报文校验与错误码 | `extgw` | 错误码表（Int8，1–8 + 预留） | 代码常量 + `contracts/CHANGELOG.md` | 七类错误稳定码；Message 不含堆栈；新增须登记 |
| REQ-EXT-018 一致性与对账 | `extgw`+`worker` | `/ext/reconcile` | `ext_reconcile`、`ext_callback` | 外部长期不可用恢复后终态各送达一次；周期可配；差异清单 + 补发；ReqId+任务 ID 幂等 |

## 13. UI 前端与交互（10 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-UI-001 全局框架与导航 | 前端（`api`） | `/overview`、`/dict/enums`；WS hello | 前端 store（现场/地图/场景/楼层） | 选择器变更 ≤1s 刷新；无跨图/跨场景串显；断线顶部提示；导航按权限显隐 |
| REQ-UI-002 实时监控视图 | 前端（`realtime`） | WS `vehicle.position/status`；图层开关 | `rt:stream`、Canvas 渲染 | 500 车 ≥25fps；位置延迟 ≤1s；图层关闭不占渲染；详情抽屉不离开视图 |
| REQ-UI-003 任务中心 | 前端（`api`） | `/tasks`、`/tasks/{id}`、`/tasks/export` | `task` 索引、`task_event` | 倒序默认；10 万条筛选 ≤2s；时间线与状态一一对应；不可执行按钮置灰给原因；可导出 |
| REQ-UI-004 车辆管理 | 前端（`api`） | `/vehicles`、`/vehicles/{id}/control` | `vehicle`、`vehicle_command` | 状态/电量 ≤2s 更新；控制二次确认并显示三态；离线显著区分且禁控 |
| REQ-UI-005 资源管理 | 前端（`api`） | `/resources`、`/resources/{id}/release` | `resource`、`resource_state_history` | 四类可分别筛选详情；手动干预二次确认 + 操作人；异常高亮可跳告警 |
| REQ-UI-006 地图编辑入口与模式隔离 | 前端（`mapdoc`） | 编辑态路由 + `/publish` 二次确认 | 草稿表与发布快照隔离 | 编辑态明显标识；发布需校验通过；编辑不影响已发布版本；退出未保存提示 |
| REQ-UI-007 告警中心 | 前端（`alarm`+`realtime`） | `/alarms`、`/alarms/{id}/ack`、WS `alarm` | `alarm`、`alarm_event` | 严重告警 ≤3s 即时提示（WS）；一键确认/关闭留痕；历史检索导出 |
| REQ-UI-009 系统设置 | 前端（`cfg`+`iam`） | `/config`、`/config/test-connection`、`/audit` | `config_change_log`、`audit_log` | 参数修改校验/确认/审计；外部系统测试连接；审计按人/时间/类型检索 |
| REQ-UI-010 交互一致性 | 前端 | 组件规范 + 危险操作确认 | — | 同类操作跨页一致、术语统一；列表有空态/错误态；四类危险操作二次确认 |
| REQ-UI-011 实时数据通道 | `realtime`+前端 | `/ws/v1`、`/realtime/snapshot`、ticket | `rt:stream`、`rt:presence` | 断网恢复 ≤5s 追平无重复/丢失；降级轮询 ≥3s 并提示；订阅按视图过滤；重连他实例可续传 |

## 14. NFR 非功能（23 条）

| 需求 | 承载模块 | 接口/契约 | 数据与机制 | 支撑要点 |
| --- | --- | --- | --- | --- |
| REQ-NFR-001 规模基线 | 全链路（`rcs-sim`） | 压测方案 + 监控看板 | 运行记录、压测报告 | 18.1 规模 8h 稳定压测；下发/执行/反馈/监控可用；报告含资源与瓶颈 |
| REQ-NFR-002 调度实时性 | `dispatch` | 周期预算（7.1） | `rcs_cycle_stage_duration` 指标 | P99 ≤200ms；分阶段预算 + 硬截止；100→500 车增长 ≤2 倍 |
| REQ-NFR-003 接口性能 | `extgw`/`api` | 连接池 + PgBouncer + 限流 | `rl:*` 计数 | 50 TPS P99 ≤300ms；200 TPS 返回限流错误；压测期调度不受影响 |
| REQ-NFR-004 遥测吞吐与背压 | `vgw` | 批量消费 + 有界队列 + 降采样 | Stream `MAXLEN`、指标 | ≥2000 msg/s、峰值 5000；终态不丢；过载自恢复 |
| REQ-NFR-005 前端性能 | 前端 | Canvas + 视口裁剪 + 虚拟列表 | 性能埋点 | 500 车 30min ≥25fps；内存增长 <20%；首屏 ≤2s |
| REQ-NFR-006 可用性 | 部署 | 多副本 + 主备租约（4.4） | `sched_shard` | 杀进程接管 ≤10s；前端提示与追平；月度 ≥99.9% 可查 |
| REQ-NFR-007 故障恢复与不丢 | `dispatch`/`worker` | 世界态重建顺序 + outbox 重放 | `sched_shard.world_state_at`、`outbox_event` | 强杀重启 ≤60s 恢复；RPO ≤5s；无重复取放；无幽灵占用；清 Redis + 重启组合可恢复 |
| REQ-NFR-008 断连自治 | `vgw`+`dispatch` | 心跳/重连/订单续传 | `vehicle_session`、`vehicle_order` | 断网 5min 恢复最终一致；断连行为可配（继续/就近停车）；影响可查 |
| REQ-NFR-009 数据一致性 | `task`/`res` | 乐观锁 + 唯一约束 + 巡检 | 部分唯一索引、`task.version` | 并发 100 次仅 1 任务与 1 终态；资源仅 1 成功；脏缓存 ≤5s 纠正 |
| REQ-NFR-010 降级与限流 | `platform` | 熔断 + 只读模式 + 限流 | 降级矩阵（data-model 5.4） | 只读模式拒写保监控；限流可配返回标准错误；降级/恢复留痕告警；Redis 不可用可运行 |
| REQ-NFR-011 水平扩展 | 部署 | 分片路由 + 无状态副本 | `sched_shard` | 2→4 实例吞吐 ≥80%；单分片故障只影响该图；扩容不停机；新实例无需本地数据 |
| REQ-NFR-012 扩展点 | `res`/`vgw`/`algo` | 四类扩展接口 | 插件注册表 | 资源/协议/算法/流程（v1.1）各有样例与说明；不依赖内核内部结构；异常隔离 |
| REQ-NFR-013 数据生命周期 | `worker` | 保留策略 + 分区 DROP | 分区表、归档 | 12/90/12/30 天策略可改且不影响在线查询；清理有记录；归档可导出；无无 TTL 业务键 |
| REQ-NFR-014 日志与链路 | `obs` | OpenTelemetry + 结构化日志 | `traceId` 贯穿 | 按任务 ID 还原四段链路；无明文密钥；单链路查询 ≤3s；日志 30 天 |
| REQ-NFR-015 指标与看板 | `obs` | Prometheus 15s + Grafana | 指标（附录 F 口径） | 系统与业务指标连续采集；按实例/地图/区域下钻；异常可触发告警 |
| REQ-NFR-016 健康检查 | `obs` | `/healthz`、`/readyz` | 依赖探测 | 关键依赖不可用不就绪并摘流；探针无副作用；结果可查 |
| REQ-NFR-017 认证授权 | `iam` | JWT + RBAC + ACL | `app_user`/`role`/`permission`/`area_acl` | 未登录拒绝；权限变更 ≤1min；前后端双重拦截 |
| REQ-NFR-018 审计 | `iam` | `/api/v1/audit` | `audit_log`（只追加、仅 INSERT） | 六类操作 100% 审计（人/时间/对象/前后值/IP）；可检索导出；不经 Redis |
| REQ-NFR-019 传输与存储安全 | 全链路 | TLS / Argon2id / Redis ACL | `ext_client.secret_hash` | 明文通道可关闭仍可对接；库无明文口令；导出脱敏；Redis 未认证拒绝且无明文密钥 |
| REQ-NFR-021 时间与时区 | `platform` | ISO 8601 + `timestamptz` | 全表时间列 | 接口与界面无 ±8h 偏差；跨日统计正确；格式在字典中定义 |
| REQ-NFR-022 可维护与升级 | 部署 | 滚动升级 + `/internal/build` | 镜像 tag=commit | 滚动升级在途任务完成；可回滚；构建信息含版本/提交/时间 |
| REQ-NFR-023 可测试性 | `rcs-sim` | 模拟器复用协议契约 | 模拟器数据（测试库） | 500 虚拟车完整流程；四类故障注入；与生产共用契约 |
| REQ-NFR-024 缓存与持久化边界 | `platform` | 键清单 + 巡检 + 熔断 | Redis 键（data-model 5.2） | 任键可删可重建；写后 ≤1s 失效；Redis 不可用 P99 ≤2 倍；热点抖动防雪崩；无 TTL 键判定违规 |

---

## 15. 计数核对

| 域 | 需求条数 | 本文行数 | P0 | P1 | 核对 |
| --- | --- | --- | --- | --- | --- |
| SYS | 6 | 6 | 3 | 3 | ✅ |
| MAP | 10 | 10 | 7 | 3 | ✅ |
| FLR | 7 | 7 | 4 | 3 | ✅ |
| ARE | 5 | 5 | 4 | 1 | ✅ |
| SCN | 4 | 4 | 4 | 0 | ✅ |
| VEH | 9 | 9 | 7 | 2 | ✅ |
| RES | 9 | 9 | 5 | 4 | ✅ |
| SCH | 9 | 9 | 8 | 1 | ✅ |
| CHG | 2 | 2 | 2 | 0 | ✅ |
| ALG | 2 | 2 | 2 | 0 | ✅ |
| NET | 5 | 5 | 2 | 3 | ✅ |
| EXT | 15 | 15 | 10 | 5 | ✅ |
| UI | 10 | 10 | 4 | 6 | ✅ |
| NFR | 23 | 23 | 10 | 13 | ✅ |
| **合计** | **116** | **116** | **72** | **44** | ✅ |

**逐条核对结论**

1. 116 条全部在本文出现且仅出现一次；无 v1.1/v1.2 条目混入（MAP-010、FLR-008/009、ARE-006、SCN-004～006、VEH-008、SCH-010、CHG-003～006、FLOW-001～005、ALG-002/004、NET-006、EXT-004/009/016、UI-008/012、NFR-020、INT-001 均不在本文承诺范围）。
2. 每条至少有一个"承载模块"与一个"接口/数据"落点；无"仅文档无实现位置"的条目。
3. 与范围基线第 3 章逐条比对：ID 与名称一致，未改名、未改号、未合并。
4. 排序约束（范围基线 5.1）在架构第 11 章与本文模块依赖中一致。

---

## 16. 系统级判据（J-1～J-5）的架构支撑

| 判据 | 判定方法 | 架构支撑 | 主要落位 |
| --- | --- | --- | --- |
| J-1 三类场景端到端 | 各连续 ≥2h，用例可重复 | 场景隔离 + 多动作任务 + 跨区路径 + 电梯七阶段 + 模拟器 | SCN-001/002/003/007、ARE-003、FLR-002 |
| J-2 五类资源统一调度 | 构造含五类资源单任务，核对预约—占用—释放 | `ResourceDriver` 统一语义 + 占用唯一索引 + 统一日志 | SYS-001、RES-001～007 |
| J-3 9 接口联调签字 | 逐接口 + Mock 四场景 | 协议契约 + `ext_message_log` + Mock/重放 + 签名 | EXT-001～003、005～008、010/011/015/017/018、EXT-013 |
| J-4 500 车性能稳定 | 8h 压测 + 性能报告 | 分片单写者 + 周期预算 + 规划异步 + 有界队列 | NFR-001～004、VEH-010 |
| J-5 五类演练 | 断网/重启/电梯故障/地图发布/Redis 不可用 | 4.4 故障矩阵 + 世界态重建 + outbox + 降级矩阵 | NFR-006/007/008、FLR-004、MAP-009、NFR-024 |

---

## 17. 架构对四条硬指标的支撑摘要

| 指标 | 支撑结构 | 证据产出 |
| --- | --- | --- |
| 500 车 | 地图分片单写者；vgw 批量消费；候选集按区域/车型分桶；前端 Canvas | 模拟器 8h 压测报告（NFR-001/023） |
| 调度指令 ≤200ms | 7 阶段预算 + 硬截止 + 规划异步与缓存 + 有界队列 | `rcs_cycle_stage_duration` 分位看板 + 压测报告 |
| 接口 P99 ≤300ms | 写路径单事务（task+event+outbox）；读路径 3s 缓存 + 索引；PgBouncer + 限流 | 50 TPS×10min 压测 + 200 TPS 限流验证 |
| 可用性 99.9% | 无状态副本 ×2；调度主备租约 ≤10s；PG 同步复制；Redis 哨兵 + 降级矩阵 | 杀进程/断网/Redis 停机演练记录 |

---

## 18. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：116 条逐条落位（模块/接口/数据/机制）、计数核对、J-1～J-5 支撑、四条硬指标支撑摘要 |
