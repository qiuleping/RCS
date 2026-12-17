# RCS 调度系统 v1.0 后端回归测试报告（分支修复复测）

| 项 | 内容 |
|---|---|
| 报告编号 | RCS-TEST-BE-20261217-02（回归） |
| 上一版 | RCS-TEST-BE-20261217-01（结论 FAIL，17 项问题 / P1 5 项） |
| 测试日期 | 2026-12-17 |
| 被测分支 | `fix/backend-test-failures`（origin） |
| 被测提交 | `8d5bab95fd45b954f4ce90cee636298ae7f6256a`（基线 `b91711a`，`git diff --stat b91711a 8d5bab9` = 27 文件 / +1506 / −205；`web/` 未改动） |
| 契约基线 | api-contract.md v1.1、data-model.md v1.1、algorithm-contracts.md **v1.5**（MD5 `93cf6240c5243480233c6d9cf4ecd1ed`）、requirements.md、scope-baseline.md、alignment-report.md（I-01～I-10） |
| 测试类型 | 修复回归（构建/静态检查/单测、迁移与种子、P1 逐项关闭、P2/P3 复测、契约 C-01～C-13、WS、性能、v1.5 增量 R1/R2/RG-01） |
| 测试人 | 测试工程师（Team Agent） |

---

## 1. 最终结论

**有条件通过（P1 全部关闭，P2 未清零）。**

- **P1：5/5 关闭**（MAP-E02 与 5 张种子图发布、584 车离线自恢复、指令三态、WS degraded/关闭帧、RG-01 发布门禁），原 17 项中 P1 部分全部消除。
- **P2：上版 7 项中 11 个子项复测通过，3 项仍存在**（1 项为修复引入的新缺陷），其中 **P2-01（WS 事件滞留/丢失唤醒）与 P2-02（degraded 误报与位置丢帧）影响 WS 推送可靠性，建议发布前修复**。
- **P3：5 项中 3 项关闭，2 项残留**（非阻断）。
- 构建、`go vet`、单测、`-race`、迁移 0001～0003（幂等）、种子（5 图/584 车/972 任务/54 告警）、`/vehicles` 50 并发 P99（123.5ms）全部通过。

| 维度 | PASS | PARTIAL | FAIL |
|---|---|---|---|
| P1（5 项） | 5 | 0 | 0 |
| P2（上版 7 项 / 本轮 11 子项） | 8 | 2 | 1（新 P2-01） |
| P3（上版 5 项） | 3 | 0 | 2（残留） |
| 契约 C-01～C-13 | 12 | 1 | 0 |
| 联调 I-01～I-10 | 10 | 0 | 0 |
| v1.5 增量 R1/R2/RG-01 | 3 | 0 | 0 |
| 性能（500 车基线，50 并发） | 5/5 接口 | — | — |

**发布建议**：P1 已清零，功能主流程可进入下一阶段；但 WS 推送在"过滤订阅 + 稀疏事件"下存在秒级至无限期滞留（P2-01），会直接影响告警/指令回执的实时性，建议修复后再发布（改动点集中在 [hub.go](file:///workspace/RCS-jt4qm4no/internal/realtime/hub.go#L283-L360) 的写循环）。

---

## 2. 环境与口径

| 项 | 值 |
|---|---|
| OS / CPU / 内存 | Linux 6.18.5 x86_64（容器）/ 5 vCPU / 9.8 GB |
| Go | go1.25.1 linux/amd64（CGO_ENABLED=1，gcc 14.2 支持 `-race`） |
| PostgreSQL | 17.12（Debian 17.12-0+deb13u1），本机 `127.0.0.1:5432`，库/用户 `rcs` |
| Redis | 8.0.2，本机 `127.0.0.1:6379`，db 0，前缀 `rcs:dev:` |
| 服务 | `rcs-api:8080`、`rcs-rt:8081`、`rcs-ext:8082`、`rcs-vgw:8083`、`rcs-sched:8084`、`rcs-worker:8085`（同机二进制启动） |
| 容器/编排 | 无 Docker，PG/Redis 以本机服务替代（与上版一致） |
| 数据规模 | WH-MAIN 500 车在线（全库 584），任务 972，告警 54，决策日志 310 条，通行锁事件 161 条 |

口径与上版一致：真实 HTTP + JWT（`admin`）、真实 `rcs-rt` WS、错误体 `{code,message,traceId,data}` 单独核对 HTTP 状态码；性能取客户端端到端耗时（P99）。除标注的 SQL 夹具外，未修改实现代码，仓库 `git status` 干净。

> 环境偏差：目标形态为 PG15/Redis7，本环境为 PG17.12/Redis8.0.2，SQL 未使用版本专有差异，建议预发用 PG15/Redis7 复跑一次。

---

## 3. 构建、静态检查与单测

| 检查 | 命令 | 结果 |
|---|---|---|
| 编译 | `go build ./...` | PASS（退出码 0，无输出） |
| 静态检查 | `go vet ./...` | PASS（退出码 0，无输出） |
| 单测 | `go test ./... -count=1` | PASS（algo/store/realtime/domain/space/auth/plugins 全 ok） |
| 竞态 | `CGO_ENABLED=1 go test -race ./... -count=1` | PASS，无 DATA RACE |

新增回归保护（本轮修复带入）：

```text
=== RUN   TestRegisterRejectsInvalid            --- PASS   (G-34 nil / typed-nil 拒绝注册)
=== RUN   TestValidatePlanPH10                  --- PASS
=== RUN   TestFallbackPlanReasonWhitelist       --- PASS
=== RUN   TestValidateTrafficDenialReasonWhitelist --- PASS
ok  github.com/qiuleping/RCS/internal/algo
ok  github.com/qiuleping/RCS/internal/realtime   (hub 降级/关闭码单测)
ok  github.com/qiuleping/RCS/internal/store      (mapvalidate 双向边/W08 单测)
```

覆盖缺口仍在：`internal/api`、`internal/sched`、`internal/vgw`、`internal/worker`、`internal/extgw` 无测试文件；本轮新发现的 P2-01/P2-02 正位于 `internal/realtime`（该包已有 hub_test.go，但未覆盖"过滤订阅 + 稀疏事件"时序）。

---

## 4. 迁移与种子

### 4.1 迁移（0001～0003 实跑 + 幂等）

```text
{"level":"INFO","msg":"迁移已执行","file":"0001_schema.sql"}
{"level":"INFO","msg":"迁移已执行","file":"0002_seed_static.sql"}
{"level":"INFO","msg":"迁移已执行","file":"0003_contract_v1_1.sql"}
{"level":"INFO","msg":"迁移完成"}
```

二次执行：`跳过已执行迁移` ×3，`public.schema_migrations` 仍为 3 行；`rcs` schema 业务表 64 张；`rcs.alarm.suppressed_until` = `timestamp with time zone`（0003 实际落库）。

### 4.2 种子

```json
{"msg":"演示种子写入完成","maps":5,"vehicles":584,"tasks":972,"alarms":54}
```

| 表 | 上版实际 | 本轮实际 | 说明 |
|---|---|---|---|
| map | 5 | 5 | — |
| vehicle | 584 | 584 | — |
| task | **931** | **972** | D-13 已修复（跨图 extTaskId 加地图前缀，不再静默丢行） |
| alarm | 54 | 54 | — |
| resource | 11（仅 charger） | **21（charger 11 + elevator 10）** | D-09 已修复：每图每梯建 resource 行 |

Redis：`dbsize=31`；`stream:ev:vehicle:<WH-MAIN> XLEN=50000`（maxlen）+ `rt:stream:<WH-MAIN> XLEN≈200007`，`stream:cmd:vehicle:*`、`ws:ticket:*`（一次性消费）行为正常。

运行期写入证明链路真实：`plugin_decision_log=310`、`traffic_lock_event=161`、`outbox_event=593`（无积压未发布行）。

---

## 5. P1 逐项关闭验证

### P1-1 MAP-E02 与 5 张种子图 validate/publish（含 warning+force）

| 地图 | validate | blocking | warnings | publish force=false | publish force=true |
|---|---|---|---|---|---|
| CROSS-1 | valid=true | 0 | 46（W03/W07/W08） | 409 `RCS-3005` | OK v2，vehicles=6 |
| LINE-A | valid=true | 0 | 27（W03/W07/W08） | 409 `RCS-3005` | OK v2，vehicles=11 |
| LINE-B | valid=true | 0 | 27（W03/W07/W08） | 409 `RCS-3005` | OK v2，vehicles=9 |
| WH-COLD | valid=true | 0 | 9（W07/W08） | 409 `RCS-3005` | OK v2，vehicles=7 |
| WH-MAIN | valid=true | 0 | 43（W07/W08） | 409 `RCS-3005` | OK v2，vehicles=263 |

**结论：PASS（关闭）**。双向边邻接补全后 E02 不再误判（[mapvalidate.go](file:///workspace/RCS-jt4qm4no/internal/store/mapvalidate.go#L62-L70)），5 张种子图全部可发布；warning 分级 + `force=true` 二次确认语义与 api-contract 4.2.3 一致。

### P1-2 584 车离线自恢复与心跳

场景：**故意在 seed 后 62s 才启动服务**（上版此场景 584 车全部 offline 且永久不可恢复）。

| 观测 | 上版 | 本轮 |
|---|---|---|
| 启动 8s 后 offline 车辆 | 500 | **0** |
| 心跳新鲜（<10s）车辆 | 0 | **584/584** |
| VGW 加载 | 跳过 offline | 500 车全量加载（WH-MAIN） |
| 状态分布 | offline 泛滥 | work 270 / idle 246 / transition 29 / charging 16 / manual 12 / error 11 |

**结论：PASS（关闭）**。VGW 启动预热 `offline→idle`、心跳即在线证据、DB `status=s.status` 允许 offline→idle、worker 仅对心跳超时置离线（[vehicles.go](file:///workspace/RCS-jt4qm4no/internal/store/vehicles.go#L202-L220)）。附带效果：worker 新增 `CloseRecoveredOfflineAlarms`，恢复在线后自动关闭残留离线告警。

### P1-3 车辆指令三态（VGW 分支 / DB issued→acked、failed / WS 回执）

| 项 | 结果 |
|---|---|
| 指令集 | `pause`/`resume`/`cancel_task`/`to_standby`/`to_charge`/`manual`/`auto` 全部受理（缺 `confirm` → `RCS-1001`；idle 车 `pause` → `RCS-3002`） |
| VGW 执行分支 | 7 分支均已实现，车辆状态实际变化（applyControl） |
| DB 三态 | `vehicle_command`：`resume/to_standby/to_charge/manual/auto` 均由 `issued` → **`acked`**，`finished_at` 已写，`error` 为空 |
| 非法指令 | API 层先行拦截（非 7 种指令 → `RCS-1001`），VGW `failed` 分支未被 API 路径触达（代码存在，未实测） |
| WS 回执 | 订阅 `vehicle.command` 收到 `issued`→`acked` 成对事件，`commandId` 与 API 返回值一致（4/4、10/10 组） |
| 事件结构 | `{vehicleId, commandId, command, state, error}`，与 6.3 一致 |

**结论：PASS（关闭）**。上版"`vehicle.command` 被 RT 丢弃、DB 永久 issued"已消除；sched 中错误的 `UPDATE ... SET state=$2` 语句已删除，落库改由 VGW `SetVehicleCommandState` 统一切换。

### P1-4 WS degraded 与关闭帧

| 场景 | 结果 |
|---|---|
| 慢消费者（45s 不读、SO_RCVBUF=4KB） | 收到 **degraded × 30~34**（`mode=polling, pollIntervalMs=3000, reason=queue_overflow`），连接在恢复读取后继续可用 |
| 鉴权失败（非 UUID ticket） | 关闭帧 **4401 "invalid ticket"** |
| 未使用/已消费/过期 ticket | 关闭帧 **4408 "ticket expired"** |
| 写超时关闭帧 4500 | 未触发：拥塞检测（内核发送队列 >128KB）在写之前生效，写循环不进入阻塞写，故 30s 写超时不发生（代码路径存在，[hub.go](file:///workspace/RCS-jt4qm4no/internal/realtime/hub.go#L414-L432)） |

**结论：PASS（关闭原缺陷）**。上版"degraded 阈值不可达、慢消费者静默退出且无关闭帧"已消除；鉴权关闭码符合 api-contract 6.5。

> 但本轮在验证该能力时发现两点新问题（详见 §11）：**degraded 会对健康客户端误报**，且**写循环存在丢失唤醒导致事件滞留**。二者同源（[hub.go:283-360](file:///workspace/RCS-jt4qm4no/internal/realtime/hub.go#L283-L360)），单列为 P2-01/P2-02。

### P1-5 RG-01 发布门禁（docs v1.5 + docs-check）

```text
$ md5sum docs/algorithm-contracts.md
93cf6240c5243480233c6d9cf4ecd1ed  docs/algorithm-contracts.md
$ md5sum <共享 handoff>/algorithm-contracts.md
93cf6240c5243480233c6d9cf4ecd1ed  algorithm-contracts.md
$ make docs-check
docs/algorithm-contracts.md MD5 校验通过
```

内容校验：版本 v1.5、`### 2.6 输出生命周期`、`OL-4`、`PH-10`、`Denial.Reason` 白名单均存在；G-01～G-34 编号齐全（缺失 0 项）；附录含 RG-01 校验命令。

**结论：PASS（关闭）**。

---

## 6. 契约 C-01～C-13 复测

| 编号 | 上版 | 本轮 | 证据 / 变化 |
|---|---|---|---|
| C-01 列表 page/data/failReason | PARTIAL | **PASS** | `limit=500` → 200 条（上限生效）；未分派任务 `vehicleId/vehicleCode=null`（原为空串），`waitReason="优先级 none, 暂不分派"`；失败任务 `failReason` 有值 |
| C-02 告警 suppress/notify/到期 | PARTIAL | **PASS** | suppress 写 `suppressed_until` + 事件；notify 生成 `notify_record`（4 条）**并写 outbox `alarm.notify`**（D-15 修复）；到期按条件重判：电量 18<20 仍成立 → 恢复 `active` 并记 `raise/suppress_expired`（不再"一律恢复"） |
| C-03 告警详情四段 | PASS | **PASS** | `data` + `rule` + `logs[]` + `notify[]`，`detail` 为对象 |
| C-04 发布 RCS-3005 / affected | PARTIAL | **PASS** | 5 张种子图 warning+force 全通过；`affectedVehicles` 与 `affected.vehicles.length` 一致；夹具构造 `load` 任务后 `affectedTasks=1`，`action=replan`、`reason` 齐备 |
| C-05 电梯 action | PASS | **PASS** | `call/confirm_floor/release` 均 accepted；`floor=9` → `RCS-4001`；缺 `confirm` → `RCS-1001`；非法 action → `RCS-1001`；`release` 后 state=idle，`phase=""`（D-14 修复） |
| C-06 区域 mapId + confirm | PARTIAL | **PARTIAL** | 缺 `mapId`/`confirm` → `RCS-1001`；`normal→locking→locked→clearing` 全链路可执行；**clearing 完成自动转 locked 已实现**（worker 日志"区域清场完成，已转 locked"，≤4s）；残留：`locking` 无自动收敛到 `locked`（契约"≤3s 生效"未实现），见 P2-03 |
| C-07 vehicleId 双匹配 | PASS | **PASS** | UUID / `vehicleCode=AGV-001` 过滤均命中 |
| C-08 type→topic 映射与载荷 | PARTIAL | **PASS** | `vehicle.position` 载荷已拍平：`vehicleId,x,y,yaw,floorId,areaId,battery,status,(vehicleCode,stationId,at)`；`vehicle.status`：`vehicleId,status,internalStatus,battery,taskId,updatedAt`；`vehicle.command` 三态齐备；`task.status`：`taskId,status,vehicleId,station,layer,seq,opTime`；`vehicle.command` 事件已接（consumer `topicFor`） |
| C-09 字典 locked 移除 | PASS | **PASS** | 14 键；`locationStatus=[free,occupied]` |
| C-10 MAP-E/W 编码 | PARTIAL | **PASS** | E01/E03/E04/E05/E06/E08、W01/W03/W06/W07 输出结构正确；**MAP-W08 已实现**（未使用站点，5 图均产出）；E02 误判消除 |
| C-11 commState join | FAIL | **PASS** | 每图电梯均建 `resource` 行（WH-MAIN: elevator 2 + charger 3），`GET /elevators` 的 `commState=online` 来自 `resource.comm_state`（单一来源成立） |
| C-12 graph/validate schema | PASS | **PASS** | graph 全字段 + `draftVersion/version`；validate 请求内 `graph` 试算可用 |
| C-13 告警导出 | PASS | **PASS** | UTF-8 BOM；`>90 天` → `RCS-4002`（422） |

---

## 7. 联调项 I-01～I-10

| 编号 | 结论 | 证据 |
|---|---|---|
| I-01 订阅帧 | PASS | `{type:subscribe,mapId,topics,floorIds,areaIds,lastEventId}` 生效；非法 topic → `error RCS-1001`；缺 mapId → `RCS-1001` |
| I-02 事件封包 | PASS | `hello`/`snapshot`/`batch{events[]}`/`error`；`event={eventId,topic,mapId,ts,data}` |
| I-03 车辆指令 | **PASS** | 三态 + WS 回执（同 P1-3） |
| I-04 错误码 | PASS | `RCS-1001`（参数/确认）、`RCS-3002`（状态拒绝/非法转换）、`RCS-3003/3005`（校验阻断/警告）、`RCS-4001`（业务拒绝）、`RCS-4002`（导出口径） |
| I-05 字典 locked | PASS | 见 C-09 |
| I-06 区域 mapId+confirm | PASS | 见 C-06 |
| I-07 电梯 action | PASS | 见 C-05 |
| I-08 续传/批量/降级 | PASS | `lastEventId` 续传：回放批次首事件晚于游标、无重复，随后转入实时批次；degraded/关闭码见 P1-4 |
| I-09 data 数组 + 顶层 page | PASS | `/tasks`、`/alarms` 均为 `data[]` + 顶层 `page` |
| I-10 alarm detail 对象 | PASS | `detail` 为对象；导出不含 detail |

---

## 8. WS 专项

| 项 | 结果 |
|---|---|
| hello | `{connectionId, serverTime, heartbeatSec:25}` 连接即达 |
| snapshot | 首屏含 `overview/vehicles/tasks/alarms/resources`（500 车约 300KB） |
| batch | 50ms 合并窗口，`{type:"batch",events:[...]}`；位置同车合并为最新 |
| 过滤 | `floorIds=[1]` → 283/283 事件 `floorId=1`（嵌套 `data.position.floorId` 已兼容，D-06 修复） |
| 续传 | `lastEventId` 回放 + 实时接管，无重复 |
| 关闭码 | 4401 / 4408 实测（见 P1-4） |
| **事件滞留** | 订阅 `alarm` 仅发单个 notify：25s 内 **0 送达**；时间戳探针（16:01:24.4 与 16:01:40.4 两次 notify）→ 仅在 **16:01:41.2** 收到 1 个批次，首个事件滞留 **16.8s**，与后续事件合并才发出。见 P2-01 |
| **degraded 误报** | 正常快客户端订阅 `vehicle.position` 8s：`degraded×7`、收到 4587 个位置事件（生产 ≈1000/s，实际 ≈570/s，约 **43% 位置事件被丢弃**）；订阅稀疏 topic 也会在订阅后收到 1 次 degraded。见 P2-02 |

---

## 9. 性能（500 车基线，50 并发，15s/接口）

| 接口 | n | errors | P50 | P95 | **P99** | max | rps | 判定 |
|---|---|---|---|---|---|---|---|---|
| `GET /vehicles?limit=50` | 10798 | 0 | 68.7 | 103.2 | **123.5** | 181.2 | 719.9 | PASS |
| `GET /vehicles?limit=200` | 7716 | 0 | 94.1 | 150.3 | **184.2** | 298.5 | 514.4 | PASS |
| `GET /tasks?limit=50` | 25133 | 0 | 27.6 | 56.3 | **73.0** | 118.4 | 1675.5 | PASS |
| `GET /alarms?limit=50` | 27920 | 0 | 24.7 | 50.8 | **65.0** | 114.0 | 1861.3 | PASS |
| `GET /overview` | 29122 | 0 | 23.8 | 48.3 | **62.5** | 105.9 | 1941.5 | PASS |

**结论：PASS**。上版 `/vehicles@50` P99 超限已解决（keyset 分页 + 单 SQL 计数，[vehicles.go](file:///workspace/RCS-jt4qm4no/internal/store/vehicles.go#L102-L180)），全部接口 P99 ≤ 300ms，0 错误；`limit=200` 时 P99=184ms 仍在门限内。

---

## 10. v1.5 增量 R1 / R2 / RG-01

| 项 | 结论 | 证据 |
|---|---|---|
| R1 / G-33 输出生命周期（OL-1～OL-6） | **PASS** | ① 宿主同周期同步消费：`traffic()` 在 `InvokeTraffic` 返回后立即遍历 `out.Grants` 落锁，无跨周期/跨 goroutine 持有（[traffic.go:57-78](file:///workspace/RCS-jt4qm4no/internal/sched/traffic.go#L57-L78)）；② 决策留痕：`OnDecision → InsertPluginDecision → nullableJSON(output)` 在调用栈内**立即 JSON 序列化**，不保存指针（[outbox.go:152-156](file:///workspace/RCS-jt4qm4no/internal/store/outbox.go#L152-L156)）；③ 异步充电分支只传 `out.ChargerID/out.TargetSOC` 的**值拷贝**（[charging.go:60-61](file:///workspace/RCS-jt4qm4no/internal/sched/charging.go#L60-L61)）；④ 重试/跨周期结构 `rt.Locks` 仅存 `{VehicleID,TaskID,Lease}` 值类型；⑤ 插件侧每次 `Arbitrate` 重新分配 `TrafficOutput`（未使用 2 槽复用缓冲），不违反 OL-6；⑥ `go test -race ./...` 无 DATA RACE |
| R2 / G-34 零值插件 | **PASS** | `Registry.Register` 对 `nil` 与 typed-nil/零值实例返回错误（[registry.go](file:///workspace/RCS-jt4qm4no/internal/algo/registry.go#L19-L32)），`TestRegisterRejectsInvalid` 覆盖 nil/typed-nil/合法三态；宿主对 `Registry.Get==nil` 走 fallback 不 panic |
| RG-01 发布门禁 | **PASS** | 见 P1-5：仓库 docs 与共享 v1.5 MD5 一致，`make docs-check` 通过 |

---

## 11. 缺陷与剩余偏差

### 11.1 新增缺陷（本轮发现）

| 编号 | 级别 | 问题 | 复现与证据 | 影响 / 建议 |
|---|---|---|---|---|
| **P2-01** | P2（建议按 P1 处理） | **WS 写循环丢失唤醒，pending 事件滞留**：`writeLoop` 在 congested 分支（[hub.go:325-330](file:///workspace/RCS-jt4qm4no/internal/realtime/hub.go#L325-L330)）与 `popCtrl` 快路径（[hub.go:296-304](file:///workspace/RCS-jt4qm4no/internal/realtime/hub.go#L296-L304)）消费 `c.wake` 后直接 `continue`，未 flush `pending`；此后无新事件则 pending 永不发送 | 订阅 `alarm` 单 topic，单次 `POST /alarms/{id}/notify`：rt:stream 已有事件（16:01:24.410）但客户端 25s 内 0 送达；两次 notify 探针中第一个事件滞留 16.8s，直到第二个事件到达才合并投递 | 告警/任务/指令等稀疏事件秒级~无限期延迟，违反 6.3"变化时推送"与 I-08；修复：在 `popCtrl`/congested 分支后先 flush pending，或用定时器兜底（batch 窗口独立于 wake） |
| **P2-02** | P2 | **degraded 误报 + 位置事件过度丢弃**：① `sendQueueHighWater=128KB` 小于单帧 snapshot（500 车 ≈300KB），订阅后健康客户端必收 1 次 degraded；② 稳态 500 车 2Hz（1000 ev/s）而单连接实际投递 ≈570 ev/s，8s 内 `degraded×7` 且约 43% 位置事件被丢 | `-topics vehicle.position` 8s：batch×11~17、degraded×7、事件 4587 个；`-topics vehicle.command`（无业务事件）仍收 degraded×1 | 前端会误切轮询、位置刷新率下降；修复：高水位按 max(snapshot 尺寸, 1MB) 或改为"连续 N 次写超时"判定；batch 窗口与 wake 解耦（与 P2-01 同批修复） |
| **P2-03** | P2 | **区域 `locking` 无自动收敛**：`normal→locking` 后状态永久停留 `locking`，未实现契约 4.2.4"≤3s 生效、清场完成后自动转 locked"；仅 `clearing→locked` 由 worker 自动完成 | `POST /areas/A2/state {state:locking}` → 响应 `state=locking`；6s 后 DB 仍 `locking`；需再手工 `locked` | 前端无法预期状态收敛；建议 worker 增加 `locking→locked`（区内无车即转）或 sched 周期判定 |
| P3-01 | P3 | `/vehicles` 分页上限为 500，`/tasks` 为 200（api-contract 仅对 tasks 明确"最大 200"） | `GET /vehicles?limit=500` → 500 条 | 建议统一 200 或在契约补充 vehicles 上限 |
| P3-02 | P3 | VGW 启动预热把 seed 的 `offline` 车辆（25 台）一并转 `idle`，系统中无法表达"保持离线"的车辆 | 启动后 `offline` 计数恒为 0 | 建议按 `lifecycle`/配置区分"计划离线"与"心跳丢失" |
| P3-03 | P3 | 未使用过的随机 UUID ticket 返回 4408"ticket expired"（语义应为 invalid） | 关闭帧 4408 | 文案/语义微调 |

### 11.2 上版 P2/P3 关闭情况（报告第 11 节逐条）

| 上版编号 | 项 | 本轮 |
|---|---|---|
| D-06 | WS floor/area 嵌套字段过滤 | **关闭**（283/283） |
| D-07 | 事件载荷与 6.3 不一致 | **关闭**（position/status/command/task.status 对齐；`resource.state`/`elevator.state` 因变更稀疏未观测到，仅记录未覆盖） |
| D-08 | clearing 完成后不自动 locked | **部分关闭**（clearing→locked 已实现；locking 未收敛 → P2-03） |
| D-09 | 电梯 commState 无 resource 行 | **关闭**（每图每梯 1 行） |
| D-10 | MAP-W08 未实现 | **关闭** |
| D-11 | WS 关闭码缺失 | **关闭**（4401/4408；4500 路径存在但不可触发） |
| D-12 | task 字段空串应为 null、limit 未生效 | **关闭** |
| D-13 | seed 任务唯一键冲突丢行 | **关闭**（972） |
| D-14 | idle 电梯 phase 误报 call | **关闭**（`""`） |
| D-15 | notify 无 outbox / suppress 到期不重判 | **关闭** |
| P-01 | `/vehicles` P99 超限 | **关闭**（123.5ms） |
| D-05 | 仓库 docs 版本错位 | **关闭**（RG-01） |

---

## 12. 复测命令清单（可复现）

```bash
# 构建与检查
go build ./... && go vet ./... && go test ./... -count=1
CGO_ENABLED=1 go test -race ./... -count=1

# 迁移与种子
./bin/rcs-migrate              # 3 个文件；再次执行全部"跳过已执行迁移"
RCS_SEED_FORCE=1 ./bin/rcs-seed # maps=5 vehicles=584 tasks=972 alarms=54

# 6 个服务（seed 后 62s 启动，验证离线自恢复）
setsid nohup ./bin/rcs-api|rcs-rt|rcs-ext|rcs-vgw|rcs-sched|rcs-worker

# P1-1
POST /api/v1/maps/{id}/validate  {}                       # 5 图 valid=true blocking=0
POST /api/v1/maps/{id}/publish   {"force":false}          # 409 RCS-3005
POST /api/v1/maps/{id}/publish   {"force":true}           # OK versionNo=2

# P1-2
psql -c "select status,count(*) from rcs.vehicle group by 1"
psql -c "select count(*) from rcs.vehicle where now()-last_heartbeat_at < interval '10 seconds'"  # 584

# P1-3
POST /api/v1/vehicles/{id}/control {"command":"to_standby","confirm":true}
psql -c "select command,state,finished_at from rcs.vehicle_command order by issued_at desc"
wsclient -topics vehicle.command     # issued → acked

# P1-5
md5sum docs/algorithm-contracts.md && make docs-check

# 性能
python3 loadgen.py "/api/v1/vehicles?mapId=<id>&limit=50" 50 15
```

---

## 13. 结论摘要

- **P1 5/5 关闭**：地图发布主流程恢复、车队离线可自恢复、指令三态与 WS 回执落地、WS 降级/关闭码符合契约、文档门禁通过。
- **P2 未清零**：新增 **P2-01（WS 事件滞留）**、**P2-02（degraded 误报/丢帧）**，以及 **P2-03（locking 不自动收敛）**；前两项同源于 `hub.writeLoop` 的唤醒/flush 时序，建议一并修复并补充"过滤订阅 + 稀疏事件"与"订阅即降级"回归用例。
- **P3 残留 3 项**（分页上限口径、计划离线不可表达、4408 文案），不阻断发布。
- 构建/静态检查/单测/`-race`/迁移/种子/性能全部通过，无新增回归失败。

**下一步**：后端修复 P2-01/P2-02（同一处写循环）+ P2-03 后，本轮只需回归 WS 专项与区域状态机，其余项可沿用本报告结论。
