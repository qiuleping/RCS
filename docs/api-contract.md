# 中力 RCS 调度系统 v1.0 接口契约

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-API-001 |
| 版本 | v1.0（方案稿，待评审确认） |
| 日期 | 2026-12-17 |
| 上游依据 | RCS-SRS-001 v1.0、RCS-SCOPE-001（116 条）、对接协议 V2.13 |
| 配套文档 | [系统架构](architecture.md) ｜ [数据模型](data-model.md) ｜ [算法契约](algorithm-contracts.md) ｜ [需求落位](traceability.md) |
| 效力 | 本文件与 `contracts/` 下的 OpenAPI/Proto/Event Schema 共同构成接口唯一事实源；二者冲突时以本文件为准并回改契约文件 |

---

## 1. 契约分层与治理

### 1.1 四类契约

| 层 | 使用方 | 载体 | 变更规则 | 对应需求 |
| --- | --- | --- | --- | --- |
| C1 对外协议接口 | WMS/MES/ERP | `contracts/openapi/ext-v2.0.yaml` | 路径固定 `v2.0`；新增可选字段为兼容变更；删字段/改语义为破坏性变更（v1.1 治理） | EXT-001、EXT-016(v1.1) |
| C2 管理端 BFF | Vue 前端 | `contracts/openapi/bff-v1.yaml` | 破坏性变更 CI 拦截（`oasdiff breaking`）或显式升版本 | SYS-004、UI 全部 |
| C3 模块间同步接口 | 服务进程之间 | `contracts/proto/*.proto` | `buf breaking` 门禁 | SYS-003 |
| C4 异步事件 | 服务进程之间、推送通道 | `contracts/events/*.schema.json` | 事件只增字段；消费方必须容忍未知字段 | EXT-011、UI-011 |

### 1.2 代码生成与 CI 门禁

| 环节 | 工具（建议） | 门禁 |
| --- | --- | --- |
| 服务端接口 | `oapi-codegen` 生成 Go server interface | 编译失败即阻断 |
| 前端类型与客户端 | `openapi-typescript` + `openapi-fetch` | 前端不得手写重复模型（SYS-004 判据 1） |
| Proto | `buf generate`（Go + TS） | `buf breaking --against .git#branch=main` |
| 事件 Schema | `jsonschema` 校验 + 契约测试 | 消费方契约测试失败即阻断 |
| 破坏性检查 | `oasdiff breaking` | CI 失败或要求升版本（判据 2） |
| 变更记录 | `contracts/CHANGELOG.md` | 每个接口改动必须有一条记录（判据 3） |

---

## 2. 通用约定

### 2.1 时间、坐标、标识

| 项 | 约定 | 依据 |
| --- | --- | --- |
| 时区 | 存储 `timestamptz`，展示与接口统一 `Asia/Shanghai` | NFR-021 |
| 对外时间格式 | 输出 ISO 8601 带毫秒与偏移：`2026-12-17T10:24:08.123+08:00`；入参兼容 `2011-08-18 14:24:08` 与 ISO 8601 | EXT-001 判据 4、D-01 |
| 内部时间格式 | 同上（不得输出本地无偏移字符串） | SYS-005 |
| 坐标 | `Point [x,y]` 米、右手系；`Pose2D [x,y,yaw]`，yaw 弧度逆时针为正，精度 0.01m / 0.001rad | 附录 A.5 |
| 内部实体 ID | UUIDv7（时间有序，便于索引） | — |
| 外部任务 ID | `(ClientId, Data.Id)` 复合唯一；`Data.Id` 原样保存用于追溯 | SCH-008、R11 |
| 车辆标识 | `vehicle.code`（现场编码，如 `AGV-001`），外部可见 | VEH-002 |
| 站点标识 | `station_id` 在地图内唯一；对外只传 `Station` + `Layer`，不传内部主键 | SYS-002、EXT-002 |

### 2.2 统一响应信封

**对外协议（C1）** 必须严格遵守协议大小写（大驼峰，禁止序列化框架改写）：

```json
{
  "ReqId": "20261217-000001",
  "IsSuccess": true,
  "ErrorCode": 0,
  "Message": "",
  "Data": {}
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| ReqId | String | 网络流水号；响应回显请求值 |
| IsSuccess | Boolean | 业务是否成功 |
| ErrorCode | Int8 | 0 或省略表示成功；非 0 见 6.1 |
| Message | String | 可读说明，不含堆栈/实现细节（EXT-017 判据 2） |
| Data | Object | 业务数据，失败时可为空对象 |

**管理端 BFF（C2）** 使用小驼峰 + 字符串错误码（便于前端分支与国际化预留）：

```json
{
  "code": "OK",
  "message": "",
  "traceId": "01HG7...",
  "data": {},
  "page": { "total": 1280, "nextCursor": "eyJ0IjoxNz...", "hasMore": true }
}
```

| 字段 | 说明 |
| --- | --- |
| code | `OK` 或 `RCS-<域>-<4位>`（见 6.2） |
| traceId | 链路追踪 ID，前端报错时展示 |
| page | 仅分页接口返回；`total` 在 keyset 分页下为"约数"（`totalExact=false`） |

### 2.3 HTTP 约定

| 项 | 约定 |
| --- | --- |
| 方法 | 对外协议仅 `POST`；BFF 使用 `GET/POST/PUT/PATCH/DELETE` |
| 内容类型 | `application/json; charset=utf-8` |
| 业务失败 | **HTTP 200** + `IsSuccess=false`（协议要求）；只有网关级错误用 4xx/5xx |
| 参数校验失败 | HTTP 200 + `ErrorCode=1`（对外）；BFF 用 HTTP 400 + `RCS-1001` |
| 限流 | HTTP 429 + `Retry-After`；对外协议同时 `IsSuccess=false, ErrorCode=8` |
| 请求大小 | 对外 ≤1MB；BFF ≤10MB（地图导入单独 50MB） |
| 幂等 | 写接口带幂等键，见 2.5 |
| 追踪 | 请求头 `X-Request-Id`（可选）、`traceparent`（W3C） |

### 2.4 鉴权

| 通道 | 方式 | 失败返回 |
| --- | --- | --- |
| 对外协议 | `ClientId`（报文内）+ IP 白名单；可选 `X-Rcs-Timestamp` + `X-Rcs-Signature`（HMAC-SHA256，签名串=`timestamp + "\n" + rawBody`）；TLS 必开 | `ErrorCode=6`，记录来源 IP |
| 管理端 | `Authorization: Bearer <JWT>`；访问令牌 30min，刷新令牌 7d | HTTP 401 + `RCS-2001` |
| WebSocket | 先调 `GET /api/v1/realtime/ticket` 取一次性票据（60s），再 `wss://.../ws/v1?ticket=...` | 关闭码 4401 |
| 服务间 | mTLS + 内部 Token | gRPC `UNAUTHENTICATED` |

### 2.5 幂等

| 场景 | 幂等键 | 存储 | 窗口 |
| --- | --- | --- | --- |
| 外部任务下发 | `(ClientId, Data.Id)` | PG 唯一约束（最终）+ Redis 响应副本（加速） | 永久（PG） |
| 外部任意请求重放 | `(ClientId, ReqId)` | Redis `rcs:idem:req:{clientId}:{reqId}` | 24h（可配） |
| BFF 危险写操作 | 请求头 `Idempotency-Key` | Redis `rcs:idem:api:{key}` | 10min |
| 事件消费 | `eventId` | Redis `rcs:dedup:ev:{eventId}` + 业务唯一约束 | 24h |

**规则**：同键重复请求必须返回**与首次完全一致**的响应体（含失败结论）；Redis 命中失败时由 PG 唯一约束兜底，不得产生第二条任务（SCH-008 判据 5）。

### 2.6 限流

| 对象 | 默认阈值 | 维度 | 超限行为 |
| --- | --- | --- | --- |
| 外部 ClientId | 100 TPS 突发放行，稳态 50 TPS | `clientId` | 429 + `ErrorCode=8`（NFR-003 判据 2） |
| 单 IP | 200 TPS | IP | 429 |
| BFF 用户 | 20 QPS | userId | 429 + `RCS-9002` |
| WS 订阅 | 每连接 ≤200 主题、≤5000 事件/s | connection | 丢弃最旧 + 告警 |

限流计数在 Redis（`rcs:rl:*`，TTL 1s～1min）；Redis 不可用时降级为实例内令牌桶（NFR-024）。

---

## 3. 对外协议接口（C1）

> 全部路径前缀 `/ep/rcs/v2.0`。以下 `Data` 字段为协议口径，大小写必须一致。

### 3.1 接口总表

| # | 接口 | 方法/路径 | 方向 | 需求 | v1.0 |
| --- | --- | --- | --- | --- | --- |
| 1 | 发布任务 | POST `/ep/rcs/v2.0/task` | 外部 → RCS | EXT-002 | ✅ |
| 2 | 取消任务 | POST `/ep/rcs/v2.0/task/cancel` | 外部 → RCS | EXT-003 | ✅ |
| 3 | 调整优先级 | POST `/ep/rcs/v2.0/task/priority` | 外部 → RCS | EXT-005 | ✅ |
| 4 | 任务状态查询 | POST `/ep/rcs/v2.0/task/status` | 外部 → RCS | EXT-006 | ✅ |
| 5 | 任务状态反馈 | POST `/external/v2.0/task/status` | RCS → 外部 | EXT-007 | ✅ |
| 6 | 资源控制 | POST `/external/v2.0/resource/ctrl` | RCS → 外部 | EXT-008 | ✅ |
| 7 | 强制清除任务 | POST `/ep/rcs/v2.0/task/clear` | 外部 → RCS | EXT-004 | v1.1 |
| 8–10 | 消息订阅（3 类） | 外部订阅地址 | RCS → 外部 | EXT-009 | v1.1 |

### 3.2 发布任务 `POST /ep/rcs/v2.0/task`

**请求**

```json
{
  "ReqId": "20261217-000001",
  "ClientId": "WMS-SH-01",
  "ReqTime": "2026-12-17T10:24:08.123+08:00",
  "Data": {
    "Id": "WMS-T-20261217-0001",
    "Priority": "normal",
    "MachineType": "LIFT-1500",
    "VehicleId": "",
    "Token": "",
    "CarrierNo": "TTV7-0001",
    "Tasks": [
      {
        "Type": "load",
        "Station": "WH2F-001-01",
        "Layer": 2,
        "Token": "",
        "IsSave": true,
        "StationInfos": { "Approach": "front" },
        "CarrierInfos": []
      },
      { "Type": "unload", "Station": "WH2F-012-03", "Layer": 2 }
    ]
  }
}
```

| 字段 | 类型 | 必填 | 校验规则 | 失败错误码 |
| --- | --- | --- | --- | --- |
| ReqId | String(1..64) | 是 | 非空；同 ClientId 下 24h 内唯一 | 1 |
| ClientId | String(1..64) | 是 | 必须已注册且启用 | 6 |
| ReqTime | DateTime | 是 | 两种格式兼容；偏差 >10min 告警不拒绝 | 1 |
| Data.Id | String(1..64) | 是 | 非空；`(ClientId, Id)` 幂等 | 1 |
| Data.Priority | Enum | 是 | `high`/`normal`/`low`/`none` | 1 |
| Data.Tasks | Array(1..20) | 是 | 非空；动作按序执行 | 1 |
| Task.Type | Enum | 是 | 9 种之一；本系统直接执行 `load`/`unload`，其余 7 类透传 | 1 / 3 |
| Task.Station | String | 是 | 外部编码 → 映射；未映射返回 5 | 5 |
| Task.Layer | UInt8 | 是 | 1..N（该地图楼层数） | 1 |
| Data.VehicleId | String | 否 | 指定车辆必须在线且可用，**不可静默改派** | 4 |
| Data.MachineType | String | 否 | 已配置车型 | 4 |
| Data.Token | String | 否 | 与车辆令牌匹配 | 4 |
| Data.CarrierNo | String | 否 | `{型号}-{序号}`，多载具逗号分隔；仅作业 RCS | 1 |
| Task.IsSave / StationInfos / CarrierInfos / Task.Token | Any | 否 | 透传并落库留痕（语义待协议补充） | — |

**成功响应**

```json
{
  "ReqId": "20261217-000001",
  "IsSuccess": true,
  "ErrorCode": 0,
  "Message": "",
  "Data": { "Id": "WMS-T-20261217-0001", "Status": "wait", "CreatedAt": "2026-12-17T10:24:08.345+08:00" }
}
```

**失败响应（示例：编码未映射）**

```json
{
  "ReqId": "20261217-000001",
  "IsSuccess": false,
  "ErrorCode": 5,
  "Message": "点位编码未映射: WH2F-999-01",
  "Data": {}
}
```

**处理顺序（必须在同一事务内完成前 5 步）**：① 鉴权 → ② 结构校验 → ③ 编码映射 → ④ 车型/车辆/区域能力校验 → ⑤ 落库 `task(wait)` + `task_action` + `idempotency_record` + `outbox_event` → ⑥ 返回。任一步失败**不得留下半成品任务**（EXT-002 判据 3）。

### 3.3 取消任务 `POST /ep/rcs/v2.0/task/cancel`

```json
{ "ReqId": "r-2", "ClientId": "WMS-SH-01", "ReqTime": "2026-12-17T10:30:00+08:00",
  "Data": { "Id": "WMS-T-20261217-0001" } }
```

| 场景 | IsSuccess | ErrorCode | Message 示例 |
| --- | --- | --- | --- |
| `wait` 状态 | true | 0 | — |
| 非 `wait` | false | 3 | `任务当前状态为 load，仅 wait 状态可取消` |
| 不存在 | false | 2 | `任务不存在` |

取消成功副作用：状态置 `cancel` → 写 `task_event` + 终态回调 + 释放站点/路段/电梯/库位占用（EXT-003 判据 4）。**仅能取消本 ClientId 的任务**（越权返回 2）。

### 3.4 调整优先级 `POST /ep/rcs/v2.0/task/priority`

```json
{ "ReqId": "r-3", "ClientId": "WMS-SH-01", "ReqTime": "2026-12-17T10:31:00+08:00",
  "Data": { "Id": "WMS-T-20261217-0001", "Priority": "high" } }
```

规则：仅 `wait` 可调；`none` 表示不再分派但状态仍为 `wait`；调整前后值写 `task_event`（EXT-005 判据 4）。非 `wait` 返回 `ErrorCode=3`。

### 3.5 任务状态查询 `POST /ep/rcs/v2.0/task/status`

```json
{ "ReqId": "r-4", "ClientId": "WMS-SH-01", "ReqTime": "2026-12-17T10:32:00+08:00",
  "Data": { "Id": "WMS-T-20261217-0001" } }
```

```json
{ "ReqId": "r-4", "IsSuccess": true, "ErrorCode": 0, "Message": "",
  "Data": { "Id": "WMS-T-20261217-0001", "Status": "load", "VehicleId": "AGV-007",
            "Station": "WH2F-001-01", "Layer": 2, "OpTime": "2026-12-17T10:31:58.012+08:00" } }
```

| 约束 | 说明 |
| --- | --- |
| 一致性 | 与最近一次状态反馈同源（同一 `task.status` + `status_seq`），清空 Redis 仍正确（SYS-005 判据 4） |
| 未分派 | `VehicleId` 为空字符串，结构仍然合法（判据 1） |
| 不存在 | `IsSuccess=false, ErrorCode=2`（判据 2） |
| 性能 | P99 ≤300ms @500 车（判据 4）；读走 `task` 主键 + Redis 3s 缓存 |

### 3.6 任务状态反馈（RCS → 外部）`POST /external/v2.0/task/status`

请求体（由 RCS 生成，`ReqId` 全局唯一）：

```json
{ "ReqId": "FB-01HG7Z9K3T2Q4W", "ClientId": "WMS-SH-01",
  "ReqTime": "2026-12-17T10:31:58.120+08:00",
  "Data": { "Id": "WMS-T-20261217-0001", "Status": "load", "Station": "WH2F-001-01",
            "Layer": 2, "VehicleId": "AGV-007", "OpTime": "2026-12-17T10:31:58.012+08:00" } }
```

外部响应：

```json
{ "ReqId": "FB-01HG7Z9K3T2Q4W", "IsSuccess": true, "ErrorCode": 0, "Message": "" }
```

| 规则 | 说明 | 依据 |
| --- | --- | --- |
| 触发 | 每次状态变化触发一次；**终态必有且仅一次成功** | EXT-007 判据 1 |
| 失败判定 | 网络失败、超时、非 200、`IsSuccess=false` 均视为失败 | 判据 3 |
| 重试 | 指数退避 1s/5s/30s/2m/10m（可配，最多 8 次），超限进补偿队列 + 告警 | 判据 2、EXT-011 |
| 去重 | 外部按 `ReqId` 去重；RCS 保证同一 `(TaskId, StatusSeq)` 只成功一次 | EXT-018 判据 3 |
| 可选字段 | `Layer` 作为可选附加字段输出（C-04/D-03） | 判据 5 |
| 超时 | 连接 3s / 总 5s（可配） | EXT-011 判据 1 |

### 3.7 资源控制（RCS → 外部）`POST /external/v2.0/resource/ctrl`

```json
{ "ReqId": "RC-01HG7Z...", "ClientId": "WMS-SH-01", "ReqTime": "2026-12-17T11:00:00+08:00",
  "Data": { "Operator": "RCS", "ResType": "location", "ResId": "WH2F-001-01",
            "Action": "occupied", "Params": { "TaskId": "WMS-T-20261217-0001" } } }
```

| 字段 | 取值 | 校验 |
| --- | --- | --- |
| ResType | `location` / `station` | 其他值不下发并记录（EXT-008 判据 2） |
| ResId | 按 C-02 口径转换（默认 `{区域}-{列:3}-{深度:2}`，可配置开关） | 非法格式返回失败 |
| Action | `free` / `occupied` / `lock` / `release` | 其他值不下发 |
| Params | 透传参数 | 可选 |

失败处理：记录 `ext_message_log` + 告警；同一资源连续失败达阈值（默认 3）提示人工核对（判据 3）。

### 3.8 强制清除（v1.1，仅占位）

`POST /ep/rcs/v2.0/task/clear` 不在 v1.0 交付；收到调用返回 `ErrorCode=3` + `Message="v1.0 不提供该接口"`，并记录调用（避免集成方静默失败）。

---

## 4. 管理端 BFF 接口（C2）

前缀 `/api/v1`。全部接口要求 JWT + RBAC；涉及区域的接口再经 `area_acl` 过滤（ARE-005）。

### 4.1 接口清单

| 域 | 方法与路径 | 说明 | 需求 |
| --- | --- | --- | --- |
| 认证 | POST `/auth/login` | 账密登录，返回 access/refresh | NFR-017 |
| | POST `/auth/refresh` | 刷新令牌 | NFR-017 |
| | POST `/auth/logout` | 注销（写吊销名单） | NFR-017 |
| | GET `/auth/profile` | 当前用户 + 角色 + 可访问区域 | NFR-017、ARE-005 |
| 全局 | GET `/overview` | 现场概览（车辆/任务/告警计数） | UI-001 |
| | GET `/dict/enums` | 枚举字典（唯一出处） | EXT-010 |
| 地图 | GET `/maps` | 地图列表（含车辆/区域/站点数、发布版本） | MAP-002 |
| | POST `/maps` / PATCH `/maps/{id}` | 新建/改属性 | MAP-002 |
| | GET `/maps/{id}/graph` | 运行/编辑图数据（站点、边、区域、库位） | MAP-004、UI-006 |
| | PUT `/maps/{id}/graph` | 保存草稿（增量 diff + 版本号乐观锁） | MAP-004 |
| | POST `/maps/{id}/validate` | 静态校验（阻断/警告两级 + 定位） | MAP-006 |
| | POST `/maps/{id}/publish` | 发布（二次确认 + 校验通过 + 审计） | MAP-003、MAP-009 |
| | POST `/maps/{id}/rollback` | 回滚到指定版本 | MAP-003 |
| | GET `/maps/{id}/versions` | 版本列表与变更摘要 | MAP-003 |
| | GET `/maps/{id}/export` / POST `/maps/{id}/import` | 导入导出 | MAP-007 |
| | GET/POST `/maps/{id}/point-mappings` | 点位映射查询/维护/批量导入 | MAP-008、EXT-015 |
| | GET `/maps/{id}/stats` | 主干/分支里程与站点数 | MAP-005 |
| 区域 | GET `/areas`、PATCH `/areas/{id}` | 区域列表/容量与边界 | ARE-001/002 |
| | POST `/areas/{id}/state` | 封锁/清场/恢复（二次确认 + 审计） | ARE-004 |
| | GET `/areas/{id}/vehicles` | 区内车辆与清场进度 | ARE-004 |
| 场景 | GET/POST/PATCH `/scenes` | 场景配置与隔离 | SCN-001 |
| 车辆 | GET `/vehicles` | 列表（状态/电量/地图/区域/在线） | UI-004 |
| | GET `/vehicles/{id}` | 详情（含能力、令牌、版本） | VEH-001、VEH-009 |
| | POST `/vehicles/{id}/control` | 暂停/恢复/回待命/回充电/切手动（二次确认） | VEH-007、UI-004 |
| | GET `/vehicle-types`、PUT `/vehicle-types/{id}` | 车型能力模型 | VEH-001 |
| | GET `/vehicles/{id}/state-mapping` | 状态映射表 | VEH-006 |
| 任务 | GET `/tasks` | keyset 分页 + 多维筛选 | UI-003 |
| | GET `/tasks/{id}` | 详情（动作、时间线、资源占用、原始报文） | UI-003、SCN-003 |
| | POST `/tasks/{id}/cancel` | 取消（仅 wait） | EXT-003 |
| | POST `/tasks/{id}/priority` | 调优先级 | EXT-005 |
| | POST `/tasks/{id}/manual-finish` | 人工强制完成（二次确认 + 审计） | FLR-007 |
| | GET `/tasks/export` | 导出当前筛选结果（脱敏） | UI-003、NFR-019 |
| 资源 | GET `/resources` | 五类资源列表（按类型/楼层/区域/状态筛选） | RES-008、UI-005 |
| | GET `/resources/{id}` | 详情 + 状态历史 | RES-008 |
| | POST `/resources/{id}/release` | 强制释放（审计） | RES-007、UI-005 |
| | POST `/resources/{id}/disable` / `/reset` | 停用/复位 | UI-005 |
| | GET `/locations` | 库位状态查询 | RES-009 |
| 电梯 | GET `/elevators`、GET `/elevators/{id}` | 电梯状态/服务楼层/门状态/方向 | FLR-001、FLR-006 |
| | POST `/elevators/{id}/manual` | 手动呼梯/放行/确认楼层（审计） | FLR-007 |
| | GET `/elevators/{id}/trips` | 进行中与历史乘梯流程（七阶段时间戳） | FLR-002 |
| 告警 | GET `/alarms`、GET `/alarms/{id}` | 告警列表/详情（含通知记录） | NET-003/004/005 |
| | POST `/alarms/{id}/ack` / `/close` | 确认/关闭（留痕） | UI-007 |
| | GET/POST/PATCH `/alarm-rules` | 规则与分级配置 | NET-003 |
| 配置 | GET/PUT `/config` | 参数读写（校验 + 审计 + ≤30s 生效） | SYS-006、UI-009 |
| | GET `/config/changes` | 变更历史（人/前后值/生效时间） | SYS-006 |
| | POST `/config/test-connection` | 外部系统连通自检 | UI-009 |
| 对接 | GET/POST/PATCH `/clients` | 外部系统注册、回调地址、白名单、密钥轮换 | EXT-012/014 |
| | GET `/ext/messages` | 报文日志（脱敏、按任务/时间/接口检索） | EXT-013 |
| | POST `/ext/messages/{id}/replay` | 报文重放（复现幂等） | EXT-013 |
| | POST `/ext/mock/scenario` | Mock 场景（成功/失败/超时/乱序） | EXT-013 |
| | GET `/ext/reconcile` | 对账差异与补发结果 | EXT-018 |
| 算法 | GET `/algorithms`、PUT `/algorithms/{kind}/params` | 插件与参数（热生效） | ALG-001、SYS-006 |
| | GET `/algorithms/{kind}/decisions` | 决策留痕（候选、评分、耗时） | SCH-005 判据 1 |
| 审计 | GET `/audit` | 按人/时间/类型检索、导出 | NFR-018、UI-009 |
| 权限 | GET/POST `/users`、`/roles` | 用户与角色管理 | NFR-017 |
| 运维 | GET `/internal/build` | 版本、提交号、构建时间 | NFR-022 |
| | GET `/metrics`（内网） | Prometheus | NFR-015 |
| | GET `/healthz`、`/readyz`（内网） | 健康检查 | NFR-016 |
| 实时 | GET `/realtime/ticket` | WS 一次性票据 | UI-011 |
| | GET `/realtime/snapshot` | 降级轮询/首屏快照（`since` 增量） | UI-011 |

### 4.2 关键接口详述

#### 4.2.1 任务列表 `GET /api/v1/tasks`

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| status | Enum[] | 8 状态多选 |
| priority | Enum[] | 4 档 |
| mapId / sceneId / areaId | String | 维度筛选（areaId 受 ACL 限制） |
| vehicleId / clientId | String | — |
| keyword | String | `Id`/外部任务 ID/载具号 |
| from / to | DateTime | 创建时间范围（**必填**，默认近 7 天，防止全表扫描） |
| cursor / limit | String / Int | keyset 分页，`limit` 默认 50、最大 200 |
| sort | String | 默认 `createdAt desc` |

响应（`data`）：

```json
{
  "items": [{
    "id": "018f...", "extTaskId": "WMS-T-20261217-0001", "clientId": "WMS-SH-01",
    "status": "load", "priority": "normal", "vehicleId": "AGV-007", "vehicleCode": "AGV-007",
    "mapId": "m1", "sceneId": "s1", "currentStation": "WH2F-001-01", "currentLayer": 2,
    "waitReason": null, "createdAt": "2026-12-17T10:24:08.345+08:00",
    "dispatchedAt": "2026-12-17T10:24:09.010+08:00", "finishedAt": null, "version": 6
  }],
  "page": { "total": 1280, "totalExact": false, "nextCursor": "eyJ0IjoxNz...", "hasMore": true }
}
```

性能：10 万条规模筛选响应 ≤2s（UI-003 判据 1）；实现靠 `(created_at desc, id)` 与 `(status, priority, created_at)` 索引 + 时间范围强制。

#### 4.2.2 任务详情 `GET /api/v1/tasks/{id}`

返回四段：`summary`（基本状态）、`actions[]`（每个动作状态与时间）、`timeline[]`（全部状态变更，含来源）、`resources[]`（占用明细）。时间线与实际状态变更一一对应（UI-003 判据 2）。

```json
{
  "id": "018f...", "status": "load",
  "actions": [
    { "seq": 1, "type": "load", "station": "WH2F-001-01", "layer": 2,
      "status": "running", "startedAt": "2026-12-17T10:31:50+08:00" },
    { "seq": 2, "type": "unload", "station": "WH2F-012-03", "layer": 2, "status": "pending" }
  ],
  "timeline": [
    { "seq": 1, "from": null, "to": "wait", "source": "external", "operator": "WMS-SH-01",
      "at": "2026-12-17T10:24:08.345+08:00", "reason": null },
    { "seq": 2, "from": "wait", "to": "dispatch", "source": "system", "operator": "dispatch-default",
      "at": "2026-12-17T10:24:09.010+08:00", "reason": "vehicle assigned" }
  ],
  "resources": [
    { "type": "station", "id": "WH2F-001-01", "from": "2026-12-17T10:24:09+08:00", "to": null }
  ]
}
```

#### 4.2.3 地图发布 `POST /api/v1/maps/{id}/publish`

请求：`{ "versionNote": "调整 2F 主干道", "force": false }`（`force` 仅对警告有效，阻断级不可强制）。
响应：`{ "versionNo": 7, "publishedAt": "...", "affectedVehicles": 12, "affectedTasks": 3, "validation": {"blocking": 0, "warnings": 2} }`。
副作用：生成不可变快照 → 通知调度核心热切换 → ≤3s 内受影响车辆待命/重规划（MAP-009 判据 1）→ 写审计。
失败：存在阻断问题时 HTTP 409 + `RCS-3003` + 定位清单。

#### 4.2.4 区域封锁 `POST /api/v1/areas/{id}/state`

请求：`{ "state": "locking", "reason": "消防演练", "confirm": true }`；`state` ∈ `normal`/`locking`/`locked`/`clearing`/`disabled`。
响应：`{ "state": "locking", "vehiclesInArea": 5, "clearingProgress": 0 }`；≤3s 生效（ARE-004 判据 1），清场完成后自动转 `locked`。

#### 4.2.5 车辆控制 `POST /api/v1/vehicles/{id}/control`

请求：`{ "command": "pause", "params": {}, "confirm": true }`；`command` ∈ `pause`/`resume`/`cancel_task`/`to_standby`/`to_charge`/`manual`/`auto`。
响应：`{ "commandId": "...", "state": "issued", "timeoutMs": 5000 }`；后续经 WS `vehicle.command` 推送 `issued`/`acked`/`failed` 三态（VEH-007 判据 1）。
冲突：暂停后调度核心不得再派单；若已有在途任务则挂起并标记原因（G-04）。

#### 4.2.6 配置更新 `PUT /api/v1/config`

请求：`{ "scope": "scene:s1", "items": [{ "key": "charge.forceThreshold", "value": 20 }] }`
响应：`{ "applied": 1, "effectiveAt": "2026-12-17T11:00:12+08:00" }`（≤30s 生效，SYS-006）。
非法：HTTP 422 + `RCS-7001` + `field` 定位；写 `config_change_log`（人/前后值/生效时间）。

---

## 5. 模块间接口（C3/C4）

### 5.1 gRPC 服务

```protobuf
// contracts/proto/task/v1/task.proto
service TaskService {
  rpc CreateTask(CreateTaskRequest) returns (CreateTaskResponse);   // 幂等：client_id + ext_task_id
  rpc CancelTask(CancelTaskRequest) returns (CancelTaskResponse);   // 仅 wait
  rpc UpdatePriority(UpdatePriorityRequest) returns (UpdatePriorityResponse);
  rpc GetTask(GetTaskRequest) returns (TaskView);                   // 只读，供 ext/api 查询
  rpc ListActiveTasks(ListActiveTasksRequest) returns (stream TaskView); // 世界态重建
  rpc ApplyStage(ApplyStageRequest) returns (ApplyStageResponse);   // 唯一状态写入口
}
```

| 服务 | 方法 | 调用方 → 提供方 | 超时 | 幂等 |
| --- | --- | --- | --- | --- |
| TaskService | Create/Cancel/UpdatePriority | `rcs-ext`/`rcs-api` → `rcs-sched` | 2s | 是（业务键） |
| TaskService | GetTask | `rcs-ext`/`rcs-api` → `rcs-sched`（未命中转 PG） | 300ms | 只读 |
| SchedulerService | GetSnapshot / GetShardLeader | `rcs-api` → `rcs-sched` | 500ms | 只读 |
| SchedulerService | PublishMap / SetAreaState / ControlVehicle | `rcs-api` → `rcs-sched` | 3s | 是（`request_id`） |
| FleetService | SendOrder / Control | `rcs-sched` → `rcs-vgw` | 1s | 是（`order_id`） |
| FleetService | StreamTelemetry | `rcs-vgw` → `rcs-sched` | 流 | 事件 ID 去重 |
| ResourceService | Reserve/Occupy/Release | `rcs-sched` → 设备适配层 | 设备超时（可配） | 是（`reservation_id`） |
| ElevatorService | Call/Enter/SelectFloor/Exit/Release | `rcs-sched` → `rcs-vgw`（梯控适配） | 阶段超时（可配） | 是（`trip_id`+阶段） |
| AlgoHost | （进程内 Go 接口，非 gRPC） | `rcs-sched` → 插件 | 见算法契约 | 纯函数 |

**错误模型**：gRPC 状态码 + `details` 中的 `{code, message, retryable}`；`retryable=false` 时调用方不得重试。

### 5.2 异步事件

**统一信封**（Redis Stream 消息体）：

```json
{
  "eventId": "01HG7Z9K3T2Q4W8N5R",
  "type": "task.stage_changed",
  "version": 1,
  "occurredAt": "2026-12-17T10:31:58.012+08:00",
  "mapId": "m1",
  "shardKey": "m1",
  "traceId": "4bf92f3577b34da6",
  "payload": { "taskId": "018f...", "from": "dispatch", "to": "load", "seq": 3 }
}
```

| Stream | 生产者 | 消费者 | 消息类型 | 保留 |
| --- | --- | --- | --- | --- |
| `ev:vehicle:{shard}` | `rcs-vgw` | `rcs-sched`（单消费者组，按车保序） | `vehicle.telemetry`、`vehicle.status`、`vehicle.fault`、`order.ack` | MAXLEN 20 万 |
| `cmd:vehicle:{shard}` | `rcs-sched` | `rcs-vgw` | `vehicle.order`、`vehicle.control` | MAXLEN 5 万 |
| `ev:task:{shard}` | `rcs-sched` | `rcs-ext`、`rcs-worker`、`rcs-rt` | `task.created`、`task.stage_changed`、`task.terminal` | MAXLEN 20 万 |
| `ev:resource:{map}` | `rcs-sched`、`rcs-vgw` | `rcs-rt`、`rcs-worker` | `resource.state`、`resource.occupied`、`elevator.phase` | MAXLEN 5 万 |
| `ev:map:{map}` | `rcs-api`（发布） | `rcs-sched`、`rcs-rt` | `map.published`、`area.state` | MAXLEN 1 万 |
| `rt:stream:{map}` | `rcs-rt` 聚合 | `rcs-rt` 各实例 | 前端推送事件（见 6 章） | MAXLEN 20 万 |

**投递保证**：`outbox_event` 落库后才算"已产生"；投递器 `XADD` 成功才标记 `published_at`；重复投递由消费方按 `eventId` 去重。Redis 整体丢失时，投递器从 `outbox_event` 中 `published_at is null` 或最近 1 小时的记录重放。

**消费约定**：`XREADGROUP` + 手动 `XACK`；处理失败进 pending，超过 3 次转 `compensation_task`（PG）；所有消费者必须幂等。

---

## 6. 实时推送通道（C4）

### 6.1 连接与订阅

```
GET /api/v1/realtime/ticket        → { "ticket": "wt-...", "expiresIn": 60 }
WSS /ws/v1?ticket=wt-...
```

客户端首帧：

```json
{ "type": "subscribe",
  "topics": ["vehicle.position", "vehicle.status", "task.status", "resource.state", "elevator.state", "alarm"],
  "mapId": "m1", "floorIds": [2, 3], "areaIds": ["A1", "A2"],
  "lastEventId": "01HG7Z9K3T2Q4W8N5R" }
```

| 字段 | 说明 |
| --- | --- |
| topics | 订阅主题；服务端按角色与 `area_acl` 二次裁剪 |
| mapId | 必填；v1.0 单连接单地图（切换地图重新订阅） |
| floorIds / areaIds | 可选过滤；空表示全部有权限范围 |
| lastEventId | 断线续传游标；为空则先推快照 |

### 6.2 消息类型

| 方向 | type | 说明 |
| --- | --- | --- |
| S→C | `hello` | `{connectionId, serverTime, heartbeatSec}` |
| S→C | `snapshot` | 全量快照（车辆/任务/资源/电梯/告警计数）+ `snapshotEventId` |
| S→C | `event` | 增量事件（见 6.3） |
| S→C | `batch` | 50ms 窗口合并的一批事件（推荐） |
| S→C | `degraded` | `{mode:"polling", pollIntervalMs:3000, reason:"ws_unavailable / queue_overflow"}` |
| S→C | `error` | `{code, message}`（如订阅越权 `RCS-2003`） |
| S→C | `pong` | 心跳回应 |
| C→S | `subscribe` / `unsubscribe` / `resume` / `ping` | — |

### 6.3 事件结构

```json
{ "type": "event", "eventId": "01HG7Z9...", "topic": "vehicle.position",
  "mapId": "m1", "ts": "2026-12-17T10:31:58.120+08:00",
  "data": { "vehicleId": "AGV-007", "x": 12.34, "y": 5.67, "yaw": 1.571,
            "floorId": 2, "areaId": "A1", "battery": 78, "status": "work" } }
```

| topic | data 关键字段 | 频率上限 | 合并 |
| --- | --- | --- | --- |
| `vehicle.position` | vehicleId, x, y, yaw, floorId, areaId, battery, status | 2Hz/车 | 是（同车仅最新） |
| `vehicle.status` | vehicleId, status（7 种）, battery, taskId, updatedAt | 状态变化时 | 否 |
| `vehicle.command` | vehicleId, commandId, state（issued/acked/failed）, error | 变化时 | 否 |
| `task.status` | taskId, status, vehicleId, station, layer, seq, opTime | 变化时 | 否 |
| `resource.state` | resourceId, type, state, occupied, holder | 变化时 | 是（同资源最新） |
| `elevator.state` | elevatorId, currentFloor, direction, doorState, commState, phase | 变化时 | 是 |
| `alarm` | alarmId, level, objectType, objectId, status, title | 变化时 | 否 |
| `map.published` | mapId, versionNo, affectedVehicles | 事件时 | 否 |
| `area.state` | areaId, state, vehiclesInArea | 事件时 | 是 |

### 6.4 续传、降级与背压

| 场景 | 行为 |
| --- | --- |
| 正常断线重连 | 携 `lastEventId` → 从 `rt:stream:{map}` 该 ID 之后重放（跨实例可续） |
| 游标早于 Stream 起点 | 下发 `snapshot`（含 `snapshotEventId`），前端整体替换 |
| 断网 >5s 恢复 | 必须在 ≤5s 内追平且无重复/丢失（UI-011 判据 1）；前端按 `eventId` 去重 |
| WS 不可用 | 服务端可下发 `degraded`；前端按 ≥3s 轮询 `GET /api/v1/realtime/snapshot?since={lastEventId}`，界面显示"降级模式"（判据 2） |
| 单连接消费过慢 | 服务端合并 + 丢弃最旧位置事件（任务/告警不丢），并下发 `degraded(queue_overflow)` |
| 订阅越权 | 不下发该区域数据并 `error(RCS-2003)`（ARE-005 判据 1） |

### 6.5 心跳与关闭码

| 项 | 值 |
| --- | --- |
| 心跳 | 服务端 25s `ping` / 客户端 25s `pong`；75s 无响应关闭 |
| 关闭码 | 4401 鉴权失败；4403 越权；4408 票据过期；4429 限流；4500 服务端错误 |

---

## 7. 错误码

### 7.1 对外协议错误码（Int8，协议口径）

| ErrorCode | 语义 | HTTP | 典型触发 | Message 示例 |
| --- | --- | --- | --- | --- |
| 0 | 成功 | 200 | — | — |
| 1 | 参数错误 | 200 | 必填缺失、类型不符、枚举非法、Layer 越界、载具格式错 | `参数校验失败: Data.Tasks[0].Station 不能为空` |
| 2 | 任务不存在 | 200 | 查询/取消不存在的任务或非本 ClientId | `任务不存在` |
| 3 | 状态不允许 | 200 | 非 wait 取消/调优先级、v1.1 接口调用 | `任务当前状态为 load，仅 wait 状态可取消` |
| 4 | 资源不足 | 200 | 无可用车/区域满/电梯全不可用/指定车辆不可用 | `无满足条件的车辆: MachineType=LIFT-1500` |
| 5 | 编码映射缺失 | 200 | 外部编码未映射 | `点位编码未映射: WH2F-999-01` |
| 6 | 鉴权失败 | 200 | 未注册 ClientId、白名单外、签名错误 | `鉴权失败` |
| 7 | 系统内部错误 | 200 | 未预期异常（含 panic 兜底） | `系统繁忙，请稍后重试` |
| 8 | 限流 | 429 | 超过 TPS 阈值 | `请求过于频繁` |
| 9–20 | 预留 | — | 新增须登记本表（EXT-017 判据 3） | — |

**约束**：`Message` 不得包含堆栈、表名、SQL、内部枚举（EXT-017 判据 2、EXT-010 判据 1）。

### 7.2 BFF 错误码（字符串）

| code | HTTP | 语义 | 前端处理 |
| --- | --- | --- | --- |
| OK | 200 | 成功 | — |
| RCS-1001 | 400 | 参数校验失败（含 `field`） | 表单定位 |
| RCS-1002 | 409 | 版本冲突（乐观锁） | 提示刷新后重试 |
| RCS-2001 | 401 | 未登录/令牌过期 | 跳登录 |
| RCS-2002 | 403 | 无权限 | 提示并隐藏入口 |
| RCS-2003 | 403 | 区域越权 | 同上 |
| RCS-3001 | 404 | 资源不存在 | 空态 |
| RCS-3002 | 409 | 状态不允许（如非 wait 取消） | 按钮置灰 + 原因 |
| RCS-3003 | 409 | 地图存在阻断问题，禁止发布 | 跳校验结果 |
| RCS-3004 | 409 | 任务仍被引用，无法删除 | 提示 |
| RCS-4001 | 422 | 业务规则拒绝（容量满、车型不可通行） | 展示原因 |
| RCS-5001 | 429 | 限流 | 退避重试 |
| RCS-6001 | 503 | 依赖不可用（PG/Redis/分片无主） | 全局提示 + 自动重试 |
| RCS-7001 | 422 | 配置非法（类型/越界，含 `field`） | 字段定位 |
| RCS-9001 | 500 | 未预期错误（带 traceId） | 提示并上报 |
| RCS-9002 | 429 | 用户级限流 | 退避 |

### 7.3 错误码治理

1. 新增错误码必须同时更新本表、`contracts/CHANGELOG.md` 与前端映射（单一出处，EXT-010）。
2. 内部枚举到协议取值的映射表由 `internal/dict` 唯一维护，接口层只输出协议值。
3. 禁止复用错误码表达新语义；废弃码保留并标注。

---

## 8. 状态机与枚举（契约口径）

### 8.1 任务状态机（8 状态）

```mermaid
stateDiagram-v2
    [*] --> wait
    wait --> dispatch: 分派车辆
    wait --> cancel: 取消
    dispatch --> load: 到达取货位
    dispatch --> unload: 首个动作为放货
    load --> unload: 取货完成
    unload --> finished: 放货完成
    load --> failed
    unload --> failed
    dispatch --> failed: 分派超时/车辆离线
    unload --> finished_manual: 人工确认完成
    finished --> [*]
    finished_manual --> [*]
    failed --> [*]
    cancel --> [*]
```

| 规则 | 内容 |
| --- | --- |
| 可操作状态 | 仅 `wait` 可取消、可调优先级 |
| 终态 | `finished`/`finished_manual`/`failed`/`cancel`，不可再变更 |
| 每次变更 | 带 `seq`（单调递增）、`opTime`、`source`（`external`/`vehicle`/`system`/`manual`） |
| 非法流转 | 拒绝并记 `task_event(type=rejected)` + 日志 |

### 8.2 枚举（唯一出处 `GET /api/v1/dict/enums`）

| 枚举 | 取值 | 数量 |
| --- | --- | --- |
| 任务状态 | wait, dispatch, load, unload, finished, finished_manual, failed, cancel | 8 |
| 任务类型 | wait, standby, load, unload, charge, scan, weight, modify_token, wait_count_down | 9 |
| 优先级 | high, normal, low, none | 4 |
| AGV 状态 | manual, idle, work, charging, offline, error, transition | 7 |
| 库位状态 | free, occupied（另有内部 locked，不对外） | 2 |
| 资源类型 | robot, door, charger, conveyor, elevator, location, station | 7（对外 2 类资源控制 + 5 类调度资源） |
| 资源控制动作 | free, occupied, lock, release | 4 |
| 电梯阶段 | call, door_open, enter_done, door_close, arrive, door_open_exit, exit_done | 7 |
| 告警等级 | info, warn, error, critical | 4（对应 NET-003 分级） |
| 区域状态 | normal, locking, locked, clearing, disabled | 5（ARE-004 五种） |

**映射规则**：内部状态可多于对外枚举；多状态并存时 AGV 状态取最严重者（`offline` > `error` > `manual` > `charging` > `work` > `transition` > `idle`）。

---

## 9. 契约测试与验收对应

| 测试 | 内容 | 对应判据 |
| --- | --- | --- |
| 契约一致性 | 服务实现与 OpenAPI 逐接口比对（`schemathesis`/Dredd） | SYS-004、EXT-001 |
| 字段大小写 | 断言响应 JSON 键为大驼峰、无下划线 | EXT-001 判据 1 |
| 参数校验矩阵 | 每个必填缺失 / 类型错 / 越界各一例 | EXT-002 判据 1、EXT-017 |
| 幂等回放 | 同 `(ClientId, Data.Id)` 发 10 次 → 1 任务；清 Redis 再发 → 仍 1 任务 | SCH-008 判据 1/5 |
| 多 ClientId | 同 `Data.Id` 两个 ClientId → 2 任务，反馈各自来源 | EXT-012 判据 1 |
| 乱序回调 | finished 后补发 dispatch → 状态不倒退并记录 | EXT-011 判据 3 |
| 终态反馈唯一 | 统计外部收到的终态次数 = 1 | EXT-007 判据 1 |
| 实时续传 | 断网 5s 后重连 → 增量完整、无重复、≤5s 追平 | UI-011 判据 1 |
| 契约破坏性检查 | 删字段的 PR 必须 CI 失败 | SYS-004 判据 2 |

---

## 10. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：契约分层与治理、通用约定、对外 9 接口、BFF 全量接口、模块间 gRPC 与事件、WS 实时通道、错误码表、状态机与枚举、契约测试 |
