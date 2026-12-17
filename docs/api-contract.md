# 中力 RCS 调度系统 v1.0 接口契约

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-API-001 |
| 版本 | v1.1（原型对齐裁定后修订；v1.0 为初版） |
| 日期 | 2026-12-17 |
| 对齐裁定 | 原型对齐报告 RCS-PROTO-ALIGN-001 契约侧 C-01～C-13 逐项裁定见附录 A；对前端/后端/算法的影响见附录 B |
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
| code | `OK` 或 `RCS-<域>-<4位>`（见 7.2） |
| traceId | 链路追踪 ID，前端报错时展示 |
| page | 仅分页接口返回，**位于信封顶层**（不在 `data` 内）；`total` 在 keyset 分页下为"约数"（`totalExact=false`） |

**列表接口数据形态（裁定 C-01）**：分页列表的 `data` **直接是数组**，分页信息在顶层 `page`；单对象接口 `data` 为对象。即：

```json
{ "code": "OK", "message": "", "traceId": "...",
  "data": [ { "id": "..." } ],
  "page": { "total": 1280, "totalExact": false, "nextCursor": "eyJ0IjoxNz...", "hasMore": true } }
```

禁止出现 `data.items`、`data.list`、`data.rows` 等嵌套形态；首版 4.2.1 示例中的嵌套写法已按本条纠正（实现 `httpx.go:95-97` 与之一致）。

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
| 区域 | GET `/areas?mapId=`、PATCH `/areas/{id}` | 区域列表/容量与边界（`mapId` 必填） | ARE-001/002 |
| | POST `/areas/{id}/state` | 封锁/清场/恢复；body 必填 `mapId`（二次确认 + 审计） | ARE-004 |
| | GET `/areas/{id}/vehicles?mapId=` | 区内车辆与清场进度 | ARE-004 |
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
| 告警 | GET `/alarms`、GET `/alarms/{id}` | 告警列表 / 详情（含规则、事件日志、通知记录） | NET-003/004/005 |
| | POST `/alarms/{id}/ack` / `/close` / `/suppress` | 确认/关闭/屏蔽（留痕） | UI-007、NET-005 |
| | POST `/alarms/{id}/notify` | 通知重发（指定或全部渠道） | NET-004 |
| | GET `/alarms/export` | 导出筛选结果（CSV、脱敏、上限 5 万行） | UI-007 判据 3 |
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
| vehicleId / clientId | String | `vehicleId` 支持**车辆 UUID 或现场编码**（先 UUID 精确匹配，未命中再按编码精确匹配，裁定 C-07）；`clientId` 为外部系统标识 |
| keyword | String | `Id`/外部任务 ID/载具号 |
| from / to | DateTime | 创建时间范围（**必填**，默认近 7 天，防止全表扫描） |
| cursor / limit | String / Int | keyset 分页，`limit` 默认 50、最大 200 |
| sort | String | 默认 `createdAt desc` |

响应（`data` 为数组 + 顶层 `page`，裁定 C-01）：

```json
{
  "code": "OK",
  "message": "",
  "traceId": "01HG7...",
  "data": [{
    "id": "018f...", "extTaskId": "WMS-T-20261217-0001", "clientId": "WMS-SH-01",
    "status": "load", "priority": "normal", "vehicleId": "018f-7c1e-vehicle", "vehicleCode": "AGV-007",
    "mapId": "m1", "sceneId": "s1", "currentStation": "WH2F-001-01", "currentLayer": 2,
    "waitReason": null, "failReason": null, "createdAt": "2026-12-17T10:24:08.345+08:00",
    "dispatchedAt": "2026-12-17T10:24:09.010+08:00", "finishedAt": null, "version": 6
  }],
  "page": { "total": 1280, "totalExact": false, "nextCursor": "eyJ0IjoxNz...", "hasMore": true }
}
```

| 字段 | 说明 |
| --- | --- |
| `vehicleId` | 车辆内部 UUID；未分派时为 `null` |
| `vehicleCode` | 现场编码（如 `AGV-007`），列表与详情都返回；筛选参数 `vehicleId` 二选一均可（C-07） |
| `waitReason` | 仅 `status=wait` 时有值（排队原因） |
| `failReason` | 仅 `status=failed` 时有值；其他状态为 `null`（C-01 补齐） |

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

响应（裁定 C-04：保留原计数字段，新增 `affected` 明细）：

```json
{
  "versionNo": 7,
  "publishedAt": "2026-12-17T11:20:03.120+08:00",
  "validation": { "blocking": 0, "warnings": 2 },
  "affectedVehicles": 12,
  "affectedTasks": 3,
  "affected": {
    "vehicles": [
      { "vehicleId": "018f-...", "code": "AGV-007", "reason": "当前站点所在边被删除" }
    ],
    "tasks": [
      { "taskId": "018f-...", "extTaskId": "WMS-T-0001", "action": "fail", "reason": "目标站点不存在" }
    ]
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `affectedVehicles` / `affectedTasks` | 数量，兼容旧前端；与 `affected.vehicles/tasks` 的 `length` 一致 |
| `affected.vehicles[].reason` | 受影响原因（站点/边被删、车型限行变化等） |
| `affected.tasks[].action` | `replan`（可重规划）/ `fail`（引用被删站点） |

副作用：生成不可变快照 → 通知调度核心热切换 → ≤3s 内受影响车辆待命/重规划（MAP-009 判据 1）→ 写审计。

失败：
- 存在**阻断**问题：HTTP 409 + `RCS-3003`，`detail.blocking[]` 为校验清单（结构见 4.2.10）。
- **仅警告**且 `force=false`：HTTP 409 + `RCS-3005`，`detail.warnings[]`；前端应提示"存在 N 条警告，确认后以 `force=true` 重新提交"。
- `force=true` 时忽略警告继续发布，但警告仍写入 `map_version.validation` 与审计。

#### 4.2.4 区域封锁 `POST /api/v1/areas/{id}/state`

> 裁定 C-06：`area_id` 仅在 `map_id` 内唯一（data-model `map_area` 主键为 `(map_id, area_id)`），因此 body **必填 `mapId`**；`GET /areas`、`GET /areas/{id}/vehicles` 同样要求 `mapId` 查询参数。

请求：

```json
{ "mapId": "m1", "state": "locking", "reason": "消防演练", "confirm": true }
```

| 字段 | 必填 | 取值/校验 |
| --- | --- | --- |
| mapId | 是 | 必须是 `areaId` 所属地图，不匹配返回 `RCS-3001` |
| state | 是 | `normal`/`locking`/`locked`/`clearing`/`disabled` |
| reason | 是 | 1..200 字，写审计 |
| confirm | 是 | 必须为 `true`；缺失或 false → `RCS-1001`（危险操作服务端二次确认，I-06 修复依据） |

响应：`{ "state": "locking", "vehiclesInArea": 5, "clearingProgress": 0 }`；≤3s 生效（ARE-004 判据 1），清场完成后自动转 `locked`。

#### 4.2.5 车辆控制 `POST /api/v1/vehicles/{id}/control`

请求：`{ "command": "pause", "params": {}, "confirm": true }`；`command` ∈ `pause`/`resume`/`cancel_task`/`to_standby`/`to_charge`/`manual`/`auto`。
响应：`{ "commandId": "...", "state": "issued", "timeoutMs": 5000 }`；后续经 WS `vehicle.command` 推送 `issued`/`acked`/`failed` 三态（VEH-007 判据 1）。
冲突：暂停后调度核心不得再派单；若已有在途任务则挂起并标记原因（G-04）。

#### 4.2.6 配置更新 `PUT /api/v1/config`

请求：`{ "scope": "scene:s1", "items": [{ "key": "charge.forceThreshold", "value": 20 }] }`
响应：`{ "applied": 1, "effectiveAt": "2026-12-17T11:00:12+08:00" }`（≤30s 生效，SYS-006）。
非法：HTTP 422 + `RCS-7001` + `field` 定位；写 `config_change_log`（人/前后值/生效时间）。

#### 4.2.7 告警详情 `GET /api/v1/alarms/{id}`

裁定 C-03。响应 `data` 由四段组成：`summary`（同列表项字段）、`rule`、`logs[]`（来自 `alarm_event`）、`notify[]`（来自 `notify_record` + `notify_channel`）。

```json
{
  "id": "018f-alarm-1",
  "level": "error",
  "status": "active",
  "objectType": "vehicle",
  "objectId": "AGV-007",
  "taskId": null,
  "title": "车辆离线",
  "detail": { "lastHeartbeatAt": "2026-12-17T10:20:01+08:00" },
  "firstAt": "2026-12-17T10:20:06+08:00",
  "lastAt": "2026-12-17T10:24:06+08:00",
  "count": 3,
  "ackedBy": null, "ackedAt": null,
  "closedBy": null, "closedAt": null, "closeReason": null,
  "suppressedUntil": null,
  "rule": {
    "id": "018f-rule-1", "code": "VEH_OFFLINE", "name": "车辆离线",
    "metric": "device_offline", "operator": "eq", "threshold": 1,
    "durationSec": 5, "level": "error", "suppressSec": 300,
    "escalateSec": 600, "channels": ["webhook-ops"], "isEnabled": true
  },
  "logs": [
    { "id": 10231, "action": "raise", "operator": null,
      "at": "2026-12-17T10:20:06+08:00", "detail": { "lastHeartbeatAt": "2026-12-17T10:20:01+08:00" } },
    { "id": 10255, "action": "notify", "operator": "system",
      "at": "2026-12-17T10:20:07+08:00", "detail": { "channelId": "webhook-ops", "state": "sent" } }
  ],
  "notify": [
    { "id": 8801, "channelId": "webhook-ops", "channelName": "运维Webhook",
      "state": "sent", "attempts": 1, "lastError": null,
      "createdAt": "2026-12-17T10:20:06+08:00", "sentAt": "2026-12-17T10:20:07+08:00" }
  ]
}
```

| 段 | 映射 | 排序 |
| --- | --- | --- |
| 顶层 | `alarm` | — |
| `rule` | `alarm_rule`（按 `rule_id`） | — |
| `logs[]` | `alarm_event`（action ∈ raise/suppress/ack/close/escalate/notify） | `at` 倒序，最多 200 条 |
| `notify[]` | `notify_record` join `notify_channel.name` | `createdAt` 倒序，最多 100 条 |

#### 4.2.8 告警操作：确认/关闭/屏蔽/重发/导出

裁定 C-02、C-13。

| 接口 | 请求 body | 允许的前置状态 | 响应 `data` |
| --- | --- | --- | --- |
| POST `/alarms/{id}/ack` | `{ "reason": "已到场处理" }`（可选） | `active` | `{id, status:"acked", ackedBy, ackedAt}` |
| POST `/alarms/{id}/close` | `{ "reason": "已恢复" }`（**必填**） | `active`/`acked`/`suppressed` | `{id, status:"closed", closedBy, closedAt, closeReason}` |
| POST `/alarms/{id}/suppress` | `{ "durationSec": 600, "reason": "计划维护", "confirm": true }` | `active`/`acked` | `{id, status:"suppressed", suppressedUntil}` |
| POST `/alarms/{id}/notify` | `{ "channelIds": ["webhook-ops"], "reason": "人工补发" }`（`channelIds` 省略 = 全部启用渠道） | `active`/`acked`/`suppressed` | `{notifyIds: ["8801"], state:"pending"}` |

| 规则 | 内容 |
| --- | --- |
| 幂等 | 重复 `ack` 同一告警返回首次结果（`RCS-3002` 仅当已 `closed`） |
| 屏蔽时长 | `durationSec` 60–86400，缺省取 `rule.suppressSec`（默认 300）；到期由 `rcs-worker` 恢复 `active`，条件已消失则按规则正常关闭 |
| 通知重发 | 仅对启用渠道；无可用渠道 → `RCS-4001`；重发写 `notify_record` 与 `alarm_event(action=notify)` |
| 留痕 | 四个动作均写 `alarm_event` + `audit_log`；`close` 必须带原因（NET-005） |
| 越权 | 与非授权区域相关的告警 → `RCS-2003` |

**告警导出 `GET /api/v1/alarms/export`**（裁定 C-13）

| 项 | 约定 |
| --- | --- |
| 查询参数 | 与 `GET /alarms` 相同（`level/status/objectType/objectId/keyword`），另加必填 `from`/`to` |
| 时间范围 | 最大 90 天；超出 → HTTP 422 + `RCS-4002` |
| 上限 | 最多 50000 行；超出 → `RCS-4002`（提示缩小范围） |
| 响应 | `Content-Type: text/csv; charset=utf-8`，UTF-8 BOM，`Content-Disposition: attachment; filename="alarms-{from}-{to}.csv"` |
| 列 | `alarmId, level, status, objectType, objectId, title, firstAt, lastAt, count, ackedBy, ackedAt, closedBy, closedAt, closeReason` |
| 脱敏 | 不含 `detail` 原始报文；操作人仅显示用户名（NFR-019） |
| 实现 | 服务端游标扫描 + 流式写出，内存占用与行数无关 |

#### 4.2.9 电梯人工介入 `POST /api/v1/elevators/{id}/manual`

裁定 C-05。

```json
{ "action": "call", "floor": 2, "reason": "现场调试", "confirm": true }
```

| 字段 | 必填 | 取值/校验 |
| --- | --- | --- |
| action | 是 | `call`（呼梯到指定层）/ `confirm_floor`（人工确认当前楼层）/ `release`（放行/释放梯控占用） |
| floor | 条件 | `call`/`confirm_floor` 必填，必须在 `servedFloors` 内；`release` 忽略 |
| reason | 是 | 1..200 字，写审计 |
| confirm | 是 | 必须为 `true`，否则 `RCS-1001` |

响应：

```json
{ "elevatorId": "EL-1", "action": "call", "accepted": true,
  "phase": "call", "state": "running", "timeoutMs": 60000 }
```

| 场景 | 返回 |
| --- | --- |
| 电梯 `offline`/`disabled`/`fault` | `RCS-3002` + 当前状态 |
| 楼层不在 `servedFloors` | `RCS-4001` |
| 梯控无响应/超时 | `RCS-6001`（`action` 已记录，可重试） |
| 成功 | 200 + 上列响应；`phase` 为电梯当前七阶段之一 |

**电梯通信态来源（裁定 C-11）**：`elevator.state`（WS）与电梯列表/详情中的 `commState ∈ online/offline/fault` 统一取自 `resource.comm_state`，关联键为 `(map_id, type='elevator', code=elevator.code)`（1:1）。`elevator` 表不新增 `comm_state` 列，避免双写；BFF 查询时 join `resource`。

#### 4.2.10 地图图数据与校验

裁定 C-12、C-10。

**`GET /api/v1/maps/{id}/graph`** 响应 `data`：

| 数组 | 字段（camelCase） |
| --- | --- |
| `floors[]` | `floorId:int, name, originX, originY, zIndex` |
| `areas[]` | `areaId, floorId, name, parentAreaId?, boundary:[[x,y]], capacity, state, allowedVehicleTypes?` |
| `stations[]` | `stationId, floorId, areaId, type, x, y, yaw?, elevatorId?, attrs:{}` |
| `edges[]` | `edgeId, fromStation, toStation, direction(oneway/bidirectional), lengthM, maxSpeed?, roadClass(main/branch), costWeight, allowedVehicleTypes?, speedByType:{}` |
| `locations[]` | `locationId, stationId, areaId, status(free/occupied/locked), lockReason?` |

另含顶层 `mapId`、`draftVersion:int`、`updatedAt`。`type` 取值见 8.2 站点类型；`state`/`status` 为运行时值，编辑保存不得回写这两个字段。

**`PUT /api/v1/maps/{id}/graph`** 请求（增量 diff + 乐观锁）：

```json
{
  "draftVersion": 12,
  "changes": {
    "floors":    { "upsert": [], "delete": [] },
    "areas":     { "upsert": [], "delete": [] },
    "stations":  { "upsert": [ { "stationId": "S-101", "floorId": 2, "areaId": "A1", "type": "normal", "x": 12.3, "y": 5.6 } ], "delete": ["S-099"] },
    "edges":     { "upsert": [], "delete": [] },
    "locations": { "upsert": [], "delete": [] }
  }
}
```

| 规则 | 内容 |
| --- | --- |
| `upsert` 语义 | 按主键**整体替换**（PUT），未提供的可选字段置空；不做字段级 merge |
| `delete` | 按主键删除；仅影响草稿，已发布快照不变 |
| 缺省段 | 未出现的实体段不做任何变更 |
| 上限 | 单段 ≤5000 个对象，请求 ≤10MB；超限 `RCS-1001` |
| 版本冲突 | `draftVersion` 与库不一致 → HTTP 409 + `RCS-1002`，`detail.currentDraftVersion` 供前端刷新 |
| 响应 | `{ "draftVersion": 13, "applied": { "stations": {"upserted":1,"deleted":1}, "...": {} }, "warnings": [] }` |

**`POST /api/v1/maps/{id}/validate`** 请求 `{ "draftVersion": 13 }`（可选；提供则校验该版本），响应：

```json
{
  "valid": false,
  "draftVersion": 13,
  "blocking": [
    { "code": "MAP-E01", "kind": "blocking", "targetType": "station",
      "targetId": "S-9", "floorId": 2, "message": "孤立站点：无任何边连接" }
  ],
  "warnings": [
    { "code": "MAP-W01", "kind": "warning", "targetType": "station",
      "targetId": "S-101", "floorId": 2, "message": "站点间距 0.4m 小于最小值 0.8m" }
  ],
  "stats": { "floors": 2, "areas": 6, "stations": 420, "edges": 860, "locations": 180, "isolatedStations": 1 }
}
```

校验项结构固定为 `{code, kind, targetType, targetId, floorId, message}`；`kind` 是前端分级展示的**权威字段**，`code` 用于统计与对账，`message` 可直接展示。

| 阻断码 | 判定 | | 警告码 | 判定 |
| --- | --- | --- | --- | --- |
| MAP-E01 | 孤立站点（无边连接） | | MAP-W01 | 站点间距小于最小值 |
| MAP-E02 | 站点不可达（从任一入口不可达） | | MAP-W02 | 分支过长且无错车点 |
| MAP-E03 | 站点坐标重复 | | MAP-W03 | 区域容量小于区内站点数 |
| MAP-E04 | 边重合或重复（同起终点同向） | | MAP-W04 | 边缺少限速（按车型取默认） |
| MAP-E05 | 库位未绑定站点 / 一站点多库位 | | MAP-W05 | 某楼层仅单梯服务（可用性风险） |
| MAP-E06 | 电梯厅位/梯内位未绑定电梯 | | MAP-W06 | 库位编码不符合规范 |
| MAP-E07 | 区域边界自相交或越界 | | MAP-W07 | 主干道断头（无末端连接） |
| MAP-E08 | 单向边导致站点不可达 | | MAP-W08 | 未使用站点（无任务/无路径经过） |

> 编码与需求编号 `REQ-MAP-xxx` 无关，不得混用；新增校验项须登记本表并同步 `contracts/CHANGELOG.md`。

#### 4.2.11 枚举字典 `GET /api/v1/dict/enums`

裁定 C-09。响应 `data` 为**对象**，键为字典名，值为数组；不返回分页：

```json
{
  "data": {
    "taskStatus": [
      { "value": "wait", "label": "等待", "order": 1 },
      { "value": "dispatch", "label": "已分派", "order": 2 }
    ],
    "locationStatus": [
      { "value": "free", "label": "空闲", "order": 1 },
      { "value": "occupied", "label": "占用", "order": 2 }
    ]
  }
}
```

| 规则 | 内容 |
| --- | --- |
| 字典名 | `taskStatus`、`taskType`、`priority`、`agvStatus`、`locationStatus`、`areaState`、`alarmLevel`、`alarmStatus`、`elevatorPhase`、`elevatorCommState`、`roadClass`、`stationType`、`resourceType`、`resourceAction` |
| `value` | 只返回**对外枚举值**（与第 8 章一致）；内部值不得外泄 |
| 库位状态 | 仅 `free`/`occupied`；内部 `locked` **不得**出现在字典中（I-05 修复依据） |
| `label` | 中文展示名，前端不得自行维护第二套映射 |
| `order` | 可选，默认按数组序 |
| 缓存 | 响应带 `ETag`，`Cache-Control: max-age=3600`；枚举变更须同步第 8 章与 `contracts/CHANGELOG.md` |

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

**领域事件 → WS topic 映射（裁定 C-08）**

| 领域事件 `type`（Redis Stream） | WS `topic` | 生产者 | 说明 |
| --- | --- | --- | --- |
| `vehicle.telemetry` | `vehicle.position` | `rcs-vgw` | 位置/电量/状态摘要，2Hz/车，合并 |
| `vehicle.status` | `vehicle.status` | `rcs-vgw` | 7 态变化 |
| `vehicle.fault` | `vehicle.status` + `alarm` | `rcs-vgw`/`alarm` | 故障同时升告警（level=error） |
| `order.ack` | `vehicle.command` | `rcs-vgw` | 指令 `issued/acked/failed` 三态 |
| `task.created` / `task.stage_changed` / `task.terminal` | `task.status` | `rcs-sched` | 任务状态与 `seq/opTime` |
| `resource.state` / `resource.occupied` | `resource.state` | `rcs-sched`/`rcs-vgw` | 资源占用与状态 |
| `elevator.phase` | `elevator.state` | `elev` | 七阶段 + 门/方向/通信态 |
| `map.published` | `map.published` | `rcs-api` | 版本与受影响数量 |
| `area.state` | `area.state` | `rcs-api`/`are` | 五态与区内车辆数 |
| `alarm.raise` / `alarm.ack` / `alarm.close` / `alarm.suppress` | `alarm` | `alarm` | 告警生命周期 |

**映射规则**：WS 报文的 `topic` 是前端分支的**唯一依据**；领域事件 `type` 仅用于服务间，不得出现在 WS 报文顶层（I-02 修复依据）。`elevator.state.commState` 取自 `resource.comm_state`（C-11）。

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
| RCS-3005 | 409 | 地图仅存在警告且未确认（`force=false`） | 提示警告清单，确认后以 `force=true` 重发 |
| RCS-4001 | 422 | 业务规则拒绝（容量满、车型不可通行、无可用通知渠道） | 展示原因 |
| RCS-4002 | 422 | 导出范围或条数超限（>90 天 / >5 万行） | 提示缩小筛选范围 |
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
| 告警状态 | active, acked, closed, suppressed | 4 |
| 区域状态 | normal, locking, locked, clearing, disabled | 5（ARE-004 五种） |
| 电梯通信态 | online, offline, fault（取 `resource.comm_state`，C-11） | 3 |
| 站点类型 | normal, location, charger, standby, handover, elevator_hall, elevator_inside, buffer, safe_park | 9 |
| 道路等级 | main, branch | 2 |

**映射规则**：内部状态可多于对外枚举；多状态并存时 AGV 状态取最严重者（`offline` > `error` > `manual` > `charging` > `work` > `transition` > `idle`）。`GET /dict/enums` 只返回本表"对外"取值，内部值（如库位 `locked`）不得出库（C-09）。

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

## 10. 附录 A 契约侧缺口裁定表（C-01～C-13）

> 裁定对象：RCS-PROTO-ALIGN-001 第 2.2 节。原则：① 与 2.2 既有规范或实现口径一致者直接采纳；② 需要新语义的给出唯一口径并标注影响；③ 不引入与状态机/数据模型冲突的字段。

**结论：13 项全部接受，0 项驳回。** 其中 9 项为"补齐定义"（不改变既有语义），4 项为"新增/收紧"（C-02 新增路由、C-04 新增错误码、C-06 必填 `mapId`、C-13 新增端点）。**对算法侧影响：0 项**（C 系列仅涉及 BFF/数据模型）。

| ID | 缺口 | 裁定 | 契约落点 | 需跟进方 |
| --- | --- | --- | --- | --- |
| C-01 | 分页 `page` 嵌套与 2.2 冲突；列表缺 `failReason` | 接受 2.2 口径：**顶层 `page` + `data` 数组**；补 `failReason` | 2.2、4.2.1 | 前端（读取方式）、后端（已一致） |
| C-02 | 告警屏蔽/通知重发路由缺失 | **新增** `POST /alarms/{id}/suppress`、`POST /alarms/{id}/notify` | 4.1、4.2.8、7.2、data-model `alarm.suppressed_until` | 后端（新端点 + 到期恢复）、前端 |
| C-03 | 告警详情结构未定义 | 补齐四段 schema：顶层 + `rule` + `logs[]` + `notify[]` | 4.2.7 | 后端、前端 |
| C-04 | 发布 warnings 未确认的错误码与 affected 明细 | **新增 `RCS-3005`**（仅警告未确认）；响应增 `affected.vehicles/tasks`，保留计数字段 | 4.2.3、7.2 | 后端、前端 |
| C-05 | 电梯人工介入 body 未定义 | 定义 `{action, floor?, reason, confirm}` 与响应/错误码 | 4.2.9 | 后端（按 action 改造）、前端 |
| C-06 | 区域接口无 `mapId`，`areaId` 非全局唯一 | **收紧**：`POST /areas/{id}/state` body 必填 `mapId`；列表/区内车辆加 `mapId` 查询参数 | 4.1、4.2.4 | 前端（加参数）、后端（补 `confirm` 校验） |
| C-07 | `vehicleId` 语义不明 | 定为"UUID 或现场编码，先 UUID 后编码双匹配"；响应同时给 `vehicleId/vehicleCode` | 4.2.1 | 前端/后端（均已双匹配） |
| C-08 | 领域事件 type 与 WS topic 映射缺失 | 补映射表；WS `topic` 是前端唯一分支依据 | 6.3 | 实时、前端、后端 |
| C-09 | 字典响应结构未定义；内部 `locked` 外泄 | 定义对象型字典 schema；库位仅 `free/occupied` | 4.2.11、8.2 | 后端（移除 locked）、前端 |
| C-10 | 校验 warning 无编码体系 | 定义 `MAP-E01..E08`（阻断）与 `MAP-W01..W08`（警告） | 4.2.10 | 后端、前端 |
| C-11 | 电梯 `commState` 无数据模型列 | 取 `resource.comm_state`（1:1 join），不新增列 | 4.2.9、6.3、data-model 3.5 注 | 后端（join）、前端 |
| C-12 | graph/validate 无字段级 schema | 补齐节点/边/库位/区域字段、`draftVersion` 乐观锁、校验项结构 | 4.2.10 | 后端、前端、第三方 |
| C-13 | 告警导出无端点 | **新增** `GET /alarms/export`（CSV、≤90 天、≤5 万行、脱敏） | 4.1、4.2.8、7.2 | 后端、前端 |

---

## 11. 附录 B 各分支跟进 delta

### B.1 前端（prototype / web）

| # | 变更 | 对应 |
| --- | --- | --- |
| 1 | 列表读取改为 `res.data` 数组 + 顶层 `page`（禁止 `res.data.items`） | C-01 |
| 2 | 任务列表显示 `failReason`（失败态） | C-01 |
| 3 | 区域列表/状态/区内车辆请求统一携带 `mapId` | C-06 |
| 4 | 告警：接 `suppress`/`notify`/`export` 三个接口；详情按 `rule/logs[]/notify[]` 渲染 | C-02、C-03、C-13 |
| 5 | 地图发布：警告未确认时按 `RCS-3005` 提示"确认后重发"，不再复用 `RCS-3003` | C-04 |
| 6 | 地图校验：阻断码改用 `MAP-E01..E08`，警告 `MAP-W01..W08`；分级以 `kind` 为准 | C-10 |
| 7 | 电梯人工介入按 `action`（call/confirm_floor/release）+ `floor` 提交 | C-05 |
| 8 | 字典按对象键读取；`locationStatus` 只允许 `free/occupied` | C-09 |
| 9 | （遗留）WS 订阅/事件封包按第 6 章与 I-01/I-02 修复后再接真实通道 | C-08 |

### B.2 后端（internal/api、realtime、worker）

| # | 变更 | 对应 |
| --- | --- | --- |
| 1 | 新增 `POST /alarms/{id}/suppress`、`POST /alarms/{id}/notify`、`GET /alarms/export`；`rcs-worker` 增加屏蔽到期恢复 | C-02、C-13 |
| 2 | 告警详情输出 `rule/logs/notify` 三段（映射 `alarm_event`、`notify_record`） | C-03 |
| 3 | 地图发布：仅警告且 `force=false` 返回 `RCS-3005`；响应补 `affected` 明细（保留计数字段） | C-04 |
| 4 | 电梯人工介入按 `action` 语义实现（替代字段 patch） | C-05 |
| 5 | 区域状态强制校验 `mapId` 与 `confirm === true` | C-06 |
| 6 | 字典移除 `locationStatus.locked`；错误码停止复用 `RCS-1002` 表示参数错误（I-04） | C-09、I-04 |
| 7 | 地图 graph/validate 按 4.2.10 字段与 `MAP-E/W` 码输出 | C-10、C-12 |
| 8 | 电梯 `commState` 从 `resource.comm_state` join 输出 | C-11 |
| 9 | 数据库迁移：`alarm.suppressed_until` + `idx_alarm_time`（data-model v1.1） | C-02 |
| 10 | （遗留）WS 订阅/信封/续传按 I-01/I-02/I-08 修复 | C-08 |

### B.3 算法（internal/algo）

| # | 结论 |
| --- | --- |
| 1 | **无变更**。C-01～C-13 均不触及算法输入输出、约束、时间预算或参数；`algorithm-contracts.md` v1.1 保持有效 |

### B.4 文档

| # | 变更 |
| --- | --- |
| 1 | 原型 `interaction-spec.md` 同步本文件第 4.2.7～4.2.11、附录 B.1 |
| 2 | `data-model.md` 升 v1.1（`alarm.suppressed_until`、电梯通信态关联说明） |
| 3 | 实现说明 `docs/implementation-notes.md` 登记 I-01～I-09 与本附录 B.2 的合并处理顺序 |

---

## 12. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：契约分层与治理、通用约定、对外 9 接口、BFF 全量接口、模块间 gRPC 与事件、WS 实时通道、错误码表、状态机与枚举、契约测试 |
| v1.1 | 2026-12-17 | 架构师 | 裁定原型对齐报告 C-01～C-13（附录 A）：统一分页信封与列表形态、补 `failReason`、新增告警 suppress/notify/export 与详情 schema、发布 `RCS-3005` 与 `affected` 明细、电梯 manual/`commState`、区域 `mapId` 必填、`vehicleId` 双匹配、事件→topic 映射、字典 schema 与 `locked` 边界、校验码 `MAP-E/W`、graph/validate schema；新增错误码 `RCS-3005`、`RCS-4002`；附录 B 列各分支 delta |
