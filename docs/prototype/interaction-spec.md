# 中力 RCS 调度系统 v1.0 关键页面原型与交互说明

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-PROTO-001 |
| 版本 | v1.0（原型稿，随需求评审同步） |
| 日期 | 2026-12-17 |
| 上游依据 | 需求文档 RCS-SRS-001（v1.0 锁定 116 条，`handoff/requirements.md`）、范围基线 RCS-SCOPE-001（`handoff/scope-baseline.md`）、系统架构 RCS-ARC-001（`handoff/architecture.md`）、接口契约 RCS-API-001（`handoff/api-contract.md`）、数据模型 RCS-DATA-001（`handoff/data-model.md`） |
| 技术约束 | 前端 Vue 3 + Vite；原型以 Canvas 2D 渲染 500 车 |
| 原型位置 | `prototype/`（可运行，见第 1 章） |
| 效力 | 页面字段、状态、交互路径以接口契约第 4/6/8 章为准；原型与契约冲突时以契约为准并回改原型 |

---

## 1. 交付说明与运行

### 1.1 交付物

| 交付物 | 路径 | 说明 |
| --- | --- | --- |
| 可运行原型 | `prototype/` | Vue 3 + Vite，4 个核心页面 + 全局框架 |
| 页面与交互说明 | `docs/prototype/interaction-spec.md` | 本文件 |
| 运行说明 | `prototype/README.md` | 启动、构建、目录结构、Mock 边界 |

### 1.2 启动

```bash
cd prototype
npm install
npm run dev        # http://localhost:5273
npm run build      # 产物 dist/
npm run preview    # http://localhost:5274
```

原型为纯前端 Mock，不依赖后端；所有接口按 `api-contract.md` 的 BFF 信封（`code/message/traceId/data/page`）模拟，便于后续替换为真实 `bff-v1.yaml` 生成的客户端。

### 1.3 原型边界（必须先读）

- **已覆盖**：4 个核心页面（实时监控、任务中心、地图编辑、告警）及其抽屉、弹窗、危险操作二次确认、空态/错误态、降级与断线提示。
- **未覆盖页面**：车辆管理、资源管理、系统设置/审计、联调工具、报表（v1.1）。左侧导航保留为禁用态，点击有“原型未覆盖”提示。
- **数据规模**：Mock 584 台车辆（其中 WH-MAIN 500 台）、870 条任务、56 条告警、113 站点/图。10 万任务规模、500 车压测指标由后端与压测报告验证，原型只验证交互与渲染路径。
- **状态来源**：所有枚举取 `ENUMS`（对应 `GET /api/v1/dict/enums`），页面不新增状态、不改名。

---

## 2. 页面清单

| # | 页面 | 路由 | 页面职责 | 覆盖需求 |
| --- | --- | --- | --- | --- |
| 0 | 全局框架 | 所有页面 | 现场/地图/场景/楼层切换、全局搜索、实时连接状态、告警角标、角色导航 | UI-001、SYS-005 |
| 1 | 实时监控 | `#/monitor` | 500 车同屏、图层、车辆/任务/资源详情抽屉、区域状态与电梯状态、拥堵可视化 | UI-002、UI-011、FLR-006、ARE-004、SCH-003 |
| 2 | 任务中心 | `#/tasks` | 8 状态筛选、keyset 分页、任务详情四段（概要/动作/时间线/资源）、取消/调优先级/人工完成、导出 | UI-003、EXT-003/005、SCH-007、FLR-007、SCN-003 |
| 3 | 地图编辑 | `#/map-editor` | 编辑态隔离、建图工具、撤销/重做、批量属性、八类静态校验、发布/回滚、受影响清单 | UI-006、MAP-003/004/005/006/009 |
| 4 | 告警中心 | `#/alarms` | 实时告警提示、等级/状态筛选、确认/关闭/屏蔽、规则分级、通知记录与重发、导出 | UI-007、NET-003/004/005 |

页面通用组件：右侧抽屉（详情不离开当前视图，UI-002 判据 3）、二次确认弹窗（四类危险操作，UI-010）、Toast（回执与错误码）、空态/错误态。

---

## 3. 全局框架与导航（UI-001）

### 3.1 布局

- **顶栏**：品牌 → 现场 / 地图 / 场景 / 楼层四个选择器 → 全局搜索 → 实时连接状态 → 告警角标 → 用户与角色。
- **左栏**：监控、任务、地图编辑、告警；车辆/资源/设置为禁用态（本原型不覆盖）；底部“原型说明/页面清单”。
- **主区**：页面标题（含英文代号）、页面级操作、密集数据区。

### 3.2 交互与状态

| 操作 | 响应 | 接口/机制 | 判定 |
| --- | --- | --- | --- |
| 切换地图 | 关闭旧订阅，按新 `mapId` 重新订阅；楼层越界自动回退 | WSS `subscribe {mapId}`；`GET /overview` | ≤1s 刷新，不跨图串显（UI-001 判据 1） |
| 切换场景 | 任务/统计按 `sceneId` 过滤；导航按角色裁剪 | 前端状态 + `GET /tasks?sceneId=` | 1s 内刷新 |
| 切换楼层 | 仅重绘本层；车辆不串层 | 前端渲染（`floorIds` 订阅过滤） | ≤500ms（FLR-006） |
| 全局搜索回车 | 写入任务中心关键字并跳转 | `GET /tasks?keyword=` | 命中任务 ID/外部单号/载具号 |
| 连接状态胶囊 | 显示 `WS 已连接 / 降级轮询 3s / 连接断开` 与延迟；点开可调试降级、断线、立即重连 | WS `hello/degraded`；`GET /realtime/snapshot?since=` | 断开必须明确提示，不允许“看起来实时”（判据 2） |
| 告警角标 | 活跃告警数 + 严重数；点击进入告警中心 | `GET /alarms` + WS `alarm` | 严重告警 ≤3s 提示 |

**权限**：导航项按 `profile.permissions` 显隐；本原型以 `ops` 角色演示，无权限入口不渲染（判据 3）。

---

## 4. 实时监控（UI-002 / UI-011）

### 4.1 信息架构

| 区域 | 内容 |
| --- | --- |
| KPI 条 | 在线车辆/总数、作业中（充电/故障）、活跃任务（等待/今日完成）、活跃告警（严重）、调度周期 P99 / 推送速率、本层渲染车辆数 |
| 左栏 | 图层控制、区域状态（5 态 + 容量占用 + 封锁/恢复）、电梯（服务楼层/方向/门状态/通信/阶段） |
| 中央 | Canvas 地图：区域、路径边（主干/分支）、站点、库位、车辆（朝向）、拥堵、告警点、电梯、任务路径 |
| 右栏 | 车辆过滤、实时事件流（topic/时间/摘要）、拥堵路段（车数/等级） |
| 抽屉 | 车辆详情 + 控制指令三态；电梯详情 + 七阶段与人工介入 |

### 4.2 字段与实时主题映射

| 界面元素 | 数据字段 | 来源 |
| --- | --- | --- |
| 车辆位置/朝向 | `vehicleId, x, y, yaw, floorId, areaId, battery, status` | WS `vehicle.position`（2Hz/车，同车合并） |
| 车辆状态/电量 | `status`（7 种）、`battery`、`taskId`、`updatedAt` | WS `vehicle.status` |
| 车辆控制回执 | `commandId, state(issued/acked/failed), error` | WS `vehicle.command`；`POST /vehicles/{id}/control` |
| 任务路径 | `taskId, status, station, layer, seq, opTime` | WS `task.status` |
| 区域状态 | `areaId, state, vehiclesInArea` | WS `area.state` |
| 电梯 | `currentFloor, direction, doorState, commState, phase` | WS `elevator.state` |
| 告警点 | `alarmId, level, objectType, objectId, status, title` | WS `alarm` |
| 拥堵 | 同路段作业车辆计数（前端聚合），后端可替换为 `traffic_lock_event` 占用率 | 与 SCH-003 可视化口径一致 |

**状态色**（全站统一）：work 绿、idle 青、charging 蓝、transition 琥珀、manual 紫、error 红、offline 灰虚线。区域：normal 青、locking 琥珀斜纹、locked 红斜纹、clearing 蓝、disabled 灰。

### 4.3 关键交互路径

| # | 操作路径 | 状态流转 | 接口依赖 |
| --- | --- | --- | --- |
| M1 | 点击车辆 → 右侧抽屉 | 无状态变更；抽屉内每 0.9s 刷新快照 | WS `vehicle.position/status`；`GET /vehicles/{id}` |
| M2 | 抽屉 → 暂停 → 二次确认（可填原因） | `issued` → `acked` 或 `failed`（1.1s 后回执）；离线车辆按钮禁用 | `POST /vehicles/{id}/control {command, params, confirm:true}` → WS `vehicle.command`（VEH-007） |
| M3 | 区域卡片 → 封锁 | `normal → locking`（≤3s 生效）→ 清场完成 `locked`；恢复 → `normal`；写审计 | `POST /areas/{id}/state {state, reason, confirm:true}`；WS `area.state` |
| M4 | 电梯卡片 → 抽屉 → 手动呼梯/确认楼层/手动放行 | `phase` 前进；时间线写 `source=manual`；写审计 | `POST /elevators/{id}/manual`（FLR-007） |
| M5 | 图层复选框 | 仅影响渲染；关闭后不分配渲染资源（判据 2） | 无 |
| M6 | 顶部连接胶囊 → 模拟断线 | `ws → offline`（停止增量）→ 4.5s 后 `ws` 续传，Toast 显示追平条数 | `degraded`；`resume {lastEventId}`；追不上则 `snapshot`（UI-011 判据 1/2） |
| M7 | 顶部连接胶囊 → 降级轮询 | `ws → polling`，3s 轮询并显示“降级轮询”标识 | `GET /realtime/snapshot?since={lastEventId}` |
| M8 | 点击区域/站点 | Toast 展示区域容量/状态；电梯厅点击打开电梯抽屉 | 前端 |

### 4.4 性能与降级

- Canvas 2D + 视口裁剪：WH-MAIN 2F 480 台车辆，HUD 实时帧率 ≥25fps（原型实测 50–60fps）。
- 位置插值渲染（14%/帧）避免 2Hz 事件跳变；同一车辆仅保留最新位置（合并策略与契约一致）。
- 降级/断线状态必须改变顶栏与页面标识，且停止“伪实时”位置刷新。

---

## 5. 任务中心（UI-003）

### 5.1 列表字段（对齐 `GET /api/v1/tasks` items）

| 列 | 字段 | 说明 |
| --- | --- | --- |
| 状态 | `status` | 8 状态，颜色与 pill 一致 |
| 外部任务 ID | `extTaskId` | 副行显示 `clientId` 与内部 `id` 前缀 |
| 类型 | `type` | 9 类；本系统直接执行 load/unload，其余透传 |
| 优先级 | `priority` | high/normal/low/none；none 显示“不分派” |
| 车辆 | `vehicleCode` | 未分派为 `—` |
| 当前位置 / 楼层 | `currentStation`、`currentLayer` | 跨层任务显示异层 |
| 等待/失败原因 | `waitReason` / `failReason` | 琥珀/红色文本，直接解释排队原因 |
| 创建/完成时间 | `createdAt`、`finishedAt` | 统一 Asia/Shanghai，毫秒 |
| ver | `version` | 乐观锁版本，用于并发提示 |

**筛选**：`status[]`（8 多选，带即时计数）、`priority[]`、`clientId`、`vehicleId`、`keyword`、`from/to`（必填，默认近 7 天）、`limit`。
**分页**：keyset（cursor + hasMore），`total` 为约数（`totalExact=false`）；列表底部“加载下一页”。
**空态/错误态**：无结果展示空态说明；接口错误展示 `code + traceId` Toast。

### 5.2 详情抽屉（四段）

| 段 | 内容 | 字段 |
| --- | --- | --- |
| 概要 | 状态、优先级、执行/指定车辆、当前站点与层、载具、创建/分派/完成时间、来源、等待/失败原因 | `status, priority, vehicleCode, requestedVehicleCode, currentStation, currentLayer, carrierNos, createdAt, dispatchedAt, finishedAt, origin, waitReason, failReason` |
| 动作序列 | 每个动作的类型、站点、楼层、状态、起止时间 | `actions[].seq/type/station/layer/status/startedAt/finishedAt` |
| 状态时间线 | 序号、from→to、来源、操作人、时间、原因；当前节点高亮 | `timeline[].seq/from/to/source/operator/at/reason` |
| 资源占用 | 类型、资源 ID、起止（未释放显示“占用中”） | `resources[].type/id/from/to` |
| 原始报文 | 折叠展示透传参数与协议字段 | `extPayload`（脱敏） |

时间线来源色：external 青、system 琥珀、vehicle 绿、manual 紫，与 `task_event.source` 一一对应。

### 5.3 操作与状态机守卫

| 操作 | 可用条件 | 成功副作用 | 失败返回 |
| --- | --- | --- | --- |
| 取消任务 | 仅 `wait` | `status=cancel`，`statusSeq+1`，写时间线、终态反馈、释放站点/路段/电梯/库位 | `RCS-3002`（非 wait，附当前状态）；`RCS-3001` 不存在 |
| 调整优先级 | 仅 `wait` | 队列按新值重排；`none` 不再分派但仍为 `wait`；前后值写时间线 | `RCS-3002` |
| 人工强制完成 | `dispatch/load/unload` | `status=finished_manual`，写人工介入节点与审计 | `RCS-3002` |
| 导出 | 任意筛选 | CSV（UTF-8 BOM），当前筛选结果，脱敏 | — |

- 三个按钮始终可见；不可执行时置灰 + `title` 原因 + 底部原因行（UI-003 判据 3）。
- 终态（finished/finished_manual/failed/cancel）不可再变更（SCH-007）。
- 跨层任务在概要中标注“跨层任务”，当前阶段与下一楼层取 `actions[].layer`（FLR-006）。

---

## 6. 地图编辑（UI-006 / MAP-003/004/006/009）

### 6.1 模式隔离

- 进入 `#/map-editor` 时顶部出现**琥珀色编辑横幅**：草稿编辑不执行真实调度、已发布版本保持运行、发布需二次确认并通过校验。
- 编辑态不渲染运行车辆（避免误操作），当前运行版本号常驻横幅右上。
- 退出编辑/切换路由时若草稿未保存，弹出二次确认；确认后才离开（UI-006 判据 3）。
- 顶部显示撤销步数 `n/50`、校验结果 `阻断/警告`、草稿版本 `draft vN`。

### 6.2 工具与建图闭环（MAP-004）

| 工具 | 操作 | 生成/变更 | 校验联动 |
| --- | --- | --- | --- |
| 选择/移动 | 点选查看属性；拖拽站点移动（0.5m 吸附） | `map_station.x/y` | 消除重复坐标 |
| 主干道 | 依次点击两个站点 | `map_edge{roadClass:main, direction:bidirectional, lengthM}` | 重合边、单向不连通 |
| 分支线 | 依次点击两个站点 | `roadClass:branch` | 同上 |
| 站点 | 点击空白 | 自动编号 `S{floor}-N{nn}`，按坐标归属区域 | 孤立/不可达 |
| 库位 | 点击站点 | 生成 `{area}-{seq:3}-01` 并绑定（一站点一库位） | 库位未绑站点 |
| 区域 | 拖拽矩形 | 新增区域（默认容量 20），可改容量/名称 | 区域边界交叉 |
| 删除 | 点选站点/边/区域 | 仅删草稿；边与库位级联 | 同步消除相关问题 |

**撤销/重做**：每次变更前压栈（上限 50 步），支持撤销/重做，Toast 显示剩余步数。
**批量属性**：选择工具下空白拖拽框选 ≥100 站点，一次提交区域/类型/通行车型，Toast 显示耗时（判据 ≤2s）。
**边属性**：方向（oneway/bidirectional）、等级、限速、代价权重、按车型可通行（MAP-011）。

### 6.3 静态校验（MAP-006 八类阻断）

| 编码 | 阻断类型 | 定位目标 |
| --- | --- | --- |
| MAP-001 | 孤立站点（无连接边） | station |
| MAP-002 | 不可达站点（本层主网 BFS 不可达） | station |
| MAP-003 | 重复坐标 | station |
| MAP-004 | 重合边 | edge |
| MAP-005 | 库位未绑站点 | location |
| MAP-006 | 电梯厅未绑电梯 | station |
| MAP-007 | 区域边界交叉 | area |
| MAP-008 | 单向边不连通 | edge |

警告项（不阻止发布，需勾选确认）：库位站点未编号、长边缺中间站点、区域未设容量。点击问题行 → 切楼层、选中对象、画布聚焦；结果面板显示扫描规模与耗时（判据 ≤10s）。

> 原型提供“修复演示阻断项”按钮，一键移除预置的孤立/重坐标站点并补齐容量，便于完整走通“校验 → 发布 → 回滚”演示；真实系统不提供该入口。

### 6.4 发布与在线变更（MAP-003 / MAP-009）

| 步骤 | 交互 | 接口 | 结果 |
| --- | --- | --- | --- |
| 1 | 点击“发布版本” | — | 未校验则先校验；有阻断则提示并跳“校验”页 |
| 2 | 发布弹窗（二次确认） | — | 展示当前版本、新版本号、阻断/警告、站点/边统计；填写变更摘要；警告需勾选 `force` |
| 3 | 确认发布 | `POST /maps/{id}/publish {versionNote, force}` | 成功返回 `versionNo/publishedAt/affectedVehicles/affectedTasks/validation`；失败 `409 RCS-3003` |
| 4 | 发布结果抽屉 | 同上响应 | 受影响车辆清单（standby/replanned + 说明）、受影响任务（rebind/failed + 原因）；提示 ≤3s 生效与审计 |
| 5 | 版本页回滚 | `POST /maps/{id}/rollback {versionNo}` | 二次确认；回滚后调度切快照，写审计 |

- 发布生成不可变快照，版本列表展示 `versionNo/publishedBy/publishedAt/changeSummary/validation/snapshotSha256`。
- 编辑删除/批量修改只作用于草稿，不影响已发布版本（UI-006 判据 2）。

---

## 7. 告警中心（UI-007 / NET-003/004/005）

### 7.1 页面结构

- **严重告警横幅**：存在 active 且 critical 时置顶常显（脉动），提供“立即处理”，普通用户不可关闭（NET-004）。
- **统计条**：未确认、严重、已确认、已屏蔽、启用规则数、等级图例。
- **列表**：等级、告警标题+详情、对象类型/ID、状态、次数、最近发生、处理人；默认按 `lastAt desc`。
- **筛选**：等级 4 多选、状态 4 多选、对象类型、关键字、时间范围；支持重置。
- **规则面板**：规则名/指标/比较符/阈值/持续时长/抑制窗口/等级/渠道/启停；点击行内编辑，保存立即生效并校验字段（`RCS-7001`）。

### 7.2 交互路径

| # | 操作 | 状态流转 | 接口/记录 |
| --- | --- | --- | --- |
| A1 | 收到 `alarm` 事件 | `— → active`，Toast ≤3s 即时提示，角标 +1 | WS `alarm`；列表自动增量刷新 |
| A2 | 一键确认 | `active → acked`，写 `ackedBy/ackedAt` | `POST /alarms/{id}/ack`；`alarm_event(action=ack)` |
| A3 | 关闭 | `active/acked → closed`，必填原因，写 `closedBy/closedAt/closeReason` | `POST /alarms/{id}/close`；审计（终态） |
| A4 | 屏蔽 | `→ suppressed`，窗口内不产生新告警但仍记录原始事件 | `POST /alarms/{id}/suppress {seconds}` |
| A5 | 通知失败重发 | `failed → sent`，attempts+1 | `POST /alarms/{id}/notify`（NET-004） |
| A6 | 跳转设备 | 进入监控并定位对象 | 路由 + `mapId/objectId` |
| A7 | 导出历史 | 当前筛选结果 CSV | `GET /alarms` 结果导出（UI-007 判据 3） |

**升级**：规则 `escalateSec` 到达后通知更高层级接收人，`alarm_event(action=escalate)`（NET-005）。
**抑制到期**：自动失效，期间原始事件保留。

---

## 8. 状态与枚举口径（唯一出处 `/api/v1/dict/enums`）

| 枚举 | 取值 | 数量 |
| --- | --- | --- |
| 任务状态 | wait, dispatch, load, unload, finished, finished_manual, failed, cancel | 8 |
| 任务类型 | wait, standby, load, unload, charge, scan, weight, modify_token, wait_count_down | 9 |
| 优先级 | high, normal, low, none | 4 |
| AGV 状态 | manual, idle, work, charging, offline, error, transition | 7 |
| 区域状态 | normal, locking, locked, clearing, disabled | 5 |
| 告警等级 | info, warn, error, critical | 4 |
| 告警状态 | active, acked, closed, suppressed | 4 |
| 电梯阶段 | call, door_open, enter_done, door_close, arrive, door_open_exit, exit_done | 7 |
| 库位状态 | free, occupied（内部 locked 不对外） | 2 |
| 资源类型 | robot, door, charger, conveyor, elevator, location, station | 7 |
| 资源控制动作 | free, occupied, lock, release | 4 |

**展示规则**：界面只输出协议值，中文仅作 label；不出现内部枚举直出（EXT-010）。时间统一 ISO 8601 `+08:00`，列表展示 `MM-DD HH:mm:ss`，详情展示毫秒。

---

## 9. 页面 → 接口依赖清单

| 页面 | 读取 | 写入/命令 |
| --- | --- | --- |
| 全局 | `GET /auth/profile`、`GET /overview`、`GET /dict/enums`、`GET /realtime/ticket`、WSS `/ws/v1` | — |
| 实时监控 | `GET /vehicles`、`GET /vehicles/{id}`、`GET /elevators`、`GET /areas`、`GET /resources`、`GET /realtime/snapshot` | `POST /vehicles/{id}/control`、`POST /areas/{id}/state`、`POST /elevators/{id}/manual` |
| 任务中心 | `GET /tasks`、`GET /tasks/{id}`、`GET /tasks/export` | `POST /tasks/{id}/cancel`、`POST /tasks/{id}/priority`、`POST /tasks/{id}/manual-finish` |
| 地图编辑 | `GET /maps/{id}/graph`、`GET /maps/{id}/versions`、`POST /maps/{id}/validate` | `PUT /maps/{id}/graph`、`POST /maps/{id}/publish`、`POST /maps/{id}/rollback` |
| 告警中心 | `GET /alarms`、`GET /alarms/{id}`、`GET /alarm-rules` | `POST /alarms/{id}/ack`、`/close`、`/notify`、`PATCH /alarm-rules/{id}` |

错误处理：BFF 字符串码统一映射为 Toast/字段提示（`RCS-1001/1002/2001/2002/2003/3001/3002/3003/4001/5001/6001/7001/9001/9002`）；危险操作失败必须保留原状态。

---

## 10. 验收判据自查（UI 域）

| 条目 | 原型对应 | 状态 |
| --- | --- | --- |
| UI-001 判据 1/2/3 | 四选择器切换、连接胶囊三态、按权限渲染导航 | 原型可验证（1s/订阅逻辑为前端模拟） |
| UI-002 判据 1 | 480 台同屏 Canvas + HUD 帧率 | 原型实测 50–60fps；500 车压测留待真实后端 |
| UI-002 判据 2 | 图层开关独立生效 | 已实现 |
| UI-002 判据 3 | 车辆/电梯/区域抽屉不离开视图 | 已实现 |
| UI-002 判据 4 | 拥堵路段颜色 + 车数标注 | 已实现（前端聚合，后端可替换为锁占用率） |
| UI-003 判据 1 | keyset 分页 + 时间范围必填 + 默认倒序 | 已实现（10 万条性能待后端压测） |
| UI-003 判据 2 | 时间线与 task_event 字段一一对应，含 source/operator | 已实现 |
| UI-003 判据 3 | 不可执行操作置灰 + 原因 | 已实现 |
| UI-003 判据 4 | 导出当前筛选 CSV | 已实现 |
| UI-006 判据 1/2/3 | 编辑横幅、发布二次确认、草稿隔离、退出提示 | 已实现 |
| UI-007 判据 1/2/3 | 实时 Toast、确认/关闭留痕、导出 | 已实现 |
| UI-011 判据 1/2 | 断线 4.5s 重连追平、3s 降级轮询与界面提示 | 已实现（事件为模拟） |

---

## 11. 与契约的对齐及已知偏差

| 项 | 契约 | 原型 | 处理 |
| --- | --- | --- | --- |
| 响应信封 | `{code, message, traceId, data, page}` | 一致（Mock 返回同结构） | 后续用 `bff-v1.yaml` 生成客户端替换 `src/mock/api.js` |
| 任务分页 | keyset，`total` 约数 | 一致（cursor 为页偏移的模拟） | 后端接入后改为真实 cursor |
| 实时通道 | WSS `subscribe/resume/degraded/snapshot` | 一致（定时器模拟） | 接入 `rcs-rt` 后替换 `src/mock/realtime.js` |
| 地图发布 | 阻断 `409 RCS-3003`；警告需 force | 一致 | — |
| 区域封锁 | 5 状态、≤3s 生效、清场进度 | 状态与配色一致；清场进度为静态值 | 接入 `GET /areas/{id}/vehicles` 后可展示实时进度 |
| 告警通知 | 渠道可配、失败可重发 | 一致（webhook-ops/wms 两类） | — |
| 500 车/10 万任务 | NFR 指标 | 仅渲染与分页路径验证 | 性能以压测报告为准，不以此原型判定 |
| 未覆盖页面 | 车辆/资源/设置/审计/联调 | 导航禁用 | 归后续迭代或他人交付 |

---

## 12. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 产品原型工程师 | 首版：4 个核心页面原型与交互说明，字段/状态/接口对齐 api-contract v1.0；覆盖编辑态隔离、校验发布回滚、实时通道降级、危险操作留痕 |
