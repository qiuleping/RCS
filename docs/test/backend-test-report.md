# RCS 调度系统 v1.0 后端分支测试报告

| 项 | 内容 |
|---|---|
| 报告编号 | RCS-TEST-BE-20261217-01 |
| 测试日期 | 2026-12-17 |
| 被测分支 | `trae/agent-gqbml2mn-backend` |
| 被测提交 | `b91711a5fbf0b34874bd5076873b770b2c8f33c2`（从 `c79beac` 拉出，`git diff c79beac b91711a -- web/` 为空，未改前端） |
| 契约基线 | api-contract.md v1.1、data-model.md v1.1、algorithm-contracts.md v1.5、requirements.md、scope-baseline.md、alignment-report.md（I-01～I-10） |
| 测试类型 | 后端分支测试（构建/静态检查/单测、迁移与种子、接口契约、WS、性能、v1.5 增量） |
| 测试人 | 测试工程师（Team Agent） |

---

## 1. 结论

**门禁结论：FAIL，不建议合入/发布。** 共发现 17 项问题：P1 5 项、P2 7 项（含性能 P-01）、P3 5 项。

关键阻塞：

1. **MAP-E02 可达性误判**：双向边只按 `from→to` 建邻接，5 张种子地图全部被自身校验判为阻断，`publish` 一律返回 `RCS-3003`，地图发布主流程不可用（D-01）。
2. **车队离线后不可恢复**：seed 后超过 30s 启动服务会导致 584 台车全部 offline，且 VGW 对 offline 车跳过遥测、DB 又禁止 offline→online，形成永久离线与“DB offline 但位置仍在推送”的分裂状态（D-02，实测复现）。
3. **车辆指令三态未落地**：`to_standby/to_charge/manual/auto` 在 VGW 无执行分支；`vehicle.command` 事件被 RT 丢弃，WS 无 issued/acked/failed，`vehicle_command` 永久停留 `issued`（D-03）。
4. **WS degraded 安全阀不可达**：正常消费者 pending 远低于阈值；慢消费者超过 10s 写超时后 writeLoop 静默退出，既不推 degraded 也不发关闭帧（D-04）。
5. **RG-01 发布门禁不通过**：仓库 `docs/algorithm-contracts.md` 仍为 v1.1，缺少 2.6/OL-4/PH-10/Denial.Reason/G-34，与共享 v1.5 文件 MD5 不一致（D-05）。

统计：

| 维度 | PASS | PARTIAL | FAIL |
|---|---|---|---|
| 契约 C-01～C-13 | 7 | 5 | 1 |
| 联调 I-01～I-10 | 8 | 2 | 0 |
| v1.5 增量 R1/R2/RG-01 | 2 | 0 | 1 |
| 性能（500 车基线） | 8/9 接口 | — | `/vehicles`@50 VU |

构建、`go vet`、单测、`-race`、迁移 0003、种子、PG/Redis 落库均通过；C-03/C-05/C-07/C-09/C-12/C-13、I-04/I-05/I-06/I-07/I-09/I-10 行为符合契约。

---

## 2. 测试环境与口径

### 2.1 环境

| 项 | 值 |
|---|---|
| OS / 内核 | Linux 6.18.5 x86_64（容器） |
| CPU / 内存 | 5 vCPU / 9.8 GB |
| Go | go1.25.1 linux/amd64（CGO_ENABLED=1，已装 gcc 以支持 `-race`） |
| PostgreSQL | 17.12 (Debian 17.12-0+deb13u1)，本机服务 `127.0.0.1:5432`，库 `rcs`，用户 `rcs` |
| Redis | 8.0.2，本机服务 `127.0.0.1:6379`，db 0，key 前缀 `rcs:dev:` |
| 服务 | `rcs-api:8080`、`rcs-rt:8081`、`rcs-ext:8082`、`rcs-vgw:8083`、`rcs-sched:8084`、`rcs-worker:8085`（同机启动，二进制构建后运行） |
| 容器/编排 | 环境无 Docker，未使用 docker-compose；PG/Redis 以本机服务替代 |
| 数据规模 | seed 后 WH-MAIN 500 车在线（另 84 台分布于其他地图），任务 931 条，告警 54 条 |

> 环境偏差说明：契约/文档目标为 PostgreSQL 15、Redis 7；本环境为 PG 17.12、Redis 8.0.2。迁移与 SQL 未使用 PG15 专有差异特性，结果可参考；Redis Stream/XADD/XAUTOCLAIM 命令在 8.0 上兼容。该偏差需在预发环境用 PG15/Redis7 复测一次。

### 2.2 口径

- 接口：真实 HTTP + JWT（`admin`），经 `rcs-api`，错误体按 `{code,message,traceId,data}` 校验；HTTP 状态码单独核对。
- WS：真实 `rcs-rt` `/ws/v1?ticket=`，客户端为自建 Go 客户端（gorilla/websocket），记录帧类型、topic、data 字段。
- 性能：500 车基线（WH-MAIN 500 在线），6 个进程与 PG/Redis 同机，VGW 2Hz 遥测、sched 100ms 周期持续运行；`loadgen` 用固定并发压测 15–20s/接口，P99 取客户端端到端耗时（含网络、序列化、响应读取）。
- 所有写操作均使用测试夹具或可恢复动作，测试后恢复；未修改实现代码（仓库 `git status` 干净，临时 QA 测试文件已删除）。

---

## 3. 构建、静态检查与单元测试

| 检查 | 命令 | 结果 |
|---|---|---|
| 编译 | `go build ./...` | PASS，退出码 0，无输出 |
| 静态检查 | `go vet ./...` | PASS，退出码 0，无输出 |
| 单元测试 | `go test ./... -count=1` | PASS，全部 ok |
| 竞态测试 | `CGO_ENABLED=1 go test -race ./... -count=1` | PASS，全部 ok，无 DATA RACE |

原始输出（节选）：

```text
?   	github.com/qiuleping/RCS/cmd/rcs-api	[no test files]
...（8 个 cmd 均无测试）
ok  	github.com/qiuleping/RCS/internal/algo	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks	0.004s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest	0.007s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy	0.004s
ok  	github.com/qiuleping/RCS/internal/domain	0.006s
ok  	github.com/qiuleping/RCS/internal/platform/auth	0.333s
ok  	github.com/qiuleping/RCS/internal/space	0.004s
ok  	github.com/qiuleping/RCS/internal/store	0.006s
```

覆盖缺口（不构成失败，但建议补）：`internal/api`、`internal/realtime`、`internal/sched`、`internal/vgw`、`internal/worker` 均无测试文件；本次发现的问题主要集中在这几个包，单测未提供回归保护。

---

## 4. 迁移与种子（含 0003 实跑）

### 4.1 迁移

首次执行（空库）：

```text
{"level":"INFO","msg":"已创建数据库","database":"rcs"}
{"level":"INFO","msg":"迁移已执行","file":"0001_schema.sql"}
{"level":"INFO","msg":"迁移已执行","file":"0002_seed_static.sql"}
{"level":"INFO","msg":"迁移已执行","file":"0003_contract_v1_1.sql"}
{"level":"INFO","msg":"迁移完成"}
```

二次执行（幂等）：无重复执行、无报错，`schema_migrations` 仍为 3 行。

0003 实际落库核验：

| 对象 | 期望 | 实测 |
|---|---|---|
| `rcs.alarm.suppressed_until` | timestamptz 列 | 存在（`information_schema.columns`） |
| `idx_alarm_time` | 索引 | 存在：`CREATE INDEX idx_alarm_time ON rcs.alarm (first_at DESC)` |
| 业务表总数 | 全量 schema | 64 张（`rcs` schema） |
| `schema_migrations` | 0001/0002/0003 | 3 行，文件名与顺序正确 |

### 4.2 种子

`RCS_SEED_FORCE=1 go run ./cmd/rcs-seed` 输出：

```json
{"msg":"演示种子写入完成","maps":5,"vehicles":584,"tasks":972,"alarms":54}
```

PG 实际：

| 表 | 期望 | 实际 |
|---|---|---|
| map | 5 | 5 |
| vehicle | 584 | 584（+测试夹具已清理） |
| task | 972 | **931**（D-13，41 条被唯一键冲突丢弃） |
| alarm | 54 | 54（运行期新增告警后增加） |
| alarm_rule / app_user / elevator | — | 10 / 2 / 每图 2 台 |
| resource | 充电桩 | 仅 charger，电梯/门/输送线无 resource 行（D-09） |

Redis 实际（运行 10 分钟后）：

```text
DB size: 32 keys
rcs:dev:rt:stream:<WH-MAIN>            XLEN=38086
rcs:dev:stream:ev:vehicle:<WH-MAIN>    XLEN=50006（maxlen 50000 + 批量）
stream:cmd:vehicle:<map>               存在（指令通道）
ws:ticket:*                            0（ticket 一次性消费）
```

运行期 PG 写入（证明链路真实落库）：

| 表 | 行数（示例时间点） | 说明 |
|---|---|---|
| `plugin_decision_log` | 671 | sched 每周期写决策日志 |
| `traffic_lock_event` | >0 | 通行权授予/拒绝 |
| `dispatch_log` | >0 | 派单尝试 |
| `outbox_event` | >0 | 领域事件 outbox |
| `vehicle_state_history` | >0 | 状态变更历史 |
| `alarm_event` / `notify_record` / `audit_log` | >0 | 告警动作留痕 |

### 4.3 启动顺序事故（实测）

| 时间 | 动作 | 结果 |
|---|---|---|
| 14:24:38 | seed 完成 | 584 车 last_heartbeat_at=seed 时刻 |
| 14:27:33 | 启动 6 个进程（距 seed 175s） | worker 立即将全部车置 offline |
| 14:29:23 | 查询/WS 快照 | online=0、offline=500、active alarm 567，WS 无 vehicle.position |
| 14:30:10 | 强制重 seed 并立即启动 | online=475，链路恢复 |

结论：README 的“migrate → seed → 启动”流程对启动时延敏感，>30s 即整车队不可用；详见 D-02。

---

## 5. 接口契约 C-01～C-13

| 编号 | 结论 | 核验要点与证据 |
|---|---|---|
| C-01 列表 page/data/failReason | PARTIAL | 顶层 `page` + `data` 数组成立；`page.total/totalExact/nextCursor/hasMore` 正常；失败任务 `failReason` 有值。偏差：未分派时 `vehicleId/vehicleCode/waitReason/failReason` 返回空串而非 `null`；`limit=500` 返回 50（应上限 200），见 D-12 |
| C-02 告警 suppress/notify/export 与到期恢复 | PARTIAL | `suppress` 校验 `confirm:true`、`durationSec` 范围、写 `suppressed_until` + `alarm_event`；`notify` 全渠道/指定渠道（`channelIds:["webhook-ops"]`）均生成 `notify_record` 与事件；无可用渠道返回 `RCS-4001`；worker 到期恢复 active 实测通过（SQL 将到期时间置为过去，4s 内恢复）。偏差：到期一律恢复 active，不重判条件是否已消失；`notify` 不写 outbox，WS 无告警事件（D-07/D-15） |
| C-03 告警详情四段 | PASS | `data` 顶层 + `rule` + `logs[]` + `notify[]`；`logs` 按时间倒序、含 raise/ack/notify/close；`detail` 为对象（I-10） |
| C-04 发布 RCS-3005 / affected | PARTIAL | 自建合法+仅 W07 警告的测试地图：`force=false` → `RCS-3005`（422，warnings 2）；`force=true` → 成功，`affectedVehicles=1`、`affectedTasks=1`，明细含 `vehicleId/code/reason` 与 `taskId/extTaskId/action/reason`，计数与明细一致。但 5 张种子地图因 E02 误判全部 3003，真实发布流程被阻断（D-01） |
| C-05 电梯 action | PASS | `call/confirm_floor/release` + `floor/reason/confirm`；`floor=9`（未服务）→ `RCS-4001`；缺 `confirm`/非法 action → `RCS-1001`；离线 → `RCS-3002`；审计落库。`release` 后 state=idle。轻微：GET 的 `phase` 对 idle 固定为 `call`（D-14） |
| C-06 区域 mapId + confirm | PARTIAL | 缺 `mapId`/`confirm`/`reason` → `RCS-1001`；不同地图的同名 A1 按 `mapId` 精确命中；不存在的 `A9` → `RCS-3001`；非法转换 `normal→clearing` → `RCS-3002`；`vehiclesInArea` 实时；审计有 actor/reason。偏差：`clearing` 完成后不自动转 `locked`（D-08） |
| C-07 vehicleId 双匹配 | PASS | UUID 过滤与现场编码（`AGV-xxx`）过滤均命中；响应同时给 `vehicleId/vehicleCode` |
| C-08 事件 type→topic 映射 | PARTIAL | 已有 topic：`vehicle.position`、`task.status`、`alarm`、`area.state`、`elevator.state`、`resource.state`、`map.published`。缺失/不符：`vehicle.command` 无事件、`vehicle.status` 无生产者；`vehicle.position/task.status/elevator.state/area.state/resource.state` 载荷字段与 6.3 不一致（D-07） |
| C-09 字典 locked 移除 | PASS | 对象型 14 键；`locationStatus` 仅 `free/occupied`；带 `ETag`/`Cache-Control` |
| C-10 MAP-E/W 编码 | PARTIAL | E01/E03/E04/E05/E06/E08 与 W01/W03/W06/W07 均按 `{code,kind,targetType,targetId,floorId,message}` 输出；**MAP-W08 未实现**；E02 对双向边误判（D-01/D-10） |
| C-11 commState join | FAIL | 代码有 `COALESCE(r.comm_state,...)`，但全库无电梯 resource 行，且地图保存仅创建 charger resource，无电梯/门/输送线 resource 创建路径；实测 E1/E2 `commState=online` 来自 state 推导而非 `resource.comm_state`，C-11 的“单一来源”不成立（D-09） |
| C-12 graph/validate schema | PASS | graph 返回 `floors/areas/stations/edges/locations` 全字段与 `draftVersion/version/updatedAt`；PUT 全量替换、`draftVersion` 乐观锁冲突返回 `RCS-1002` 且带当前草稿版本；validate 支持请求内 `graph` 试算 |
| C-13 告警导出 | PASS | CSV 带 UTF-8 BOM；列固定 `alarmId,...,closeReason`（不含 detail）；`from/to` 必填、>90 天 → `RCS-4002`；实测插入 50005 行后导出 → `RCS-4002`（≤5 万行） |

---

## 6. 联调项 I-01～I-10

> 按 alignment-report 逐条核对（I-01～I-09 共 9 项待联调 + I-10）。其中 I-03、I-08 未完全落地，按阻塞项处理（对应 D-03、D-04/D-11）。

| 编号 | 结论 | 证据 |
|---|---|---|
| I-01 订阅帧 | PASS | `{type:"subscribe",mapId,topics,floorIds,areaIds,lastEventId}` 生效；非法 topic → `error RCS-1001`；缺 mapId → `RCS-1001` |
| I-02 事件封包 | PASS | `{type:"event",eventId,topic,mapId,ts,data}`；`batch` 为 `{type:"batch",events:[...]}`；无领域 type 顶层字段 |
| I-03 车辆指令 | FAIL | 指令集/`params`/`confirm`/`timeoutMs` 已对齐；但 `to_standby/to_charge/manual/auto` 无执行分支，实测车辆状态不变；`vehicle.command` 无 WS 事件，`vehicle_command.state` 停留 `issued`（D-03） |
| I-04 错误码 | PASS | 参数错误统一 `RCS-1001`；草稿冲突 `RCS-1002`；状态拒绝 `RCS-3002`/`RCS-4001`；导出上限 `RCS-4002`；未发现 `RCS-3006`/`RCS-1003` |
| I-05 字典 locked | PASS | 仅 `free/occupied`，键为对象 |
| I-06 区域 mapId+confirm | PASS | 见 C-06（自动转 locked 属 C-06 偏差） |
| I-07 电梯 action | PASS | 见 C-05 |
| I-08 续传/批量/降级 | PARTIAL | `hello`（connectionId/serverTime/heartbeatSec）、`snapshot`、`batch`、`error`、`pong`、`lastEventId` 续传（首事件晚于游标、无重复）均通过；`degraded` 实测不可触发（D-04）；无效 ticket 为 HTTP 401 而非 WS 4401，无 4403/4408/4429/4500（D-11） |
| I-09 data 数组 + 顶层 page | PASS | `/tasks`、`/alarms` 均为 `data` 数组 + 顶层 `page`，无 `data.items` |
| I-10 alarm detail 对象 | PASS | `detail` 为 JSON 对象（含 `message` 等字段），字符串入参也被规范为对象；导出不含 detail |

---

## 7. WS 专项

### 7.1 帧与订阅

- 连接后立即收到 `hello`：`{type,connectionId,serverTime,heartbeatSec:25}`。
- 首订阅（无 lastEventId）收到 `snapshot`：`vehicles=500, tasks=200, alarms=20, resources=3, elevators=2`，含 `snapshotEventId`。
- 主题过滤生效（只收到订阅的 topic），位置事件按 ~50ms 窗口批量，单 batch 最大观测 475 条。
- `ping` → `pong` 正常。

### 7.2 续传

- 用上一连接最后一个 `eventId` 重连：返回 `batch`，首事件 ID 晚于游标，未重复包含游标事件。
- 未知/过期游标：回退 `snapshot`（符合 6.4 的兜底语义）。
- `resume` 帧（带/不带 lastEventId）可返回 `batch` 或 `snapshot`；无法区分“窗口内无新事件”和“游标过旧”，均发 snapshot（可接受，但与“仅游标早于起点才 snapshot”不完全一致）。
- 注意：`stream:ev:vehicle` maxlen=50000，约 50s 即滚出；rt 回放上限为 500 条（`ReadSince(..., 500)`，`cmd/rcs-rt/main.go:57`），超出后即使游标仍在 Stream 中也会退化为 snapshot。

### 7.3 过滤缺陷（D-06）

```text
订阅 floorIds=[3]  → vehicle.position 实际 floorId 分布 {1:140, 2:1870, 3:96}
订阅 areaIds=[A1]  → vehicle.position 实际 areaId 分布 {A1:685, A2:886, A3:638}
```

原因：`hub.match` 读取 `ev.Data["floorId"]`/`["areaId"]`，而 `vehicle.position` 的位置字段嵌套在 `data.position` 内；字段缺失时直接放行。

### 7.4 degraded 与慢消费者（D-04）

- 正常读取：pending 长期低于阈值（单 batch 最大观测 475 条），未出现 `degraded`。
- 暂停读取 12s/45s 后恢复：只收到 snapshot/1 个 batch，无 `degraded`；继续读取无后续 batch。
- 将客户端 `SO_RCVBUF` 设为 2048 并暂停 4s：仍无 degraded；暂停 12s：writeLoop 触发 10s 写超时后静默退出，连接不再推送，也无 close 帧。
- 结论：`degraded(queue_overflow)` 在当前实现/基线规模下不可达，慢消费者会被静默丢弃，不满足 6.4 的降级兜底。

### 7.5 关闭码（D-11）

无效/缺失 ticket 在升级前返回 HTTP 401，未使用契约 6.5 的 `4401`；代码中无 4403/4408/4429/4500 close 码。

---

## 8. 性能（500 车基线）

环境：见第 2 节；WH-MAIN 500 车在线，VGW/worker/sched 持续运行。响应体大小：`/vehicles` 345,617 B、`/realtime/snapshot` 487,342 B、`/tasks?limit=50` 27,546 B、`/alarms?limit=50` 30,530 B、`/overview` 278 B。

| 接口 | 并发 | 请求数 | P50 ms | P95 ms | P99 ms | Max ms | 判定 |
|---|---:|---:|---:|---:|---:|---:|---|
| `/overview` | 50 | 41,058 | 15.9 | 34.7 | 40.5 | 60.7 | PASS |
| `/vehicles`（第 1 次） | 50 | 4,759 | 142.5 | 272.5 | **354.8** | 468.5 | FAIL |
| `/vehicles`（第 2 次） | 50 | 6,501 | 138.6 | 266.4 | **338.2** | 614.8 | FAIL |
| `/vehicles` | 20 | 4,651 | 53.3 | 140.9 | 192.2 | 321.9 | PASS（20 并发） |
| `/tasks?limit=50` | 50 | 47,002 | 11.0 | 24.1 | 30.7 | 64.3 | PASS |
| `/alarms?limit=50` | 50 | 60,081 | 8.6 | 21.3 | 28.9 | 53.5 | PASS |
| `/alarms/{id}` | 50 | 98,901 | 6.7 | 15.1 | 20.1 | 107.6 | PASS |
| `/areas` | 50 | 25,308 | 26.2 | 54.8 | 63.5 | 94.6 | PASS |
| `/elevators` | 50 | 88,978 | 7.4 | 17.1 | 22.8 | 37.1 | PASS |
| `/dict/enums` | 50 | 228,593 | 0.37 | 3.06 | 5.63 | 15.6 | PASS |
| `/realtime/snapshot` | 20 | 2,200 | 86.9 | 142.0 | 166.4 | 210.5 | PASS（20 并发） |

结论：除 `/vehicles` 外全部满足 P99 ≤300ms；`/vehicles` 在 50 并发下 P99 338–355ms（超限 13%–18%），20 并发下 192ms 达标。该接口单次返回 500 车 345KB，未分页，吞吐约 317–325 rps，是瓶颈；需确认性能口径（50 VU 是否为目标 UI 并发）或优化查询/裁剪字段/分页（P-01）。

> 说明：压测脚本输出的 avgMs 存在单位换算错误（µs 记为 ms），本报告只采用 P50/P95/P99/Max；平均耗时按换算后约为 overview 18.2ms、vehicles 155.1ms、tasks 12.0ms、alarms 9.8ms、alarm detail 7.5ms、areas 29.6ms、elevators 8.4ms、dict 0.8ms。

---

## 9. 契约 v1.5 增量（R1/R2/RG-01）

### R1 / G-33 输出生命周期（OL-1～OL-6）

**结论：PASS（针对 OL-3/OL-4 的宿主消费与深拷贝）。**

代码审查：

| 检查点 | 结论 | 证据 |
|---|---|---|
| OL-1 唯一真源 | PASS | `algo.Host` 是唯一调用插件入口，`validate_*` 先校验；sched 不直接调用插件 |
| OL-2 禁止自造副本 | PASS | 插件输出由 `Host` 返回；sched 只读 `Grants/Denials`、`VehicleID/StationID` 等字段，未重建同构输出 |
| OL-3 同周期同步消费 | PASS | `InvokeTraffic/InvokeDispatch/InvokeCharging/InvokePlan` 在调用返回后同一 goroutine、同一调度周期内消费；`OnDecision` 在 `Host` 返回前同步回调 |
| OL-4 跨周期/跨 goroutine/异步队列必须深拷贝 | PASS | 决策日志在 `OnDecision → InsertPluginDecision → json.Marshal(output)` 同步序列化后才入库（`internal/store/outbox.go`）；无任何 `chan *Output`/全局缓存持有输出指针；`go s.startCharging` 只使用标量参数 |
| OL-5 决策日志不改变输出 | PASS | 日志仅序列化，不回写 |
| OL-6 重试/跨周期比较 | PASS | 未发现跨周期保存输出后再重试/比较的路径；`retry_after` 仅作为标量返回给上游，不持有输出对象 |

动态验证（临时测试，已删除）：

```text
=== RUN   TestQAR1OutputLifecycle
--- PASS: TestQAR1OutputLifecycle (0.00s)
```

测试内容：保存 `OnDecision` 首次序列化结果，连续再调用插件 3 次后比较，字节完全一致；`-race` 无告警。全仓 `go test -race ./...` 亦 PASS。

残余风险：插件调用本身在 `callWithRecover` 的子 goroutine 中执行（用于超时），输出通过 buffered channel 移交；这是所有权转移而非并发读写，且超时后结果被丢弃，未发现违反 OL-3/OL-4 的路径。但该结论依赖“插件每次分配新输出”的实现；若后续插件改为复用 2 槽缓冲，必须在此处补深拷贝。

### R2 / G-34 插件零值/未初始化实例

**结论：PASS（不 panic），但注册期校验缺失，记 P3（D-16）。**

| 插件 | 零值 + nil 输入 | 零值 + 合法输入 |
|---|---|---|
| dispatch/nearest | 返回 `输入为空`，不 panic | 未测（无状态） |
| plan/hierarchical | 返回 `输入为空`，不 panic | 未测 |
| traffic/defaultpolicy | 返回 `输入为空`，不 panic | 正常返回 `grants=1`（无状态插件） |
| charge/threshold | 返回 `输入为空`，不 panic | 未测 |

`registry.Register((*nearest.Plugin)(nil))` 不 panic 也未拒绝——契约 7.3 要求“宿主注册时校验非零值”，当前无校验。由于插件均为空结构体，typed nil 调用方法不触发解引用，暂未造成 panic；但对未来有状态插件是隐患。

### RG-01 发布门禁

**结论：FAIL。**

```text
仓库 docs/algorithm-contracts.md：
  v1.5 命中 0；2.6 命中 0；OL-4 命中 0；PH-10 命中 0；Denial.Reason 命中 0；G-34 命中 0
  MD5 808793aba07ba64f282595d00d19970d
共享 v1.5：
  MD5 93cf6240c5243480233c6d9cf4ecd1ed
```

仓库文档仍为 v1.1（与 api-contract v1.1 同期），未包含 2.6 输出生命周期、PH-10、`Denial.Reason` 白名单、附录 G-01～G-34；不满足“文档与共享文件 MD5 一致”的发布门禁。代码侧已实现 PH-10 与 `Denial.Reason` 白名单（`internal/algo/validate_plan.go`、`internal/algo/enums.go`），但文档未同步。

---

## 10. 缺陷清单

### P1（阻塞发布/回退后端修复）

#### D-01 MAP-E02 双向边可达性误判，种子地图全部不可发布

- 关联：C-04、C-10、C-12
- 复现：
  1. `POST /api/v1/maps/{WH-MAIN}/validate {}` → `valid=false`，`blocking` 63 条，全部 `MAP-E02`；LINE-B 同样有阻断。
  2. `POST /api/v1/maps/{LINE-B}/publish` → `RCS-3003`。
  3. 构造最小图：电梯厅 `H`、普通站 `S`，一条 `direction=bidirectional` 的边 `S → H`；从 `H` 做 BFS 时 `S` 不可达 → 误报 E02。
- 期望：双向边双向可达；种子图无阻断，`publish` 成功。
- 实际：邻接表只把 `from→to` 加入（`internal/store/mapvalidate.go:52-63`），`direction=bidirectional` 未反向加入；E02 使用该有向邻接（同文件 84-120）。5 张种子图全部被自身校验阻断，地图发布不可用。
- 影响：地图发布/热切换主流程不可用；C-04 的 3005/affected 只能用自建 fixture 验证。
- 建议：构建邻接时对 `bidirectional` 同时加入 `to→from`；补充“双向边反向可达”单测。

#### D-02 车队离线不可恢复 + DB/遥测状态分裂

- 关联：系统基线、VEH-006、WS vehicle.position
- 复现 A：seed 后 175s 启动 6 个进程 → worker 在 2s tick 内把 `last_heartbeat_at` 超过 30s 的车全部置 offline；VGW 启动时读到 offline 后跳过遥测（`internal/vgw/gateway.go:140`），实测 0/584 在线、567 条 active 告警、WS 无位置事件。
- 复现 B：将单车 `last_heartbeat_at` 置为 40s 前 → 4s 后 offline；8s 后再查仍 offline，且 `last_heartbeat_at` 被 VGW 刷新，但状态因 `CASE WHEN v.status='offline' THEN v.status` 保持 offline（`internal/store/vehicles.go:132`）。
- 期望：心跳恢复后自动回在线；启动顺序不应导致车队永久离线。
- 实际：offline 是单向门（worker 置 offline，VGW 更新不覆盖），VGW 又对 offline 车跳过遥测；出现“DB offline、VGW 仍推位置/心跳”的分裂状态，调度不再给该车派单。
- 影响：任何 >30s 的启动延迟或一次心跳抖动都会永久缩小可用车队；演示/性能基线不可重复。
- 建议：VGW 对 offline 车恢复心跳时允许 offline→idle（或 worker 仅在 lifecycle 非 active/手动下线时置 offline）；启动流程增加“在线预热”；补启动顺序与恢复测试。

#### D-03 车辆指令执行与三态推送缺失

- 关联：I-03、C-08、4.2.5、6.3
- 复现：
  1. `POST /vehicles/{id}/control {"command":"to_standby","confirm":true}` → 200 `issued`；4s 后车辆仍 `work`，`taskId` 不变；`manual` 同样无效。
  2. WS 订阅 `vehicle.command`，执行 `pause` → 无任何事件。
  3. 查 `vehicle_command`：`state` 始终 `issued`，无 ack/failed 落库。
- 原因：VGW 仅处理 `pause/resume/stop/cancel_task/go_home/clear_fault/charge`（`internal/vgw/commands.go:137-160`），契约新增 4 个动作落入空分支但仍回 ack；VGW 发出的 `vehicle.command` 事件（同文件 106-112）未被 RT `topicFor` 映射（`internal/realtime/consumer.go:96-118` 只有 `order.ack/vehicle.control`）；API 的 `issued` 写入 `cmd:vehicle` 而非 `ev:vehicle`。
- 影响：切手动/恢复自动/回待命/去充电在 UI 上显示成功但车辆不动；三态与告警式追踪不可用。
- 建议：VGW 补 4 个动作并真正改状态；`topicFor` 增加 `vehicle.command`；API 的 issued/acked/failed 统一走 `ev:vehicle` 并更新 `vehicle_command.state`；补端到端测试。

#### D-04 WS degraded 不可达，慢消费者静默断流

- 关联：I-08、6.4、UI-011
- 复现：订阅 `vehicle.position` 后暂停读取 12s/45s；恢复后无 `degraded`；`SO_RCVBUF=2048` + 暂停 12s 时，10s 写超时后 writeLoop 退出，客户端既收不到 degraded 也收不到 close 帧。
- 原因：位置事件按车合并，正常消费时 pending 长期低于 `degradedAfter=500`（单 batch 最大观测 475）；写阻塞超过 `SetWriteDeadline(10s)`（`internal/realtime/hub.go:217/240/245`）后写循环直接返回，degraded 帧无机会送达。
- 影响：断线/拥塞时前端得不到降级信号，也不会感知连接已失效，只能靠轮询兜底；不满足 6.4。
- 建议：degraded 判断改为“发送队列积压/写阻塞时长”，并把 degraded/close 放入独立控制通道或直接写 conn；写超时前后发送 `degraded`/`4408`；补慢消费者测试。

#### D-05 RG-01 发布门禁不通过

- 见第 9 节。仓库 `docs/algorithm-contracts.md` 仍为 v1.1，MD5 不一致，缺 2.6/OL-4/PH-10/Denial.Reason/G-01～G-34。
- 影响：按 v1.5 契约的发布门禁无法签署；代码实现与文档基线脱节。
- 建议：后端将共享 v1.5 文档同步入仓（或由文档 owner 统一更新），CI 增加 MD5/版本校验。

### P2（需修复后回归）

#### D-06 WS floorIds/areaIds 过滤失效

- 关联：I-01、C-08
- 证据：`floorIds=[3]` 仍收到 floor 1/2/3；`areaIds=[A1]` 仍收到 A1/A2/A3（见 7.3）。
- 原因：`internal/realtime/hub.go:154-179` 从 `ev.Data` 顶层取 `floorId/areaId`，而位置字段在 `data.position`；缺失时放行。
- 建议：按 topic 提取过滤字段（position 取 `data.position.floorId/areaId`），字段缺失时按“不可判定”处理并明确策略；补过滤用例。

#### D-07 WS 主题载荷与契约 6.3 不一致 / 部分主题无事件

| topic | 契约 data 关键字段 | 实测 | 结论 |
|---|---|---|---|
| `vehicle.position` | `vehicleId,x,y,yaw,floorId,areaId,battery,status` | `{vehicleId,vehicleCode,battery,status,position:{x,y,yaw,floorId,areaId,stationId,at}}` | 位置字段嵌套，前端按顶层取值为空 |
| `vehicle.status` | `vehicleId,status,battery,internalStatus` | 无生产者（sched 只发 `cmd:vehicle`） | 订阅无事件 |
| `task.status` | `taskId,status,vehicleId,station,layer,seq,opTime` | `{taskId,from,to,vehicleId,station,layer,seq}` | 缺 `status/opTime`，用 `from/to` |
| `elevator.state` | `elevatorId,phase,currentFloor,direction,doorState,commState` | `{action,elevatorId,floor,reason}` | 仅 id/动作，状态字段全缺 |
| `area.state` | `areaId,state,vehiclesInArea` | `{areaId,state,reason,by,mapId}` | 缺 `vehiclesInArea` |
| `resource.state` | `resourceId,type,state,occupied,holder` | `{resourceId,type,code,state}` | 缺 `occupied/holder` |
| `alarm` | `alarmId,level,objectType,objectId,status,title` | 一致 | PASS |
| `map.published` | `mapId,versionNo,affectedVehicles,affectedTasks` | 一致 | PASS |
| `vehicle.command` | `vehicleId,commandId,state,error` | 无事件 | 见 D-03 |

- 另：`POST /alarms/{id}/notify` 只写 `notify_record`/`alarm_event`，不写 outbox，WS 无 `alarm` 事件（ack/close/suppress 有）。
- 影响：前端按契约字段渲染会出现空值/不更新。
- 建议：在 outbox 生产端统一载荷 schema，RT 只做透传；补每个 topic 的 schema 测试。

#### D-08 区域 clearing 不自动转 locked

- 关联：C-06、ARE-004
- 复现：`normal→locking→locked→clearing`，5s 后仍 `clearing`（progress 8），60s 后仍不会自动转 `locked`。
- 原因：`areaTransitions` 只允许 `clearing→normal`（`internal/store/resources.go:375-380`），无自动迁移；`clearingProgress` 仅按时间推算（同文件 313）。
- 影响：清场完成后区域永远停在 clearing，无法进入 locked 终态。
- 建议：由 sched/worker 在 `vehiclesInArea=0` 或进度 100% 时自动置 locked，并写状态历史/审计。

#### D-09 电梯 commState 未真正来自 resource.comm_state

- 关联：C-11、data-model 3.5
- 证据：全库 resource 仅 charger（seed 只建充电桩，`internal/seed/seed.go:449`）；无电梯/门/输送线 resource 创建路径。`GET /elevators` 返回 `commState=online` 是 `COALESCE` 回退按 elevator.state 推导。
- 影响：通信状态存在两个来源，C-11 的 1:1 join 目标未达成；resource 侧故障无法反映到电梯。
- 建议：建图/导入时按 data-model 初始化第 7 步创建电梯 resource 行；seed 补齐；或明确回退策略并写入契约。

#### D-10 MAP-W08 未实现

- 关联：C-10
- 证据：`internal/store/mapvalidate.go` 仅有 W01–W07；契约要求 W01–W08（W08=未使用站点）。
- 建议：补 W08 检测与用例。

#### D-11 WS 关闭码缺失

- 关联：I-08、6.5
- 证据：无效 ticket 在升级前返回 HTTP 401（`internal/realtime/server.go:45-50`）；全包无 4401/4403/4408/4429/4500 close 码。
- 影响：契约客户端无法按关闭码区分鉴权失败/限流/服务端错误。
- 建议：升级后按 6.5 发送对应 close code；限流与鉴权失败路径补齐。

#### P-01 `/vehicles` 在 50 并发下 P99 超 300ms

- 证据：P99 354.8ms / 338.2ms，P95 272.5/266.4，max 468/615ms；20 并发 P99 192ms。响应 345,617 B / 500 车，无分页。
- 影响：高并发看板刷新时超过非功能指标；可能拖慢同机其他接口。
- 建议：字段裁剪/投影、按需返回位置、ETag/增量、分页或拆分轻量列表；明确压测并发口径后复测。

### P3（建议修复）

| 编号 | 问题 | 证据/建议 |
|---|---|---|
| D-12 | 任务列表空值用 `""` 而非 `null`；`limit>200` 回落 50 而非 200 | `wait` 任务 `vehicleId/waitReason/failReason` 为 `""`；`?limit=500` 返回 50（`internal/store/tasks.go:25-33,588-589`） |
| D-13 | 种子任务声明 972、实存 931（41 条被静默丢弃） | `(client_id,ext_task_id)` 全局唯一，demo 跨地图复用 ID，`ON CONFLICT DO NOTHING`（`internal/seed/seed.go:459-465`）；分布：WH-MAIN 720/720、LINE-A 98/102、LINE-B 48/66、CROSS-1 39/48、WH-COLD 26/36 |
| D-14 | 电梯 `phase` 对 idle 固定 `call` | `phaseOf` default→`call`（`internal/store/maps.go:308-319`）；建议 idle 用空/`idle` 或独立字段 |
| D-15 | 屏蔽到期一律恢复 active，不重判条件 | `ExpireSuppressed` 仅 UPDATE status（`internal/store/alarms.go`）；条件已消失时不会正常关闭，与 4.2.8 描述有偏差 |
| D-16 | registry 未校验零值/typed nil | `Register((*nearest.Plugin)(nil))` 被接受；契约 7.3 要求注册校验（`internal/algo/registry.go`） |

---

## 11. 回退后端分支的修复清单（按优先级）

1. `internal/store/mapvalidate.go:52-63`：双向边补反向邻接；补 E02 回归用例（双向 S→H 应可达）。
2. `internal/vgw/gateway.go:140` + `internal/store/vehicles.go:132` + `internal/worker/worker.go:138-140`：设计离线恢复（心跳恢复→online），启动流程预热；消除 DB offline/遥测继续的分裂。
3. `internal/vgw/commands.go:137-160`：实现 `to_standby/to_charge/manual/auto`；`internal/realtime/consumer.go:96-118` 增加 `vehicle.command` 映射；issued/acked/failed 落库并推 WS。
4. `internal/realtime/hub.go`：degraded 触发改为积压/写阻塞口径，控制帧独立通道；写超时发送 degraded/4408。
5. `internal/realtime/hub.go:154-179`：按 topic 提取 floor/area 过滤字段；`vehicle.position` 载荷按契约拍平（或统一文档）。
6. `internal/store/resources.go:313,375-380`：clearing 完成自动 locked。
7. `internal/seed/seed.go:449` + 建图路径：为电梯/门/输送线创建 resource 行，`commState` 真正取 join；补 MAP-W08。
8. WS 载荷 schema 统一（task.status/elevator.state/area.state/resource.state/alarm.notify）；补 6.5 close code。
9. `internal/store/tasks.go:25-33,588-589`：null 语义与 limit 上限；seed 任务唯一键冲突（D-13）。
10. `docs/algorithm-contracts.md` 同步 v1.5 并加 MD5 门禁（D-05）。
11. `/vehicles` 性能优化与压测口径确认（P-01）。

修复后回归范围：第 5、6、7、9 节全部 P1/P2 用例 + C-04 种子图发布 + 启动顺序/离线恢复 + 慢消费者 WS + `/vehicles` 50 并发压测。

---

## 12. 附录：原始命令与结果

### 12.1 构建/测试

```bash
go build ./...            # exit 0，无输出
go vet ./...              # exit 0，无输出
go test ./... -count=1    # 全部 ok
CGO_ENABLED=1 go test -race ./... -count=1   # 全部 ok，无 DATA RACE
```

### 12.2 迁移/种子

```bash
RCS_PG_DSN='postgres://rcs:rcs@127.0.0.1:5432/rcs?sslmode=disable' go run ./cmd/rcs-migrate
RCS_SEED_FORCE=1 RCS_PG_DSN='...' go run ./cmd/rcs-seed
```

```text
0001_schema.sql / 0002_seed_static.sql / 0003_contract_v1_1.sql 全部“迁移已执行”
schema_migrations = 3 行
alarm.suppressed_until = timestamptz
idx_alarm_time = CREATE INDEX ... (first_at DESC)
种子：maps=5 vehicles=584 tasks=972(声明)/931(实际) alarms=54
```

### 12.3 关键接口原始响应（节选）

```json
// C-01 列表
{"data":[{...}],"page":{"total":924,"totalExact":false,"nextCursor":"...","hasMore":true}}
// wait 任务空值
{"status":"wait","vehicleId":"","vehicleCode":"","waitReason":"优先级 none, 暂不分派","failReason":""}
// C-04 force 发布
{"versionNo":1,"draftVersion":1,"affectedVehicles":1,"affectedTasks":1,
 "affected":{"vehicles":[{"vehicleId":"...","code":"TEST-AGV-1","reason":"地图发布后需重新规划或待命"}],
 "tasks":[{"taskId":"...","extTaskId":"TEST-T-1","action":"replan","reason":"地图发布，需重新规划当前路径"}]},
 "validation":{"blocking":0,"warnings":2}}
// C-13 导出响应头
Content-Type: text/csv; charset=utf-8
Content-Disposition: attachment; filename="alarms_20261217.csv"
BOM: ef bb bf
```

### 12.4 WS 帧样本

```json
// hello
{"type":"hello","connectionId":"ws-20261217144446.386591","heartbeatSec":25,"serverTime":"2026-12-17T14:44:46.386+08:00"}
// vehicle.position（位置字段嵌套，D-07）
{"eventId":"evt-...","topic":"vehicle.position","mapId":"...","ts":"...","data":{"battery":97,
 "position":{"areaId":"A1","at":"...","floorId":3,"stationId":"L3-001","x":37.05,"y":29.05,"yaw":1.5708},
 "status":"idle","vehicleCode":"AGV-322","vehicleId":"..."}}
// task.status（缺 status/opTime，D-07）
{"taskId":"...","from":"wait","to":"cancel","seq":2,"vehicleId":"","station":"L1-004","layer":1}
// elevator.state（缺 phase/doorState/direction/commState，D-07）
{"action":"call","elevatorId":"...","floor":2,"reason":"WS测试"}
// area.state（缺 vehiclesInArea，D-07）
{"areaId":"A2","by":"admin","mapId":"...","reason":"WS测试","state":"locking"}
// map.published（PASS）
{"mapId":"...","versionNo":3,"affectedVehicles":0,"affectedTasks":1}
```

### 12.5 过滤缺陷复现输出

```text
订阅 floorIds=[3] → {2:1870, 1:140, 3:96}
订阅 areaIds=[A1]  → {A1:685, A2:886, A3:638}
```

### 12.6 v1.5 增量测试输出

```text
=== RUN   TestQAR2ZeroValuePlugin
    dispatch-nearest: zero value nil-input error = dispatch-nearest: 输入为空
    plan-hierarchical: zero value nil-input error = plan-hierarchical: 输入为空
    traffic-priority-fifo: zero value nil-input error = traffic-priority-fifo: 输入为空
    charge-threshold: zero value nil-input error = charge-threshold: 输入为空
    zero-value traffic with valid input: grants=1 denials=0 (stateless plugin works)
    registry.Register(typed nil) accepted without panic (no non-zero validation)
--- PASS: TestQAR2ZeroValuePlugin (0.00s)
=== RUN   TestQAR1OutputLifecycle
--- PASS: TestQAR1OutputLifecycle (0.00s)
PASS
ok  	github.com/qiuleping/RCS/internal/algo	1.022s
```

### 12.7 RG-01 输出

```text
v1.5=0  2.6=0  OL-4=0  PH-10=0  Denial.Reason=0  G-34=0
repo:    808793aba07ba64f282595d00d19970d  docs/algorithm-contracts.md
shared:  93cf6240c5243480233c6d9cf4ecd1ed  handoff/algorithm-contracts.md
```

---

## 13. 测试执行说明

- 未修改被测分支任何实现代码；`git status` 为空，`bin/` 为 gitignore 产物。
- 为验证 G-33/G-34 临时新增 `internal/algo/qa_lifecycle_test.go`，执行后已删除，未进入交付。
- 测试夹具（自建 TEST-MAP-01、TEST-AGV-1、TEST-T-1）与压测插入的 50005 条告警已在测试后清理；区域/电梯/通知渠道等被改动状态均已恢复。
- 进程仍在运行，日志位于 `/tmp/rcs-test/logs/`（api/rt/ext/vgw/sched/worker/build/vet/test/race/migrate/seed）。
