# RCS v1.0 前端分支测试报告

- 被测分支：`trae/agent-frontend-v1`，commit `ec69c6a`（仅 `web/` 变更，`c79beac..ec69c6a` 共 19 个文件、+1726/−378）
- 后端/BFF 基线：`c79beac`（未改动）
- 契约与原型基线：`api-contract.md` v1.1、`data-model.md`、`scope-baseline.md`、`requirements.md`、`prototype/interaction-spec.md` v1.2
- 测试分支：`test/frontend-verify`（从 `ec69c6a` 检出，未修改实现代码）

## 1. 结论

**前端分支暂不通过，需回退修复后复测。** 六页面中实时监控、任务中心、告警、车辆、资源 5 个页面主流程通过；**地图编辑存在跨地图草稿污染（P0）**：切换地图后草稿不重载，保存直接失败、发布请求携带上一张地图的 graph，违反 UI-001「不跨地图串显」与 UI-006 编辑隔离。另有两项 P1 前端问题（全局契约降级标志、任务导出仅 50 行）和多处 P2 展示/降级提示问题。

后端基线相对契约 v1.1 的缺口（WS 封包与续传、告警 suppress/notify/export、发布 RCS-3005/affected、区域 confirm、电梯 action、车辆指令 params/confirm、字典 locked）按**阻塞项**登记，不计入前端失败，但前端替代降级多数可用，个别降级方式会掩盖后端未就绪状态。

渲染性能达标：WH-MAIN 2F / 439 车，35s 稳态平均 58fps、P95 60fps、最低 55fps，单帧 Canvas 绘制 3.48ms，无 <25fps 窗口（UI-002 判据 1 通过）；未严格达到全程 60fps。

## 2. 测试环境

| 项 | 值 |
| --- | --- |
| 宿主 | 5 vCPU 共享容器，Linux x86_64，Asia/Shanghai |
| 浏览器 | Chrome 157.0.8103.38（CDP :9222，单一应用标签页） |
| 前端 | Vite 6.4.6 dev server `http://127.0.0.1:5273`，Vue 3.5.x，`npm run build` 通过 |
| 后端 | Go 1.25.1，`rcs-api :8080`、`rcs-rt :8081`、`rcs-ext :8082`、`rcs-vgw :8083`、`rcs-sched :8084`、`rcs-worker` |
| 数据库 | PostgreSQL **17.6**（基线要求 15；容器无 15，已登记环境偏差），库 `rcs`，migrate + seed（5 地图 / 584 车 / 972 任务 / 54 告警） |
| 缓存 | Redis **8.0.2**（基线要求 7；appendonly no，maxmemory 512mb） |
| 认证 | 演示账号 `ops.wang / Rcs@12345`，role=ops |

环境偏差说明：PG 17 / Redis 8 对 BFF 行为、Stream 语义与性能有潜在影响，正式验收应在 PG 15 + Redis 7 独占环境复测；本报告结论以功能与契约一致性为主。

## 3. 执行命令

```bash
# 基线
git fetch origin 'refs/heads/*:refs/remotes/origin/*' --depth=50
git checkout -b test/frontend-verify ec69c6a
git diff --stat c79beac..ec69c6a          # 仅 web/，19 文件

# 依赖与构建
cd web && npm install && npm run build    # 通过
go build -o bin/ ./cmd/...                # 通过

# 数据与服务
go run ./cmd/rcs-migrate                  # OK
RCS_SEED_FORCE=1 go run ./cmd/rcs-seed    # 5 地图 / 584 车 / 972 任务 / 54 告警
./bin/rcs-{api,rt,ext,vgw,sched,worker}   # 六个进程全部 healthz=200
npm run dev                               # http://127.0.0.1:5273

# 浏览器验收（Playwright Core 连接本机 Chrome CDP）
node /tmp/pw/{survey,ui1..ui9,perf}.mjs
```

说明：自动化脚本为临时测试夹具，位于 `/tmp/pw`，未提交仓库；截图存于 `/tmp/pw/page-*.png`、`perf.png`。

## 4. 六页面验收

### 4.1 实时监控 `#/monitor` — 通过

| 检查点 | 结果 |
| --- | --- |
| 默认地图/楼层 | WH-MAIN / 2F，KPI 在线 475/500、作业 303、活跃任务 80、活跃告警 17～18、WS 551 msg/s |
| 地图切换 ≤1s | 切到 LINE-A 实测 155ms，KPI 34/34，无跨图车辆残留 |
| 本层渲染 | 2F 439 台；1F 15 台、3F 10 台按层隔离 |
| 车辆抽屉 | 画布点击 AGV-411 打开抽屉：状态/电量/位置/令牌/协议/心跳/任务/7 类指令，未离开当前视图（UI-002 判据 3） |
| 图层开关 | 关闭/开启「车辆位置」均生效、无异常；HUD 55～60fps（UI-002 判据 2） |
| 车辆过滤 | 「离线」筛选后 HUD 渲染台数下降；清空恢复 |
| 区域状态 | 2F 空态明确（种子缺口，见 §8）；切 1F 显示 A1/A2/A3，封锁→清场 0%→恢复成功，原因写审计（ARE-004） |
| 电梯 | E1 抽屉展示 servedFloors/门态/方向/通信态/七阶段；手动呼梯成功 |
| 拥堵/事件流 | 拥堵面板与实时事件流有数据；无控制台错误 |
| WS 状态 | 顶栏「WS 已连接」，断线时「降级轮询 · 3s」（UI-011 判据 2） |

### 4.2 任务中心 `#/tasks` — 部分通过（导出失败）

| 检查点 | 结果 |
| --- | --- |
| 列表/分页 | 首屏 50 行，cursor 续页后 100 行；默认 createdAt desc；字段含 8 状态、外部 ID、类型、优先级、车辆、位置/楼层、waitReason/failReason、时间、ver |
| 筛选 | status=wait 后 12 行且状态全为「等待」（运行中数量实时变化）；关键字 `WMS-T-20261217-0437` 精确命中 1 行 |
| 详情四段 | 概要 / 动作序列 / 状态时间线（含 source/operator/reason）/ 资源占用 / 原始报文均存在 |
| 状态机守卫 | load 状态「取消/调整优先级」置灰，title 给出 RCS-3002 原因；「人工强制完成」可用 |
| 取消 | wait 任务取消成功 → cancel，写 task_event/反馈 |
| 调优先级 | wait 任务 high 调整成功，详情 priority=high |
| 导出 | 触发 `GET /tasks/export`，得到 `rcs-tasks.csv`，但**仅 51 行（表头+50）**，与「导出当前筛选结果 336/714 条」不符；无 UTF-8 BOM；见 FE-003 |
| 空态/错误态 | 空结果显示「当前筛选无任务」，无白屏 |

### 4.3 地图编辑 `#/map-editor` — 失败（P0）

| 检查点 | 结果 |
| --- | --- |
| 编辑横幅/模式隔离 | 琥珀横幅、运行版本 v1、撤销 0/50，编辑态不渲染车辆 |
| 静态校验 | WH-MAIN 0 阻断 0 警告，耗时 1ms；人工注入孤立站点后显示 `MAP-E01` + 多条 `MAP-E02`，分级/定位正常（C-10 归一化生效） |
| 阻断发布 | 阻断 38 项时点「发布版本」被拦截，未弹出发布确认（UI-006） |
| 发布 | CROSS-1 发布成功 v2，结果抽屉展示受影响车辆 8 / 任务 0，并明确提示「后端未返回 affected 明细，暂展示数量」 |
| 回滚 | 回滚入口存在；成功后 toast 硬编码「受影响车辆 9 台」（实际 8，见 FE-007） |
| **切换地图** | **失败**：从 WH-MAIN 切 CROSS-1 后草稿仍是 WH-MAIN；点「保存草稿」请求体 `mapId=WH-MAIN` 发往 `/maps/{CROSS-1}/graph`，返回 `RCS-1001 路径 mapId 与请求体不一致`；发布请求同样携带 WH-MAIN graph。切换后无法编辑/保存另一张地图（见 FE-001） |
| 版本列表 | 可打开，current 标记正确（重载后） |

### 4.4 告警中心 `#/alarms` — 通过（P2 展示问题）

| 检查点 | 结果 |
| --- | --- |
| 列表/统计 | 52 行，按 lastAt desc；统计 active/critical/acked/suppressed/规则数正确；严重告警顶部横幅「立即处理」 |
| 详情三段 | 顶部概要 + `rule` + `logs[]` + `notify[]`（2 条通知记录）；后端 `rule` 为 null 时按规则列表回退 |
| 确认 | active → acked，写 ackedBy/At，alarm_event(action=ack)，重复确认幂等 |
| 关闭 | 原因 <2 字被前端拦截（RCS-1003 提示）；合法原因 → closed，写审计 |
| 屏蔽 | 契约 body `{durationSec,reason,confirm}` 先发，后端 400 RCS-1001 后自动降级 `{seconds}`，30min 屏蔽成功，详情转 suppressed |
| 通知重发 | 契约 `{channelIds,reason}` → 后端 400 后降级 `{channel}`，重发成功；成功 toast 渠道名显示 `undefined`（FE-004） |
| 导出 | `GET /alarms/export` 实际 500 RCS-9001（被 `/alarms/{id}` 捕获），前端回退本地 CSV（BOM 正确、53 行），toast 明确标注“服务端未实现”；本地表头为中文，与 C-13 英文列名有差异（P3） |
| 规则 | 规则面板 7/8 启用，可编辑保存 |

### 4.5 车辆管理 `#/vehicles` — 通过

| 检查点 | 结果 |
| --- | --- |
| 列表 | 500/500，状态计数合计 500；状态/电量条/车型/位置/任务/心跳 |
| 筛选 | 离线 25 行；状态、车型、区域、关键字筛选可用；离线行显著标记 |
| 离线禁控 | 抽屉 7 个指令全部 disabled，并显示“离线/非 active 不可下发” |
| 指令 | 「去待命」：先发契约 `{command,params,confirm}` → 400 后降级 `go_home`，成功并提示“按兼容指令集下发，待 I-03 联调”；WS 回执 acked |
| 实时性 | 状态/电量随 WS 更新（心跳 3s 前），≤2s 判据可观测 |

### 4.6 资源管理 `#/resources` — 通过（数据缺口）

| 检查点 | 结果 |
| --- | --- |
| 分类 | 全部 5 = 电梯 2 + 充电桩 3 + 自动门 0 + 滚筒线 0；四类 tab 可切换 |
| 电梯 | 来自 `/elevators`，电梯行跳转监控并定位 |
| 充电桩 | 3 条，强制释放成功并写审计；异常高亮/跳告警入口存在 |
| 空态 | 自动门/滚筒线 0 条显示空表，无白屏（种子缺口，非前端缺陷） |

## 5. 真实 BFF 联调与契约核对

| 场景 | 前端请求/处理 | 后端实际 | 判定 |
| --- | --- | --- | --- |
| 任务分页 | `data[]` + 顶层 `page.nextCursor/hasMore` | 正确；total 714（场景过滤后 336），wait 20 | 通过 |
| 任务筛选 | status/priority/clientId/vehicleId/keyword/from/to | 生效；非 wait 取消返回 409 RCS-3002 | 通过 |
| 任务导出 | `GET /tasks/export` 当前筛选 | 仅 50 行（limit 2000 被 store 夹到 50），无 BOM | **失败 FE-003 / BE-010** |
| 区域 mapId+confirm | 先发 `{mapId,state,reason,confirm:true}`，RCS-1001 后降级去掉 confirm | 后端 `DisallowUnknownFields` 拒绝 confirm；无服务端二次确认校验 | 前端降级通过；**后端阻塞 BE-004** |
| 电梯 action | 先发 `{action,floor,reason,confirm}`，RCS-1001 后降级字段 patch | 仅接受 state/doorState/direction/phase/currentFloor，无 action 语义/响应契约 | 前端降级通过；**BE-005** |
| 车辆指令 | 先发 `{command,params,confirm}`，RCS-1001 后降级旧指令集 | 仅 pause/resume/stop/cancel_task/go_home/clear_fault/charge | 前端降级通过；**BE-006** |
| 告警 suppress | 先 `{durationSec,reason,confirm}`，再 `{seconds}` | 仅 `{seconds}`；无 `alarm.suppressed_until` 列、无到期恢复 | 前端降级通过；**BE-002** |
| 告警 notify | 先 `{channelIds,reason}`，再 `{channel}` | 仅 `{channel}`；详情 notify 用 `channel` 字段 | 降级通过；toast undefined（FE-004） |
| 告警 export | `GET /alarms/export` | 路由被 `GET /alarms/{id}` 捕获 → 500 RCS-9001 | 前端本地 CSV 降级明确；**BE-002** |
| 地图发布-警告 | force=false → 识别 RCS-3002+“警告”提示勾选 force | 返回 409 **RCS-3002**（契约应为 RCS-3005） | 前端提示正确；**BE-003** |
| 地图发布-阻断 | 校验有阻断时前端拦截 | 直接调用返回 409 RCS-3002（契约应为 RCS-3003） | 前端拦截；**BE-003** |
| 发布 affected | 有明细则渲染，否则标注数量 | 响应无 `affected.vehicles/tasks` | 前端明确降级；**BE-003** |
| 地图校验码 | `MAP-001..008` 归一为 `MAP-E01..E08`，`kind` 按数组分级 | 返回 `{code,kind:中文,target,floorId}`，无 `valid/draftVersion/stats` | 前端兼容通过；**BE-003** |
| 字典 | 读 `data.enums` 对象结构，过滤 locked | 返回 `{enums,cn,maps,scenes,vehicleTypes}`，`locationStatus` 仍含 `locked` | 前端兼容；**BE-007** |
| 设置/审计/对接 | 导航占位「系统设置（BFF 未就绪）」 | `/config`、`/audit`、`/clients`、`/locations`、`/scenes`、`/vehicle-types`、`/algorithms`、`/elevators/{id}/trips`、`/areas/{id}/vehicles` 均 404 | 已登记缺口（UI-009） |

审计核对（PG `rcs.audit_log`）实测写入：`area.state`(4)、`elevator.manual`(2)、`map.publish`(2)、`map.rollback`(1)、`alarm.ack/close/suppress`、`vehicle.control`、`resource.release`；留痕链路可用。

## 6. WS 实时通道

| 用例 | 结果 |
| --- | --- |
| 连接/hello | 真实服务 hello 仅 `{type,serverTime,protocol,user}`，**缺 connectionId/heartbeatSec**；前端按默认 25s 处理，不报错 |
| 快照 | subscribe 后返回全量 snapshot（500 车 + 任务/告警/资源/电梯 + overview），前端整体替换 |
| event | 真实服务封包 `{type:"event",event:{eventId,type:"vehicle.telemetry",mapId,occurredAt,payload}}`；前端归一 topic=type、data=payload，位置/状态更新正常 |
| batch | 真实服务不发 batch；Mock 服务发 batch 后前端正确逐条入队（修正封包后验证） |
| degraded | Mock 下发 `degraded(queue_overflow,3000ms)` → 停止 WS、3s 轮询、顶栏「降级轮询 · 3s」；但 onclose 将 reason 覆盖为 `ws_unavailable`（FE-005） |
| 去重 | Mock 连发 `e1,e1` 与 batch `e2,e2,e3`：eventSeq=3，feed 分别记录 x21/x23/x25，重复 x22/x24 未应用（lastEventId 去重通过） |
| 订阅兼容 | 仅发契约 `{type,mapId,topics,lastEventId}` 时真实服务 0 帧；因前端双写 `action/mapIds` 才可用 → **BE-001 I-01** |
| resume | 重连时前端发送 `{type:"resume",mapId,lastEventId}` 与 subscribe.lastEventId；真实服务忽略 resume，不按游标重放 |
| 断线降级/重连 | 停止 rcs-rt：前端 polling，chip 正确；重启后回 ws 并弹「实时通道已恢复 · 追平 0 条」 |
| 续传 | `eventId` 形如 `evt-142019.555708-7ohk2f`，不是 Redis Stream ID；REST `since=evt-…` 无法续传，前端回退全量快照（lastEventId 被清空），toast「追平 0 条」与实际不符（FE-006 / BE-001） |
| 跨实例/停机增量 | rt 停止期间无人消费 `ev:*` 写 `rt:stream`；重启后 consumer 从 `$` 开始，停机期间增量不可回放，UI-011 判据 1「断线 ≤5s 追平且无丢失」未满足（后端阻塞） |

`/realtime/snapshot?since=` 轮询请求实际发出（3s 周期），但游标非法时走全量快照；降级模式页面不会“伪实时”，位置来自 DB 快照。

## 7. 渲染性能（WH-MAIN 2F / 439 车，35s 稳态）

方法与前端验收报告一致：`MapCanvas` 每 600ms 记录 rAF FPS 与单帧绘制耗时，读取 `window.__rcsPerf.summary(35)`；预热 5s，单标签页，5 vCPU 共享容器。

| 指标 | 实测 | 目标 |
| --- | --- | --- |
| 平均 FPS | **58** | 60（目标）/ ≥25（UI-002 验收） |
| P95 FPS | **60** | 60 |
| 最低 FPS（窗口） | **55** | — |
| 原始样本最低 | 47（1/67 <55，0/67 <25） | ≥25 |
| 单帧 Canvas 绘制耗时 | **3.48ms** | 60fps 预算 16.7ms |
| 渲染车辆 | 439（地图总 500） | 440～500 |
| 结论 | UI-002 ≥25fps **通过**；60fps 未严格达成（平均 58） | 建议独占图形环境复测 |

## 8. 缺陷与阻塞清单

### 8.1 前端失败项（回退 `trae/agent-frontend-v1`）

| ID | 级别 | 现象 / 复现 | 期望 | 影响 |
| --- | --- | --- | --- | --- |
| FE-001 | **P0** | 打开 `#/map-editor`（WH-MAIN）→ 顶部切 CROSS-1 → 点「保存草稿」：请求 `/maps/{CROSS-1}/graph`，body `mapId=WH-MAIN`，返回 `RCS-1001 路径 mapId 与请求体不一致`；「发布版本」同样携带 WH-MAIN graph 并成功写入 CROSS-1 | 切换地图后重载 draft/versions，或在加载完成前禁止编辑/发布；请求 mapId 必须与路由一致 | UI-001 跨地图串显、UI-006 编辑隔离；存在把 A 图内容发布到 B 图的风险（后端 publish 未校验 graph.mapId） |
| FE-002 | **P1** | 任一契约写接口返回 RCS-1001 后，模块级 `legacyBackend=true` 对所有接口永久生效：先做区域封锁，再呼梯，网络记录中电梯只发 legacy patch，不再尝试契约 `{action,floor,confirm}` | 按端点/能力分别协商降级，不共享全局标志 | 掩盖 I-03/I-06/I-07 后端就绪状态；契约验收结论不可信 |
| FE-003 | **P1** | 任务中心默认筛选 336 条（API 714），点「导出当前筛选」得到 51 行 CSV（表头+50），toast 仍称“当前筛选结果”；无 BOM | 导出全部筛选结果，或明确提示仅导出前 N 行并分页/异步 | UI-003 判据 4；数据交付不完整 |
| FE-004 | P2 | 告警「通知重发」成功 toast：`undefined · 已写入 notify_record`（后端返回 `channel`，前端只读 `channelName/channelId`） | 回退读取 `n.channel` | 操作回执信息缺失 |
| FE-005 | P2 | mock 下发 `degraded(reason=queue_overflow)` 后，onclose 覆盖 reason，`rt.reason=ws_unavailable` | 保留服务端 degraded 原因 | 降级原因不可诊断 |
| FE-006 | P2 | rcs-rt 停机 8s 后重启，toast「已从 lastEventId 续传，追平 0 条」；实际 since 游标非法已清空并走全量快照 | 区分“快照恢复”和“增量续传”，展示真实追平条数 | UI-011 判据 1 的证据误导 |
| FE-007 | P3 | 地图回滚成功 toast 固定「受影响车辆 9 台」，响应实际 `affectedVehicles=8` | 使用响应字段 | 回执数据错误 |
| FE-008 | P3 | 告警本地导出 CSV 表头为中文，与 C-13 约定列名（alarmId, level, …）不一致 | 与服务端/契约列名一致 | 对接方解析差异 |

### 8.2 后端阻塞项（不判前端失败，按契约登记）

| ID | 级别 | 缺口 | 影响 |
| --- | --- | --- | --- |
| BE-001 | 高 | WS I-01/I-02/I-08：订阅只认 `action/mapIds`；事件为 `{type:event,event:{type,payload}}` 而非 `{topic,data}`；无 batch/degraded/resume 重放；hello 缺 connectionId/heartbeatSec；`eventId` 非 Stream ID，REST since 不可用；rt 停机期间不写 `rt:stream` 且重启从 `$` 起读 | UI-011 判据 1 无法满足（跨实例/停机增量丢失）；前端靠双写与全量快照兜底 |
| BE-002 | 高 | 告警 C-02/C-03/C-13：suppress 仅 `{seconds}`、无 `alarm.suppressed_until` 列与到期恢复；notify 仅 `{channel}`；`GET /alarms/export` 被 `{id}` 路由捕获返回 500；详情 `rule=null`、notify 用 `channel` 字段 | 屏蔽状态不可持久化恢复、导出必须前端本地兜底 |
| BE-003 | 高 | 地图 C-04/C-10/C-12：警告未确认返回 RCS-3002（应 RCS-3005）、阻断返回 RCS-3002（应 RCS-3003）；发布响应无 `affected` 明细；校验码仍为 `MAP-001..008`、issue 结构 `{kind:中文,target}`、无 `valid/draftVersion/stats`；publish 不校验 graph.mapId 与路径一致性 | 前端需兼容映射；发布错图无服务端防线 |
| BE-004 | 中 | 区域 body 拒绝 `confirm`（DisallowUnknownFields），未强制服务端二次确认 | 契约 C-06 未落地 |
| BE-005 | 中 | 电梯 manual 仅字段 patch，无 `{action,floor,reason,confirm}` 语义与契约响应 | 契约 C-05 未落地；人工呼梯/放行语义缺失 |
| BE-006 | 中 | 车辆 control 拒绝 `params/confirm`，仅旧 7 指令，无 timeoutMs/三态 ack 契约 | I-03 未落地 |
| BE-007 | 低 | 字典结构为 `{enums,cn,maps,scenes,vehicleTypes}`，`locationStatus` 含内部 `locked`；无 ETag | C-09/I-05 未落地 |
| BE-008 | 中 | `/config`、`/audit`、`/clients`、`/locations`、`/scenes`、`/vehicle-types`、`/algorithms`、`/elevators/{id}/trips`、`/areas/{id}/vehicles`、点位映射均 404 | UI-009 及区域/电梯详情能力阻塞 |
| BE-009 | 中 | 种子数据：`map_area` 主键 `(map_id,area_id)` 与跨楼层重复区域 ID 冲突，5 张地图各只落 3 条 1F 区域，2F/3F 无区域；资源每图仅 3 个充电桩，无自动门/滚筒线；5 张地图 graph 为同一模板 | 监控 2F 区域空态、资源四类无法全覆盖；UI-005/UI-002 数据验收受限 |
| BE-010 | 低 | 任务导出 limit>200 被夹到 50、无 BOM | 导出不完整（与 FE-003 共同导致） |

## 9. 范围与已登记缺口判定

| 项 | 判定 |
| --- | --- |
| UI-009 系统设置 | **未实现**：导航保留「系统设置（BFF 未就绪）」占位，`/config`、`/audit`、`/clients` 均未落地；属后端未就绪的登记缺口，不判前端失败，但 v1.0 P1 验收未闭环 |
| 后端 delta（I-01～I-08 / B.2） | 全部仍存在，作为阻塞项登记；前端已做双写/双读/降级处理，但存在 FE-002 全局标志与 FE-006 误导性回执 |
| 种子数据缺区域/资源/模板地图 | 登记为环境/数据缺口，前端空态与筛选行为正确，不计前端失败 |
| C-12 graph diff | 前端仍提交完整 graph，后端也接受完整 graph；`changes` 增量保存未实现，按计划后续跟进 |
| 60fps 目标 | 平均 58、P95 60，未严格 60；UI-002 ≥25fps 硬指标通过，建议独占图形环境复测 |
| 500 车 2F | 实测 439 台（种子 2F 车辆数），地图总 500；满足 440～500 区间下沿附近，建议补种子或压测注入到 480+ 复测 |

## 10. 复测建议（退出标准）

1. 修复 FE-001：地图切换强制重载 graph/versions，保存/发布前校验 `draft.mapId===app.mapId`；补浏览器用例“切图→保存→发布”。
2. 修复 FE-002：契约降级标志按接口维度维护；补“先区域失败→再电梯/车辆”顺序用例。
3. 修复 FE-003/BE-010：导出全量筛选结果或明确上限；补 200/2000/超限用例与 BOM 校验。
4. 修复 FE-004～FE-008 的展示与回执文案。
5. 后端按 BE-001～BE-007 落地后，复跑 WS 续传（跨实例/停机）、告警 suppress 到期恢复、发布 RCS-3005/affected、区域 confirm、电梯 action、车辆 params/confirm、字典 locked。
6. 在 PG 15 + Redis 7、独占图形环境复测 35s FPS 与 500 车 2F 场景；复测前重置种子数据。

## 11. 测试数据变更说明

本次联调对演示数据做了可回退变更：CROSS-1 发布 v2/v3 后回滚至 v2；WH-MAIN 草稿注入孤立站点后已删除并校验 0 阻断/0 警告（draftVersion 3）；告警 1 条 ack、1 条 suppress、1 条 close；任务 1 条 cancel、1 条 priority=high；资源 CHG-S1-301 强制释放。正式复测前建议 `RCS_SEED_FORCE=1 make seed` 重置。
