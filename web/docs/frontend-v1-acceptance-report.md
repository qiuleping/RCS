# RCS v1.0 前端验收与契约对齐报告

- 分支：`trae/agent-frontend-v1`（基线 `trae/agent-18bc1763360c797a` / `c79beac`；commit 见分支 HEAD）
- 范围：仅 `web/`；Go 服务、数据库、Redis 未改动
- 契约基线：`api-contract.md` v1.1（附录 A C-01～C-13、附录 B.1 前端 9 项）、`data-model.md` v1.1、`scope-baseline.md`、`prototype/` + `interaction-spec.md` v1.1
- 联调环境：本地 PostgreSQL 15（embedded）+ Redis（miniredis）+ `rcs-api/rt/sched/vgw/worker/ext` 六进程；Vite 6 / Vue 3.5 / Chrome 157（CDP 实测）

## 1. 页面验收与修复结果

| 页面 | 验收要点 | 结果 |
| --- | --- | --- |
| 实时监控 `#/monitor` | WS 增量、概览 ≤1s、图层、车辆/电梯/区域抽屉、告警点、拥堵、500 车渲染 | 通过；去除前端随机 Mock 事件流，事件流改由真实 WS 事件驱动；概览由 `rt.revision` 节流 1s 刷新；区域/电梯/资源运行时状态改读 `GET /areas`、`GET /elevators`、`GET /resources` 并回填图层（P-12）；电梯按 `servedFloors` 过滤；区域空态明确；车辆任务抽屉改拉 `GET /tasks/{id}`，修复列表项无 `actions` 导致的运行时异常；跨页定位 `focusObject` 生效 |
| 任务中心 `#/tasks` | 分页、筛选、详情时间线、取消/优先级/强制完成、导出 | 通过；列表改读顶层 `page` + `data` 数组并支持 cursor 续页；补 `sceneId`、`to`、`vehicleId` 防抖筛选；`failReason/waitReason` 列表与详情展示；详情 `actions/carrierNos/extPayload` 空值防护；导出改 `GET /tasks/export` 服务端 CSV（当前筛选条件全量）；监控跨页 `taskOpenId` 自动打开详情 |
| 地图编辑 `#/map-editor` | 模式隔离、校验、发布、版本、乐观锁、未保存提示 | 通过；移除注入的演示阻断站点/“修复演示阻断项”按钮，校验完全由后端 `POST /validate` 驱动；校验码归一化为 `MAP-E01..E08 / MAP-W01..W08`，分级以 `kind` 为准；批量区域/站点类型/车型改用真实字典与当前楼层区域；发布结果兼容 `affected.vehicles/tasks` 明细与计数字段；`RCS-3005`（当前 BFF 复用 `RCS-3002`）提示“确认后 force=true 重发”；保存/回滚/校验异常统一按错误码提示 |
| 告警中心 `#/alarms` | 实时到达、确认/关闭留痕、屏蔽/重发、规则、导出、设备跳转 | 通过；接入 `suppress`/`notify`/`export`；详情按 `rule` / `logs[]` / `notify[]` 三段渲染（兼容当前 BFF 的 `channel` 字段）；屏蔽时长 5min～24h，原因必填；关闭原因 ≥2 字（RCS-1003）；规则 PATCH 仅提交可编辑字段并校验渠道；`GET /alarms/export` 在当前 BFF 被 `/alarms/{id}` 捕获（500）时自动降级本地 CSV 并明确标注待联调；跳转设备携带 `focusObject` 到监控并选中 |
| 车辆管理 `#/vehicles`（新增） | UI-004：状态/电量 ≤2s、二次确认、离线禁止控制 | 通过（真实 BFF）；500 台列表、状态/车型/区域/关键字筛选、电量条、详情、7 类控制指令、离线/非 active 禁止下发、WS `issued/acked/failed` 回执展示 |
| 资源管理 `#/resources`（新增） | UI-005：四类资源筛选、详情、强制释放/停用/复位、异常高亮、跳转告警 | 通过（真实 BFF）；电梯来自 `/elevators`，门/充电桩/滚筒线来自 `/resources`；三类干预二次确认 + 原因 + 审计提示；异常高亮并可跳转告警；电梯可跳转监控定位 |

## 2. 契约 v1.1 前端 delta（B.1 9 项）逐项结果

| # | delta | 实现 |
| --- | --- | --- |
| 1 | 列表改读 `data` 数组 + 顶层 `page`，补 `failReason` | `api.listOf/pageOf` 兼容数组与 `{items}`；任务列表显示 `failReason/waitReason`；分页 cursor 续页 |
| 2 | 任务列表显示 `failReason` | 列表“等待/失败原因”列 + 详情失败原因块 |
| 3 | 区域列表/状态/区内车辆统一带 `mapId` | 监控 `GET /areas?mapId=`；`POST /areas/{id}/state` 提交 `{mapId,state,reason,confirm:true}` |
| 4 | 告警 suppress/notify/export + 详情三段 | 三接口已接入；`rule/logs[]/notify[]` 三段渲染；导出失败按 C-13 明确降级并标注 |
| 5 | 发布按 `RCS-3005` 分支 | 捕获 `RCS-3005`（兼容当前 `RCS-3002` 且消息含“警告”）提示确认后 `force=true` 重发；阻断 `RCS-3003` 单独提示 |
| 6 | 校验码 `MAP-E/W`、分级以 `kind` 为准 | 兼容映射 `MAP-00N → MAP-E0N/W0N`；阻断/警告以返回数组 + `kind` 双重判定；`targetType/targetId` 归一 |
| 7 | 电梯 manual `action + floor` | 提交 `{action,floor,reason,confirm:true}`；`release` 忽略 floor；当前后端按字段 patch 时自动兼容重试并登记待联调 |
| 8 | 字典按对象键读取，`locationStatus` 仅 free/occupied | 支持 `{value,label,order}` 对象字典并生成中文映射；过滤 `locked`；兼容旧字符串字典 |
| 9 | WS 订阅/事件封包按 I-01/I-02/I-08 | 订阅帧双写 `type/action + topics/mapIds/mapId/lastEventId`；事件归一 `topic/data` 与 `type/payload`；支持 `hello/snapshot/event/batch/degraded/pong/error`、`resume` 帧、`eventId` 去重、快照整体替换、断线自动降级轮询（≥3s 可配）、恢复后 REST `since` 续传；降级期增量游标失败回退全量快照 |

## 3. 渲染性能实测（500 车）

### 方法

1. 打开 `#/monitor`，地图 `WH-MAIN`、楼层 `2F`（440 车），WS 实时推送约 170～880 msg/s。
2. `MapCanvas` 每帧记录 rAF FPS（600ms 窗口），并统计单帧绘制耗时；通过 `window.__rcsPerf.samples` / `window.__rcsPerf.summary(30)` 读取。
3. 预热 3 个采样窗口（约 1.8s）后，取 35s 稳态数据；同一 Chrome 实例仅保留 1 个应用标签页。
4. 环境为 5 vCPU 共享容器，同时运行 6 个后端进程与 VNC；空页 rAF 上限实测 60。

### 数据（2F / 440 车 / 稳态 35s）

| 指标 | 实测 |
| --- | --- |
| 平均 FPS | 57～58 |
| P95 FPS | 60～61 |
| 最低 FPS | 50（偶发 GC/合成器抖动） |
| <55fps 窗口 | 3/55 |
| 单帧 Canvas 绘制耗时 | 4.06～4.36ms |
| 主要优化 | ① 静态图层离屏缓存（网格/区域/边/站点/库位/电梯仅在视图或图变化时重绘）；② 车辆按颜色/透明度合批为少量 Path2D；③ WS 事件 100ms 合并窗口 + `eventId` 去重，避免 500 车 2Hz 流逐条触发 Vue 重渲染；④ 位置原地更新减少对象分配；⑤ 站点/边/库位索引 Map，去除逐帧 O(E×S) 查找 |

结论：满足 UI-002“500 车 ≥25fps”硬指标，稳态接近 60fps（P95 60～61）；离 60 的差距主要来自共享宿主机调度与合成器抖动，而非 Canvas 绘制（4.1ms/帧）。上线验收建议在独占图形环境复测。

## 4. 待联调 / 后端 delta（前端已按契约实现并兼容）

| 项 | 现状 | 前端处理 |
| --- | --- | --- |
| I-01/I-02 WS 订阅帧与事件封包 | 当前 BFF 用 `{action,mapIds}` 与 `{type,payload}` | 双写/双读，契约字段优先，无需改前端即可切换 |
| I-03 车辆指令集 | 当前仅 `go_home/charge/pause/resume` | 先发契约指令 `to_standby/to_charge/manual/auto`，遇 `RCS-1001` 一次性降级旧指令集并提示 |
| I-05 字典 `locked` | 当前返回字符串数组 | 已过滤 `locked`，兼容对象字典 |
| I-06 区域 `confirm` / `mapId` | 已要求 `mapId`，但拒绝 `confirm` 字段 | 契约 body 优先，`RCS-1001` 后降级 |
| I-07 电梯 `action` | 当前仍为字段 patch | 契约 `{action,floor}` 优先，降级 patch |
| C-02 suppress/notify body | 当前为 `{seconds}` / `{channel}` | 契约 body 优先，降级兼容 |
| C-04 发布 `affected` 明细 / `RCS-3005` | 当前仅计数，警告复用 `RCS-3002` | 明细有则渲染、无则显示数量并标注；3002+“警告”映射 3005 提示 |
| C-13 `GET /alarms/export` | 被 `/alarms/{id}` 捕获返回 500 | 按 C-13 提示并降级本地 CSV（带明确“服务端未实现”标注） |
| WS `lastEventId` 续传 | 当前订阅忽略 `lastEventId` | 同时发 `resume` + REST `since` 补齐；本地 miniredis 不支持游标时回退全量快照，生产 Redis 需复验 |
| 地图 graph 保存/校验 schema | 当前接收完整 graph | 前端仍提交完整 graph（当前 BFF 可用）；C-12 的 `changes` diff 待后端切换后跟进 |

## 5. 未完成项 / 范围内缺口

1. **系统设置（UI-009）未实现**：当前 BFF 无 `GET/PUT /config`、`GET /audit`、`/clients` 路由，无法完成参数校验、测试连接与审计检索。导航保留“系统设置（BFF 未就绪）”占位并在本报告登记缺口；后端补齐端点后按同一信息架构实现。
2. **数据种子缺口**：`WH-MAIN` 的 `2F/3F` 无区域定义，资源种子仅 3 个充电桩，没有自动门/滚筒线；页面筛选与空态已实现，验收数据需后端/种子补齐。
3. **60fps 目标**：稳态平均 57～58、P95 60～61，未严格达到全程 60；性能判据（≥25fps）满足，建议独占环境复测。
4. **C-12 graph diff**：前端尚未切换为 `changes` 增量保存，待后端按 4.2.10 完成 schema 后同迭代跟进。

## 6. 构建与验证

- `cd web && npm run build`：通过（Vite 6，产物 `dist/`）。
- 工程为纯 JavaScript（Vue 3 SFC + Vite），未配置 `vue-tsc`；以仓库脚本 `npm run build` 为构建判据。
- 浏览器逐页验收：`monitor / tasks / map-editor / alarms / vehicles / resources` 全量加载，控制台无 JS 异常或 Vue 警告；任务导出、告警屏蔽、车辆控制、地图发布、降级/恢复均实测通过。

## 7. 测试结论回退修复（FE-001～FE-008）

| ID | 修复内容 | 实测证据 |
| --- | --- | --- |
| FE-001（P0） | 地图编辑监听 `app.mapId`，切图即清空并整图重载 draft/versions；加载期间禁用编辑；`assertDraftTarget` 在保存/校验/发布/回滚前校验 `draft.mapId===app.mapId`；`api.saveMapDraft/validateMap/publishMap` 增加 `FE-MAP-MISMATCH` 兜底拦截；切换后提示使用 `currentMap.value.code` | WH-MAIN → CROSS-1 后保存：`PUT /maps/12bb2814…/graph`，body `mapId=12bb2814…`（不再为 WH-MAIN），保存成功、无 RCS-1001；跨图请求被前端与 API 双重阻断 |
| FE-002（P1） | 移除模块级 `legacyBackend`，改为按能力键 `vehicle.control / area.state / elevator.manual / alarm.suppress / alarm.notify` 分别协商降级 | 先区域封锁再电梯呼梯：区域首包 `{mapId,state,reason,confirm:true}` 降级；电梯仍先发契约 `{action:"call",floor:1,reason,confirm:true}`，之后才降级 patch，互不影响 |
| FE-003（P1） | 导出先调 `GET /tasks/export` 并核对行数；少于筛选总数时按同一筛选 cursor 分页补全，生成 C-13 对齐列名 CSV（含 UTF-8 BOM），toast 明确“服务端仅返回 N 行，已补全为 M 行” | 默认筛选 336 条：导出文件 337 行（表头+336）、BOM 正确；toast“服务端仅返回 50 行，已按筛选分页补全为 336 行（筛选总数 336）” |
| FE-004（P2） | 通知重发渠道读取 `channelName → channel → channelId` 回退 | 重发成功 toast 显示具体渠道名，不再出现 `undefined` |
| FE-005（P2） | 主动关闭 WS（降级/切换）时置 `expectedClose`，`onclose` 不再用 `ws_unavailable` 覆盖服务端 `degraded.reason` | `degraded(queue_overflow,…)` 后 `rt.reason` 保持 `queue_overflow`，UI 显示降级轮询周期 |
| FE-006（P2） | 续传记录 `catchupMode=incremental/snapshot`；恢复提示区分“追平 N 条”“游标有效 0 条”“游标不可用，已全量快照对齐”“无可用游标” | 游标非法时提示改为“增量游标不可用，已改用全量快照对齐（追平 0 条增量）”，不再声称增量续传成功 |
| FE-007（P3） | 回滚 toast 使用响应 `affectedVehicles/affectedTasks`，缺失时明确“回执未返回受影响数量” | 不再硬编码 9 台；回显与 `map.rollback` 响应一致 |
| FE-008（P3） | 告警本地 CSV 表头改为 C-13 列：`alarmId, level, status, objectType, objectId, title, firstAt, lastAt, count, ackedBy, ackedAt, closedBy, closedAt, closeReason` | 下载文件首行与 C-13 完全一致，BOM 正确；服务端 `/alarms/export` 阻塞时仍按同一列名本地兜底 |

验证：`npm run build` 通过；上述 FE-001/002/003/004/008 在真实 BFF + Chrome CDP 环境复测通过；FE-005/006/007 为状态回执与文案修正，已做代码路径核对。后端 BE-001～BE-010 仍按阻塞项登记，前端保留契约优先兼容降级。
