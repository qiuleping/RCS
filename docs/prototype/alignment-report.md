# 原型与契约对齐报告（v3 流程 · 实现前同步点）

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-PROTO-ALIGN-001 |
| 版本 | v1.1（含契约 v1.1 同步记录） |
| 日期 | 2026-12-17 |
| 角色 | 产品原型工程师（原型 owner） |
| 输入基线 | `api-contract.md`（v1.1）、`data-model.md`（v1.1）、`algorithm-contracts.md`（v1.1）、`architecture.md`、`requirements.md`（v1.0，116 条）、`scope-baseline.md` |
| 实现参考（只读） | RCS 分支 `trae/agent-18bc1763360c797a`，commit `c79beac`：`web/`、`internal/api/`、`internal/realtime/`、`docs/implementation-notes.md` |
| 原型 | `prototype/`（Vue 3.5 + Vite 6），交互说明 `docs/prototype/interaction-spec.md` v1.2 |
| 结论 | 原型侧差异 19 项 + 契约 v1.1 同步 9 项全部完成，零遗留；契约 C-01～C-13 已关闭；实现侧 9 项 + I-10 待修 |
| 预览 | http://localhost:5273/（`npm run dev`；`npm run build` 通过） |

---

## 1. 核查范围与方法

| 范围 | 核查内容 | 方法 |
| --- | --- | --- |
| 1 接口 | 路由/方法、请求响应字段名与类型、错误码、分页与筛选参数 | 逐页比对 `prototype/src/mock/api.js` 与 api-contract 第 4 章 |
| 2 字段命名 | 页面字段 ↔ BFF camelCase ↔ data-model 列名/枚举 | 对照 4 页面模板、mock 数据、data-model 3.1–3.8 |
| 3 状态机 | 任务 8、告警 4 级 4 态、指令 issued→acked/failed、区域 5 态、地图草稿/发布/回滚、车辆/电梯 | 对照 api-contract 第 8 章、data-model 各表 CHECK 约束 |
| 4 实时通道 | WS 事件、快照/续传/轮询降级 | 对照 api-contract 第 6 章、`prototype/src/mock/realtime.js`、实现 `internal/realtime/*` |
| 5 页面与文档 | 4 个页面 + interaction-spec 第 8/9/10 章 | 页面走查 + 文档逐条核对 |

**证据口径**：契约证据为 `api-contract.md` / `data-model.md` 行号；实现证据为 commit `c79beac` 文件行号（只读 `git show`）；原型证据为修复后文件行号，并注明修复前字段/行为。

---

## 2. 差异总表（页面元素 → 契约字段/枚举 → 现状 → 处置 → 责任方）

### 2.1 原型侧差异（已在本迭代修复，19 项）

| ID | 页面/范围 | 页面元素 | 契约字段/枚举（证据） | 修复前现状 | 处置（已改） | 责任方 |
| --- | --- | --- | --- | --- | --- | --- |
| P-01 | 任务中心 | 车辆筛选输入 `AGV-007` | `vehicleId` 筛选参数（api 397-406） | mock 仅按 `vehicleCode` 精确匹配，传车辆 ID 查不到 | `mock/api.js:72` 改为 `vehicleId === 输入 || vehicleCode === 输入`，与实现 `internal/store/tasks.go:251-252` 双匹配一致 | 原型 |
| P-02 | 任务中心 | 列表“等待原因 / 失败原因”列 | 列表项 `waitReason` / 详情 `failReason`（api 413-417、data-model `task.fail_reason` 376） | 列表投影缺 `failReason`，失败任务显示 `—` | `mock/api.js:93` 补 `failReason`；`TaskCenterView.vue:352` 失败原因红色展示 | 原型 |
| P-03 | 任务中心 | “导出当前筛选” | `GET /tasks/export`（api 363） | 页面调用 `GET /tasks` 后前端拼 CSV，仅 200 行 | 新增 `api.exportTasks`（`mock/api.js:111`），页面改走导出端点（`TaskCenterView.vue:180`），保留 CSV/BOM/脱敏 | 原型 |
| P-04 | 任务中心 | 取消 / 人工强制完成 | 终态释放站点/路段/电梯/库位（api 244） | 仅改状态，`resources[].to` 仍为空，详情显示“占用中” | `mock/api.js:43` 增 `releaseResources`，取消（146）与人工完成（175）调用 | 原型 |
| P-05 | 任务中心 | 动作序列首行动作 | `task.type` = 首个动作类型（data-model 362）；动作 9 类（api 699） | `task.type` 已随机 9 类，但 `actions[0].type` 恒为 `load`，与主类型矛盾 | `mock/data.js:211` 首动作类型改为 `task.type` | 原型 |
| P-06 | 告警中心 | 对象类型筛选下拉 | `alarm.object_type ∈ vehicle/elevator/door/charger/conveyor/task/ext_client`（data-model 752） | 下拉含 `resource`、`map` 两个非法值 | `AlarmCenterView.vue:189` 收敛为 7 个合法值 | 原型 |
| P-07 | 告警中心 | 告警种子/实时告警 | 同上 | 模板与实时事件含 `objectType='resource'/'map'` | `mock/data.js:274,278,289` 改为 `conveyor`/`ext_client`/`charger` | 原型 |
| P-08 | 告警中心 | 规则比较符 | `alarm_rule.operator ∈ gt/lt/eq/absent`（data-model 737） | rule-006/008 使用非法值 `gte`；编辑面板不可改比较符 | 规则改 `eq`（`mock/data.js:371,373`）；`AlarmCenterView.vue:320` 增 operator 下拉 | 原型 |
| P-09 | 全局/字典 | 枚举唯一出处 | 资源类型 7、资源控制动作 4（api 703-704） | `ENUMS` 缺 `resourceType`/`resourceAction`；中文映射缺 location/station | `mock/maps.js:39-40` 补齐；`CN.resourceType` 补 7 值（53） | 原型 |
| P-10 | 实时监控 | 区域卡片“封锁/恢复” | `POST /areas/{id}/state {state,reason,confirm}`，响应 `{state,vehiclesInArea,clearingProgress}`（api 456-459） | 直接改本地 graph，不调接口、无清场进度、无 5 态校验 | 新增 `api.setAreaState`（`mock/api.js:417`：枚举校验、审计、`locking` 3s 后自动 `locked`）；`MonitorView.vue:184-206` 改为接口调用并展示区内台数/清场进度 | 原型 |
| P-11 | 实时监控 | 电梯“手动呼梯/确认楼层/手动放行” | `POST /elevators/{id}/manual`（api 370，FLR-007） | 直接改 `phase`，不调接口、无失败分支 | 新增 `api.manualElevator`（`mock/api.js:443`，action=`call/confirm_floor/release`）；`MonitorView.vue:209-231` 走接口 | 原型 |
| P-12 | 实时监控 | 区域/电梯/资源数据来源 | `GET /areas`、`GET /elevators`、`GET /resources`（api 349-351、369、364） | 仅用 `GET /maps/{id}/graph` 静态图数据，未调用运行时接口 | `mock/api.js:394-415` 增三个查询；`MonitorView.vue:72-90` 首屏与切图时合并运行时状态 | 原型 |
| P-13 | 地图编辑 | 保存草稿 `draftVersion` | `PUT /maps/{id}/graph` 增量 + 版本号乐观锁（api 341）；实现 `draftVersion`（implementation-notes 差异表） | mock 每次返回 1，未写回 graph；连续保存版本不递增，乐观锁失效 | `mock/api.js:325-336` 持久化 `draftVersion` 并回写；`MapEditorView.vue:410` 同步 `draft.value.draftVersion` | 原型 |
| P-14 | 地图编辑 | 警告项发布 | `force` 仅对警告有效（api 451） | 未勾选 force 仍可点“确认发布”，由 mock 返回 RCS-3003 → 错误码语义偏差 | `MapEditorView.vue:371-375` 增加 UI 守卫：有警告未勾选时先提示，不发起请求 | 原型 |
| P-15 | 告警中心 | “一键确认”按钮 | `active → acked`（api 250；data-model 758） | `acked/suppressed` 状态仍可再次确认 | `AlarmCenterView.vue:393` 仅 `active` 可用 | 原型 |
| P-16 | interaction-spec §2/§4.3 | 监控页职责与 M3/M4 | 区域/电梯写接口与响应字段 | 文案写“车辆/任务/资源抽屉”，M3/M4 未写响应字段 | 改为“车辆/电梯（资源）抽屉”；M3/M4 补 `vehiclesInArea/clearingProgress`、action 三值 | 原型 |
| P-17 | interaction-spec §5 | 任务筛选/导出 | `vehicleId`、`GET /tasks/export` | 未说明 vehicleId 可为编码；导出未标端点 | 补“车辆 ID 或现场编码”；导出行补 `GET /tasks/export` | 原型 |
| P-18 | interaction-spec §7 | 告警对象类型/屏蔽/重发 | data-model 752；NET-004/005 | 未列对象类型枚举；suppress/notify 未标契约缺口 | 补 7 类对象；A4/A5 下标注契约缺口并指向本报告 C-02 | 原型 |
| P-19 | interaction-spec §11/§12 | 已知偏差/变更记录 | — | v1.0 偏差表结论笼统（“一致”） | 重写为结论级对齐摘要并链接本报告；追加 v1.1 变更记录 | 原型 |

### 2.2 契约侧差异（未改契约，登记待办）

| ID | 差异 | 契约证据 | 影响 | 建议处置 | 责任方 |
| --- | --- | --- | --- | --- | --- |
| C-01 | 分页响应结构自相矛盾：2.2 规定 `page` 为信封顶层字段，4.2.1 示例却把 `page` 嵌在 `data` 内；且列表示例缺 `failReason` | api 75-92、410-420 | 前端无法确定 `res.data.items` 还是 `res.data[]`；实现取 `data=数组 + 顶层 page` | 统一为 2.2 顶层 `page`，4.2.1 示例改为 `data: items[]`；补 `failReason` | 架构师/契约 owner |
| C-02 | 告警屏蔽/通知重发路由缺失：状态机有 `suppressed`，NET-004/005 要求屏蔽与失败重发，但 4.1 仅列 ack/close | api 372-374；data-model 748-799 | 原型与实现均需调用未登记路由 | 在 4.1 补 `POST /alarms/{id}/suppress`、`POST /alarms/{id}/notify` 及 body/错误码 | 架构师 |
| C-03 | 告警详情响应结构未定义：4.1 仅说“含通知记录”；未定义 `logs`/`notify` 与 `alarm_event`/`notify_record` 的映射 | api 372；data-model 769-799 | 前端字段名无契约依据 | 补 4.2.x 告警详情 schema（建议保留 `logs[]/notify[]`） | 架构师 |
| C-04 | 地图发布：warnings 未勾选 `force` 时错误码未定义（4.2.3 仅定义阻断 409 `RCS-3003`）；`affectedVehicles/affectedTasks` 只有数量，MAP-009 要求明细清单，响应无 `affected` 结构 | api 449-454；requirements MAP-009 | 原型警告场景只能用 3003；发布结果抽屉依赖原型扩展字段 | 明确警告未确认的返回码；定义 `affected.vehicles[]/affected.tasks[]` | 架构师 |
| C-05 | 电梯人工介入 body 未定义：4.1 只写“手动呼梯/放行/确认楼层” | api 370 | 原型 `{action}` 与实现字段 patch 分裂 | 定义 `{action: call/confirm_floor/release, reason, confirm}` | 架构师 |
| C-06 | 区域状态 body 无 `mapId`，但区域主键为 `(map_id, area_id)`，`areaId` 不全局唯一 | api 456-459；data-model 123-137 | 实现被迫要求 body 带 `mapId` | 路径改 `{mapId}/areas/{areaId}` 或 body 增加必填 `mapId` | 架构师 |
| C-07 | `GET /tasks` 的 `vehicleId` 语义未明（车辆 UUID 还是现场编码），示例响应同时有 `vehicleId/vehicleCode` | api 397-406、413-417 | 用户输入 `AGV-007` 时筛选口径不明 | 明确 `vehicleId` 为 ID，另增 `vehicleCode`，或声明二选一双匹配 | 架构师 |
| C-08 | 实时事件 topic 与领域事件 type 映射缺失：6.3 定义 `vehicle.position/task.status` 等 topic，实现流为 `vehicle.telemetry/task.stage_changed` 等 | api 584-594；architecture 7.6 | 前端/实现对接需自行猜映射 | 在 6.3 增“领域事件 type → WS topic”映射表 | 架构师 |
| C-09 | `GET /dict/enums` 响应结构未定义；8.2 明确“库位 locked 不对外”，但未约束 BFF 字典返回集合 | api 337、701-703 | 实现把 `locked` 放进字典（I-05） | 定义字典响应 schema 与“仅对外枚举”规则 | 架构师 |
| C-10 | 地图校验 warning 无编码体系（MAP-006 仅 8 类阻断） | api 342；requirements MAP-006 | 原型临时用 `MAP-W01..W03`，无法与后端对账 | 增 warning 编码表或声明 warning 无 code | 架构师 |
| C-11 | 电梯 `commState` 无数据模型列：页面/WS `elevator.state` 要求 `commState`，`elevator` 表无该列（仅在 `resource.comm_state`） | api 591；data-model 506-523、460-474 | 电梯通信状态来源不明 | 明确取 `resource.comm_state` 或给 `elevator` 加列 | 架构师/数据模型 owner |
| C-12 | 地图 `GET/PUT /maps/{id}/graph` 与 `POST /maps/{id}/validate` 无字段级 schema：站点/边/库位/区域的 camelCase 字段名、`draftVersion` 乐观锁、校验 `blocking[]/warnings[]` 结构均未定义 | api 341-342；data-model 91-205 | 原型与实现各自约定字段，第三方无法对接 | 在 4.2 增 graph/validate schema（含 `draftVersion`、`blocking{code,kind,message,target,floorId}`） | 架构师 |
| C-13 | 告警导出无服务端端点：UI-007 判据 3 要求导出历史，4.1 仅 `GET /alarms`，未定义 `GET /alarms/export` | api 372-374；requirements UI-007 | 原型只能基于当前页数据本地导出，无法导出全量筛选结果 | 增 `GET /alarms/export`（CSV、脱敏、上限）或明确由前端分页导出 | 架构师 |

### 2.3 实现侧差异（未改后端，登记待办）

| ID | 差异 | 实现证据（commit `c79beac`） | 契约证据 | 影响 | 责任方 |
| --- | --- | --- | --- | --- | --- |
| I-01 | WS 订阅帧不符：实现收发 `{action:'subscribe', mapIds:[...]}`，无 `type/topics/mapId/floorIds/areaIds/lastEventId` | `internal/realtime/server.go:19-21,55-72`；`web/src/live/realtime.js:73,85` | api 541-561 | 与契约客户端不兼容；无主题/区域过滤 | 全栈/实时 |
| I-02 | WS 事件封包不符：实现 `{type:'event', event:{eventId,type,mapId,occurredAt,payload}}`，契约 `{type:'event', eventId, topic, mapId, ts, data}`；前端按领域 `ev.type` 分支 | `internal/realtime/hub.go:13-19,54`；`web/src/live/realtime.js:94,122-158` | api 577-594 | 第三方/契约客户端无法消费；topic 形同虚设 | 全栈/实时 |
| I-03 | 车辆控制指令集不符：实现 `pause/resume/stop/cancel_task/go_home/clear_fault/charge`，契约 `pause/resume/cancel_task/to_standby/to_charge/manual/auto`；请求不接收 `params`、不校验 `confirm`；响应缺 `timeoutMs`；前端把 `manual→pause`、`auto→resume`，语义错误 | `internal/api/vehicles.go:38-39,64-88`；`web/src/live/api.js:5-19,71-75` | api 463-465 | “切手动/恢复自动/回待命/去充电”实际下发错误指令；危险操作无二次确认校验 | 全栈/车辆 |
| I-04 | 错误码未登记/语义冲突：参数校验用 `RCS-1002`（契约中 1002=版本冲突）、新增 `RCS-1003`，车辆状态拒绝用 `RCS-3006`（未登记） | `internal/api/tasks.go:108,132,141`；`alarms.go:59,82`；`vehicles.go:64-72` | api 637-654 | 前端错误分支错乱；破坏错误码单一出处 | 全栈/后端 |
| I-05 | 字典外泄内部枚举：`locationStatus` 返回 `free/occupied/locked` | `internal/api/meta.go:14` | api 701-703（locked 不对外） | 前端可能误用 locked | 后端 |
| I-06 | 区域状态 body 必填 `mapId`，契约 body 仅 `state/reason/confirm`；且未校验/记录 `confirm:true` | `internal/api/resources.go:147-160`；`web/src/live/api.js` `setAreaState` | api 456-459 | 与契约客户端不兼容；危险操作二次确认无服务端校验 | 后端 |
| I-07 | 电梯人工介入用字段 patch（`state/doorState/direction/phase/currentFloor`），无 `action` 语义 | `internal/api/resources.go:101-128` | api 370 | 与原型 `action` 口径不一致 | 后端 |
| I-08 | 实时能力缺失：无 `resume/lastEventId` 续传、无 `batch/degraded/error` 消息；`hello` 缺 `connectionId/heartbeatSec` | `internal/realtime/server.go:44,55-74` | api 563-573、596-605 | UI-011 断线续传/降级只能由前端轮询兜底 | 全栈/实时 |
| I-09 | 列表接口返回 `data=数组` + 顶层 `page`，与 4.2.1 示例 `data.items` 不一致（与 2.2 一致） | `internal/platform/httpx/httpx.go:95-97`；`internal/api/tasks.go:53`；`alarms.go:20` | api 75-92、410-420 | 待 C-01 统一后同步调整 | 全栈 |

---

## 3. 状态机与枚举核对

| 状态机 | 契约口径 | 原型 v1.1 | 结论 |
| --- | --- | --- | --- |
| 任务 8 状态 | wait/dispatch/load/unload/finished/finished_manual/failed/cancel；仅 wait 可取消/调优先级；四终态不可变（api 666-692） | `ENUMS.taskStatus` 8 值；`mock/api.js` 守卫仅 wait 取消/调优先级；`finished_manual` 仅 dispatch/load/unload；终态拒绝 | 一致 |
| 任务时间线 | 每次变更 `seq/from/to/source/operator/at/reason`，source 4 值（data-model 410-424） | 8 条 mock 时间线均含上述字段；source 仅 external/system/vehicle/manual | 一致 |
| 告警 4 级 4 态 | info/warn/error/critical；active/acked/closed/suppressed（api 706-707、data-model 748-765） | 枚举一致；active→acked→closed；active/acked→suppressed；关闭必填原因；确认仅 active | 一致（修复 P-15） |
| 指令状态 | issued→acked/failed（api 464、data-model 294-295，含内部 timeout） | `controlVehicle` 返回 issued+timeoutMs；1.1s 后 acked/failed，失败保留原状态 | 一致（契约仅对外三态） |
| 区域 5 态 | normal/locking/locked/clearing/disabled；≤3s 生效、清场后 locked（api 456-459） | 5 值校验；`locking` 3s 自动 `locked`；响应 `vehiclesInArea/clearingProgress`；写审计 | 一致（修复 P-10） |
| 地图草稿/发布/回滚 | 草稿增量+乐观锁；发布不可变快照；回滚切指针；发布/回滚不动草稿版本（api 341-345、data-model 91-108、implementation-notes） | `draftVersion` 持久化递增（P-13）；发布生成新版本并置 current；回滚切换 current；发布/回滚不重置 draftVersion | 一致 |
| 车辆 7 态 | manual/idle/work/charging/offline/error/transition（api 701） | `ENUMS.agvStatus` 7 值；颜色映射与状态一致；离线禁下发控制（RCS-4001） | 一致 |
| 电梯 | 阶段 7 值；`state ∈ idle/running/door_open/fault/offline/disabled`；`doorState ∈ open/closed/moving`；`direction ∈ up/down/idle`（data-model 516-519、api 705、591） | 阶段 7 值；示例电梯 state/doorState/direction 均在枚举内；commState 3 值 | 一致（`commState` 数据模型来源见 C-11） |
| 库位 | free/occupied（locked 不对外，api 702） | `ENUMS.locationStatus` 仅 free/occupied | 一致（实现见 I-05） |

**枚举唯一出处核对**：`prototype/src/mock/maps.js` `ENUMS` 现覆盖任务状态、任务类型、优先级、AGV 状态、库位状态、区域状态、告警等级、告警状态、电梯阶段、道路等级、站点类型、资源类型、资源控制动作 13 组；页面只输出协议值，中文仅作 label（`CN`）。

---

## 4. 实时通道核对

| 项 | 契约 | 原型 | 结论 |
| --- | --- | --- | --- |
| 订阅 | `subscribe {topics,mapId,floorIds,areaIds,lastEventId}`（api 546-561） | 纯前端模拟器不发送真实帧；UI 以 `selectedTopics` 展示 6 个主题 | 模拟边界；接真实 RT 时按 I-01 修复 |
| 消息 | `hello/snapshot/event/batch/degraded/error/pong`（api 563-573） | 模拟 `ws/polling/offline` 三态；无 batch/pong 帧 | 模拟边界；契约客户端需 I-01/I-08 |
| 事件字段 | topic + data 关键字段（api 584-594） | 事件流展示 topic/时间/摘要；车辆位置用 `vehicleId,x,y,yaw,floorId,areaId,battery,status` | 字段口径一致 |
| 快照 | 首屏/游标过旧下发 `snapshot`（api 596-605） | 首屏由 `GET /overview` + 图数据构造；不模拟 snapshot 帧 | 模拟边界（文档已注明） |
| 续传 | `lastEventId` 重放，≤5s 追平、按 eventId 去重（api 596-605） | `setMode('offline')` 4.5s 后恢复并提示追平条数；`lastEventId` 常驻顶栏调试 | UI 行为一致（事件为模拟） |
| 降级 | `degraded(mode=polling,pollIntervalMs≥3000)`；前端显示“降级模式”（api 602-603） | 顶栏/页面显示“降级轮询 3s”，停止增量渲染；可一键切回 | 一致 |
| 轮询 | `GET /realtime/snapshot?since=`（api 603） | 交互说明与按钮文案使用同一端点；模拟器以 3s 定时刷新替代 | 模拟边界 |

---

## 5. 四页面覆盖与 evidence

| 页面 | 已核对并对齐的关键点 | 相关修复 |
| --- | --- | --- |
| 实时监控 `#/monitor` | 584 车/500 车渲染、7 车辆状态、区域 5 态、电梯 7 阶段/门/方向/通信、车辆抽屉指令三态、区域/电梯写接口、加载 `/areas` `/elevators` `/resources` | P-10、P-11、P-12 |
| 任务中心 `#/tasks` | 8 状态筛选、keyset 分页、`vehicleId` 双匹配、列表 `failReason`、详情四段、取消/调优先级/人工完成守卫、`GET /tasks/export` | P-01–P-05、P-17 |
| 地图编辑 `#/map-editor` | 编辑态隔离、8 类阻断 MAP-E01..E08 / 警告 W01..W08、批量属性、撤销 50 步、`draftVersion` 乐观锁、发布 force 守卫、版本/回滚 | P-13、P-14 |
| 告警中心 `#/alarms` | 4 级 4 态、严重横幅、对象类型 7 值、详情三段、确认/关闭/屏蔽/重发/导出、规则比较符 | P-06–P-09、P-15、P-18 |

### 5.1 interaction-spec 第 8/9/10 章

| 章节 | 核对结果 |
| --- | --- |
| §8 状态与枚举 | 13 组枚举与契约第 8 章/数据模型一致；补齐资源类型 7、资源控制动作 4；库位仅对外 2 值 |
| §9 页面→接口依赖 | 监控补 `/areas`、`/elevators`、`/resources` 调用；任务导出改 `/tasks/export`；告警补 `/suppress`、`/notify`、`/alarms/export` |
| §10 验收判据自查 | UI-002 判据 3 由车辆/电梯（资源）抽屉覆盖；UI-003 导出/失败原因/置灰原因；UI-006 草稿隔离/发布二次确认；UI-007 实时提示/留痕/导出；UI-011 断线/降级提示 |

---

## 6. 验证记录

| 检查 | 结果 |
| --- | --- |
| `cd prototype && npm run build` | 通过（Vite 6.4.6，产物 `dist/`） |
| `npm run dev` | 运行中，**http://localhost:5273/**（Network: http://10.19.88.86:5273/） |
| 浏览器走查（Chrome CDP，无代理实例） | 监控页区域“封锁”确认后 Toast 含“区内/清场”；电梯抽屉“手动呼梯”后当前阶段为 `call`；任务页列表含“等待原因 / 失败原因”、可打开四段详情；地图编辑保存草稿 `draft v0 → v1`、校验返回阻断/警告；告警对象类型下拉为 7 个合法值 |
| 控制台 | 走查全过程 **0 个 JS 错误/异常**（补 favicon 前有 1 个 404 静态资源，已修复） |
| 预览标签页 | 4 个页面已在本机 Chrome 打开（`#/monitor`、`#/tasks`、`#/map-editor`、`#/alarms`） |

---

## 7. 零遗留声明与交接

1. 原型侧已识别差异 19 项全部修复；契约 v1.1 同步后新增 9 项代码/文档改动已完成，**无剩余原型侧差异**（`interaction-spec.md` 升 v1.2）。
2. 契约侧 13 项（C-01～C-13）已由架构师在 api-contract/data-model v1.1 全部裁定并关闭，原型已按新契约同步（见第 8 节）。
3. 实现侧 9 项（I-01～I-09）仍需全栈/实时/车辆/后端在接入真实 BFF 与 WS 前修复；另新增 I-10（告警 `detail` 字符串 vs 契约对象）；原型未改后端代码。
4. 本报告为「原型与契约对齐」节点的唯一输出，后续需求变更需同步更新原型与第 2 节差异表，并标注变更点。
5. 共享路径副本：`/trae/shared/agv2_1f31c6002be7dd8fd51e70ecb7af5583d41e2e2a/handoff/alignment/alignment-report.md`；原型副本同步至 `handoff/prototype/`。

---

## 8. 契约 v1.1 同步记录（2026-12-17）

| 契约裁定 | 原型/文档改动 | 证据 |
| --- | --- | --- |
| C-01 分页顶层 `page` + `failReason` | `ok(data, page)` 保持；列表补 `failReason`；spec §5.1 明确信封结构 | `prototype/src/mock/api.js`、`interaction-spec.md` §5.1 |
| C-02 告警 suppress/notify | 新增 `/alarms/{id}/suppress`（durationSec/reason/confirm）、`/notify`（channelIds/reason→pending）；详情三段 | `mock/api.js` alarm 区块、`AlarmCenterView.vue` |
| C-03 告警详情 schema | `getAlarm` 返回 `rule/logs[]/notify[]`，通知字段 `channelId/channelName`；日志按 `at` 倒序 | 同上 |
| C-04 发布 RCS-3005 + affected | 警告未确认改 `RCS-3005`；`affected.vehicles[{vehicleId,code,reason}]`、`affected.tasks[{taskId,extTaskId,action,reason}]` | `mock/api.js` `publishMap/buildAffected`、`MapEditorView.vue` |
| C-05 电梯 manual action | `{action,floor,reason,confirm}` → `{elevatorId,action,accepted,phase,state,timeoutMs}`；楼层校验 | `mock/api.js`、`MonitorView.vue` |
| C-06 区域 mapId+confirm | `setAreaState(mapId,areaId,state,reason,confirm)`；原因必填、二次确认 | `mock/api.js`、`MonitorView.vue` |
| C-09 字典对象 + locked | `DICT` 输出 `{value,label,order}[]`，`locationStatus` 仅 2 值；补 `elevatorCommState` | `mock/maps.js` |
| C-10/C-12 MAP-E/W + validate schema | 校验码改 `MAP-E01..E08/MAP-W01..W08`；问题结构 `targetType/targetId`；响应 `valid/draftVersion/stats` | `mock/api.js` `validateGraph`、`MapEditorView.vue` |
| C-13 告警导出 | 新增 `GET /alarms/export`（from/to 必填、≤90 天、≤5 万行、CSV） | `mock/api.js` `exportAlarms`、`AlarmCenterView.vue` |
| 附录 B.1 错误码 | 增加 `RCS-3005`、`RCS-4002`、`RCS-1001` 分支 | `mock/api.js` |

**新增实现侧待办 I-10**：契约 4.2.7 `detail` 为对象（脱敏 JSON），实现/原型当前以字符串承载并原样展示；接入真实 BFF 时需统一为对象并前端格式化。
