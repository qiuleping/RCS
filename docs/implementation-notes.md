# v1.0 实现说明与差异记录

本文记录第 6 步（脚手架 + 前后端核心功能）的落地范围、与设计文档的差异、验证结果和未完成项。

## 1. 已落地范围

### 1.1 进程脚手架

`rcs-ext` / `rcs-api` / `rcs-vgw` / `rcs-sched` / `rcs-rt` / `rcs-worker` 六个进程可独立编译、启动，共享 `internal/platform` 配置与连接；`cmd/rcs-migrate` 负责建库与迁移，`cmd/rcs-seed` 写入演示数据。

- 调度核心是任务状态的唯一写者；VGW 只模拟/接入车辆并发布领域事件；RT 消费事件并经 WS 推送；Worker 处理 outbox、外部回调与告警规则。
- 领域事件走 Redis Stream：`rcs:{env}:stream:ev:vehicle:{mapId}`、`rcs:{env}:stream:cmd:vehicle:{mapId}`；RT 地图流 `rcs:{env}:rt:stream:{mapId}`。
- WS 票据：`rcs:{env}:ws:ticket:{ticket}`（60s 一次性）；刷新令牌吊销：`rcs:{env}:auth:refresh:{jti}`；外部幂等：`rcs:{env}:idem:req:{clientId}:{reqId}`。

### 1.2 管理端 BFF

已实现并由前端页面使用：

- 认证：`POST /auth/login`、`POST /auth/refresh`、`POST /auth/logout`、`GET /auth/profile`
- 概览与字典：`GET /overview`、`GET /dict/enums`
- 地图：`GET /maps`、`GET|PUT /maps/{id}/graph`、`POST /maps/{id}/validate`、`POST /maps/{id}/publish`、`POST /maps/{id}/rollback`、`GET /maps/{id}/versions`、`GET /maps/{id}/stats`
- 车辆：`GET /vehicles`、`GET /vehicles/{id}`、`POST /vehicles/{id}/control`
- 任务：`GET /tasks`（keyset 分页 + 多维筛选）、`GET /tasks/export`、`GET /tasks/{id}`、`POST /tasks/{id}/cancel`、`POST /tasks/{id}/priority`、`POST /tasks/{id}/manual-finish`
- 告警：`GET /alarms`、`GET /alarms/{id}`、`POST /alarms/{id}/ack|close|suppress|notify`、`GET /alarm-rules`、`PATCH /alarm-rules/{id}`
- 资源/电梯/区域：`GET /resources`、`GET /resources/{id}`、`POST /resources/{id}/release|disable|reset`、`GET /elevators`、`GET /elevators/{id}`、`POST /elevators/{id}/manual`、`GET /areas`、`POST /areas/{id}/state`
- 实时：`GET /realtime/ticket`、`GET /realtime/snapshot`、`WS /ws/v1`

统一信封 `{code,message,traceId,data,page?}`；写操作写 `audit_log`，越权返回 `RCS-2003`，非法状态流转返回 `RCS-3002`。

### 1.3 前端

`web/` 由页面原型迁移而来，保留原型布局、组件与交互，`src/mock` 已替换为 `src/live`：

- `live/http.js`：自动登录、刷新令牌、信封解包、错误提示
- `live/api.js`：BFF 方法映射
- `live/maps.js`：地图/场景/车型字典与图缓存
- `live/data.js`：响应式数据集与 Map 索引、按地图增量合并
- `live/realtime.js`：ticket → WS 订阅 → 快照/增量事件，断线重连，WS 不可用时降级 3s 轮询

### 1.4 算法集成

`handoff/algorithms/` 在本次实现期间产出了算法实现，已整体集成到 `internal/algo`：

- 公共契约与宿主侧校验：`meta.go`、`dispatch.go`、`plan.go`、`traffic.go`、`charging.go`、`snapshot.go`、`enums.go`、`params.go`、`errors.go`、`validate_*.go`
- 插件：`plugins/dispatch/nearest`、`plugins/dispatch/leasttasks`、`plugins/plan/hierarchical`、`plugins/traffic/defaultpolicy`、`plugins/charge/threshold`
- 宿主 `internal/algo/host.go`：20/250/10/20ms 硬超时、panic 隔离、输出契约校验、降级回退、决策留痕（`plugin_decision_log` / `plugin_degrade_event`）
- 调度默认插件名：`dispatch-nearest`、`plan-hierarchical-astar`、`traffic-priority-fifo`、`charge-threshold`

派单、交通管制、充电决策已在调度循环中调用；路径规划插件已注册并通过宿主 `InvokePlan` 暴露接入点，但 v1.0 模拟车辆按“当前站点 → 目标站点”直行，尚未把分段路径下发给车辆，属后续在真实 VDA5050 接入时启用的路径。

## 2. 与设计文档的差异

| 差异 | 说明 | 处理 |
| --- | --- | --- |
| `map.draft_version` | data-model 未定义草稿版本字段，而 `PUT /maps/{id}/graph` 需要版本号乐观锁 | 在 `rcs.map` 增加 `draft_version bigint`，接口返回/接收 `draftVersion`；发布与回滚不动草稿版本 |
| 口令哈希 | 设计使用 Argon2id | v1.0 用 PBKDF2-SHA256（120000 轮，随机盐）实现，格式 `sha256$salt$hex`，便于零外部依赖演示；升级时按前缀迁移 |
| 告警详情 | data-model 为 `jsonb` | 表结构仍为 `jsonb`，但 BFF/原型以字符串承载详情，写入时按 JSON 字符串存储；后续若需结构化字段再拆分 |
| 车辆编码唯一性 | 原型在 5 张地图复用 `AGV-001`，data-model 要求 `vehicle.code` 全局唯一 | 种子数据保留主地图（车辆最多的 WH-MAIN）编码不变，其余地图加地图前缀（如 `LINE-A-AGV-001`）；告警对象编码同步转换 |
| 车辆心跳 | 原型快照时间固定 | 种子写入时将 `last_heartbeat_at` 置为当前时间；VGW 每约 2s 批量刷新位置/状态/心跳（`BulkUpdateVehicleStates`），避免 worker 误判断线 |
| 电梯自动乘梯 | 设计包含七阶段乘梯流程 | v1.0 实现电梯状态、人工呼梯/放行/确认楼层与手动改门/层；跨层自动乘梯流程（`elevator_trip` 七阶段推进）未实现，任务动作按站点顺序执行 |
| 充电执行 | 设计包含充电会话与排队 | 调度按 `charge-threshold` 输出充电决策；VGW 模拟充电中电量递增、达到目标 SOC 转空闲；未落 `charging_session` 排队与计费明细 |
| 算法接口清单 | 契约含 `GET /algorithms`、参数热更新、决策留痕查询 | 决策与降级已落库；管理端算法配置/查询接口未在本步实现（页面范围外） |
| 其他 BFF | 契约含配置、外部客户端、报文重放、审计、用户/角色、场景、点位映射等 | 未在本步实现，数据库表与部分种子已就绪，留待后续迭代 |

## 3. 数据与演示集

- 5 张地图：WH-MAIN（500 车、3 电梯、3 充电桩）、LINE-A（34 车）、LINE-B（22 车）、CROSS-1（16 车）、WH-COLD（12 车）
- 972 个任务、54 条告警、8 条告警规则、5 类资源、权限/角色/演示账号
- 活跃任务按地图分布，一车最多一个执行中任务；地图快照版本 v1、点位映射与充电桩资源随种子生成
- 重置命令：`RCS_SEED_FORCE=1 make seed`（会清空演示主数据与业务记录）

## 4. 验证结果（本地实测）

环境：本机嵌入式 PostgreSQL（55432）与 Redis 7（6379），按 README 启动全部六个进程与前端构建。

| 检查 | 结果 |
| --- | --- |
| `go build ./...` | 通过 |
| `go vet ./...` | 通过（无输出） |
| `go test ./...` | 通过（domain / platform/auth / space / store / algo） |
| `cd web && npm run build` | 通过（Vite 构建成功） |
| 迁移 + 种子 | 通过：5 maps / 584 vehicles / 972 tasks / 54 alarms |
| BFF 读接口 | `/healthz`、登录、`/dict/enums`、`/maps`、`/overview`、`/tasks`（分页/筛选/详情/导出）、`/vehicles`、`/alarms`、`/resources`、`/elevators`、`/areas` 正常 |
| 地图写接口 | graph 读取、校验（0 阻断）、保存草稿（draftVersion 递增）、发布（版本号递增）、版本列表、回滚均验证通过 |
| 告警/车辆/区域/电梯写接口 | 确认→关闭（留痕）、暂停车辆（指令下发）、区域封锁→恢复、电梯人工改门/楼层均验证通过 |
| WebSocket | ticket 换取成功；`hello` → `subscribe` → 快照 + 仅订阅地图的增量事件 |
| 端到端联动 | 调度派单、VGW 移动与到达、动作完成/任务完成、worker 离线/低电量/资源超时/任务失败告警均产生数据 |

## 5. 未完成项与后续建议

1. 真实车辆协议（VDA5050/MQTT）：VGW 当前为 `sim` 模式，MQTT 仅预留配置。
2. 跨层自动乘梯七阶段流程、充电会话排队与计费。
3. 路径规划结果下发与车辆分段执行（当前调度未使用 `InvokePlan` 输出）。
4. 契约中页面范围外的 BFF：配置中心、外部客户端管理、报文重放、审计查询、用户/角色、场景、点位映射维护、算法参数热更新。
5. 告警规则仅实现离线、低电量、资源超时占用、任务失败、回调失败；心跳延迟、区域容量、电梯故障规则待接入。
6. 生产化：结构化日志采集、Prometheus 指标完善、迁移并发锁、密钥托管与最小权限、压测与容量评估。
