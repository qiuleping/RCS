# 中力 RCS 调度系统 v1.0 数据模型

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-DATA-001 |
| 版本 | v1.1（原型对齐裁定后修订；v1.0 为初版） |
| 日期 | 2026-12-17 |
| 对齐修订 | 依据 RCS-PROTO-ALIGN-001 裁定 C-02/C-11：`alarm` 增 `suppressed_until` 与时间索引；电梯通信态取 `resource.comm_state`（不新增列） |
| 上游依据 | RCS-SRS-001 v1.0（含 3.7 数据分层原则、附录 A/B）、RCS-SCOPE-001 |
| 配套文档 | [系统架构](architecture.md) ｜ [接口契约](api-contract.md) ｜ [算法契约](algorithm-contracts.md) ｜ [需求落位](traceability.md) |
| 效力 | 本文件是 v1.0 表结构与 Redis 键的唯一事实源；迁移脚本以本文件为准，字段变更须同步修订 |

---

## 1. 建模原则

| 编号 | 原则 | 落地方式 | 依据 |
| --- | --- | --- | --- |
| P1 | PostgreSQL 唯一事实源 | 任务状态、资源占用、库位状态、地图版本、审计必须落库成功后才对外可见 | SRS 3.7-1 |
| P2 | Redis 只做加速与协调 | 任何键可删除；删除后从 PG 重建；禁止"仅存 Redis 的业务状态" | SRS 3.7-2、NFR-024 |
| P3 | 旁路缓存 | 先写 PG 提交 → 再失效/更新缓存；禁止先写缓存后异步落库 | SRS 3.7-3 |
| P4 | 冲突以库为准 | 缓存带版本号，版本低于库即视为失效；禁止缓存覆盖库 | SRS 3.7-4 |
| P5 | 单事务强一致边界 | 任务状态流转、资源占用、库位变更在一个事务内完成 | SRS 3.7-5 |
| P6 | 时间统一 | 全部 `timestamptz`，服务端写入 `now()`；不存本地时间字符串 | NFR-021 |
| P7 | 写者唯一 | 每张表只有一个模块有写权限（架构 6.2） | SYS-003 |
| P8 | 大表分区、热表索引 | 事件/轨迹/报文/告警按时间 RANGE 分区；主数据不分区 | NFR-001/013 |
| P9 | 审计只追加 | `audit_log` 只有 INSERT 权限；不含 UPDATE/DELETE | NFR-018 |
| P10 | 软删除仅用于主数据 | `deleted_at` 只出现在 map/vehicle/user 等主数据；业务记录不删除 | NFR-013 |

**命名约定**：schema `rcs`；表名小写蛇形、单数；主键 `id`；时间字段 `*_at`；布尔 `is_*` / `*_able`；枚举用 `text + CHECK`（便于演进与可读，避免 PG enum 改值成本）；JSONB 仅用于"结构不固定或整体读写"的字段（地图快照、原始报文、参数）。

---

## 2. ER 总览

```mermaid
erDiagram
  MAP ||--o{ MAP_VERSION : publishes
  MAP ||--o{ MAP_FLOOR : has
  MAP ||--o{ MAP_AREA : has
  MAP ||--o{ MAP_STATION : has
  MAP ||--o{ MAP_EDGE : has
  MAP ||--o{ MAP_LOCATION : has
  MAP ||--o{ MAP_POINT_MAPPING : maps
  MAP ||--o{ VEHICLE : binds
  VEHICLE_TYPE ||--o{ VEHICLE : types
  SCENE ||--o{ VEHICLE : groups
  TASK ||--o{ TASK_ACTION : contains
  TASK ||--o{ TASK_EVENT : timeline
  TASK ||--o{ DISPATCH_LOG : decisions
  TASK ||--o{ REPLAN_EVENT : replans
  RESOURCE ||--o{ RESOURCE_OCCUPANCY : occupied_by
  TASK ||--o{ RESOURCE_OCCUPANCY : holds
  ELEVATOR ||--o{ ELEVATOR_TRIP : trips
  TASK ||--o{ ELEVATOR_TRIP : uses
  TASK ||--o{ CHARGING_SESSION : charges
  VEHICLE ||--o{ CHARGING_SESSION : charges
  EXT_CLIENT ||--o{ TASK : submits
  TASK ||--o{ EXT_CALLBACK : feedback
  ALARM_RULE ||--o{ ALARM : triggers
  OUTBOX_EVENT }o--|| TASK : emits
```

---

## 3. 表结构

### 3.1 地图与空间（owner：`mapdoc` / `space`）

```sql
CREATE SCHEMA IF NOT EXISTS rcs;

-- 地图主数据
CREATE TABLE rcs.map (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code              text NOT NULL UNIQUE,
  name              text NOT NULL,
  status            text NOT NULL DEFAULT 'draft'
                    CHECK (status IN ('draft','published','archived')),
  current_version_id uuid,                       -- 指向 map_version.id（发布后更新）
  station_count     int  NOT NULL DEFAULT 0,
  edge_count        int  NOT NULL DEFAULT 0,
  area_count        int  NOT NULL DEFAULT 0,
  location_count    int  NOT NULL DEFAULT 0,
  vehicle_count     int  NOT NULL DEFAULT 0,     -- 冗余计数，供 MAP-002 列表
  created_by        text,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz
);

-- 发布快照（不可变；运行时唯一加载源）
CREATE TABLE rcs.map_version (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id         uuid NOT NULL REFERENCES rcs.map(id),
  version_no     int  NOT NULL,
  snapshot       jsonb NOT NULL,                 -- {floors,areas,stations,edges,locations,connectors}
  snapshot_sha256 text NOT NULL,                 -- 供导入导出等价校验（MAP-001 判据 3）
  floor_count    int NOT NULL,
  station_count  int NOT NULL,
  edge_count     int NOT NULL,
  area_count     int NOT NULL,
  location_count int NOT NULL,
  validation     jsonb NOT NULL DEFAULT '{}'::jsonb,  -- {blocking:[],warnings:[]}
  change_summary text,
  published_by   text NOT NULL,
  published_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (map_id, version_no)
);
CREATE INDEX idx_map_version_map ON rcs.map_version (map_id, published_at DESC);

-- 楼层（每层一个标定原点，附录 A.5）
CREATE TABLE rcs.map_floor (
  map_id   uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  floor_id int  NOT NULL,                        -- 1..N，与协议 Layer 一致
  name     text NOT NULL,
  origin_x numeric(10,2) NOT NULL DEFAULT 0,
  origin_y numeric(10,2) NOT NULL DEFAULT 0,
  z_index  int  NOT NULL DEFAULT 1,
  PRIMARY KEY (map_id, floor_id)
);

-- 区域（层级 + 边界 + 容量 + 状态）
CREATE TABLE rcs.map_area (
  map_id           uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  area_id          text NOT NULL,
  floor_id         int  NOT NULL,
  name             text NOT NULL,
  parent_area_id   text,
  boundary         jsonb NOT NULL,               -- Polygon：[[x,y],...] 顺时针、不自相交
  capacity         int  NOT NULL DEFAULT 0,      -- 0 = 不限
  state            text NOT NULL DEFAULT 'normal'
                   CHECK (state IN ('normal','locking','locked','clearing','disabled')),
  state_reason     text,
  state_changed_at timestamptz,
  state_changed_by text,
  allowed_vehicle_types text[],
  PRIMARY KEY (map_id, area_id)
);
CREATE INDEX idx_area_state ON rcs.map_area (map_id, state);

-- 站点（唯一寻址：map_id + floor_id + area_id + station_id）
CREATE TABLE rcs.map_station (
  map_id     uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  station_id text NOT NULL,
  floor_id   int  NOT NULL,
  area_id    text,
  type       text NOT NULL CHECK (type IN
             ('normal','location','charger','standby','handover','elevator_hall',
              'elevator_inside','buffer','safe_park')),
  x          numeric(10,2) NOT NULL,             -- 米，2 位小数
  y          numeric(10,2) NOT NULL,
  yaw        numeric(6,3),                       -- 弧度，3 位小数
  elevator_id text,                              -- elevator_hall / elevator_inside 必填
  attrs      jsonb NOT NULL DEFAULT '{}'::jsonb,
  PRIMARY KEY (map_id, station_id)
);
CREATE INDEX idx_station_floor_area ON rcs.map_station (map_id, floor_id, area_id);
CREATE INDEX idx_station_type ON rcs.map_station (map_id, type);

-- 路径边（方向、长度、限速、等级、通行车型）
CREATE TABLE rcs.map_edge (
  map_id       uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  edge_id      text NOT NULL,
  from_station text NOT NULL,
  to_station   text NOT NULL,
  direction    text NOT NULL CHECK (direction IN ('oneway','bidirectional')),
  length_m     numeric(10,3) NOT NULL CHECK (length_m > 0),
  max_speed    numeric(6,3),
  road_class   text NOT NULL CHECK (road_class IN ('main','branch')),
  cost_weight  numeric(8,3) NOT NULL DEFAULT 1.0,
  allowed_vehicle_types text[],                  -- NULL = 全部车型（MAP-011）
  speed_by_type jsonb NOT NULL DEFAULT '{}'::jsonb,
  attrs        jsonb NOT NULL DEFAULT '{}'::jsonb,
  PRIMARY KEY (map_id, edge_id)
);
CREATE INDEX idx_edge_from ON rcs.map_edge (map_id, from_station);
CREATE INDEX idx_edge_to   ON rcs.map_edge (map_id, to_station);

-- 库位（绑定唯一站点）
CREATE TABLE rcs.map_location (
  map_id       uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  location_id  text NOT NULL,                    -- {区域}-{列:3}-{深度:2}
  station_id   text NOT NULL,
  area_id      text,
  status       text NOT NULL DEFAULT 'free'
               CHECK (status IN ('free','occupied','locked')),
  lock_reason  text,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  version      bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (map_id, location_id),
  UNIQUE (map_id, station_id)                    -- 一站点一库位
);

-- 点位映射（外部编码 → RCS 点位）
CREATE TABLE rcs.map_point_mapping (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id      uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  client_id   text NOT NULL,                     -- 按外部系统隔离；空串表示全局
  ext_code    text NOT NULL,
  target_type text NOT NULL CHECK (target_type IN ('station','location')),
  target_id   text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz,
  UNIQUE (map_id, client_id, ext_code)           -- 一编码一点位（EXT-015 判据 1）
);
CREATE INDEX idx_point_mapping_target ON rcs.map_point_mapping (map_id, target_type, target_id);
```

**设计说明**

1. **草稿规范化 + 发布快照 JSONB**（架构 ADR A-06）：编辑期用 `map_station/edge/area` 支持增量与并发（乐观锁），发布时序列化为 `map_version.snapshot`，运行时**只读快照**——原子指针切换、回滚即切指针（MAP-003、MAP-009）。
2. 快照同时作为导入导出载体；`snapshot_sha256` 用于"导出再导入等价"校验（MAP-001 判据 3、MAP-007 判据 1）。
3. `map_area.state` 支撑 ARE-004 五种状态；区域容量独立于站点数（ARE-002）。
4. `map_edge.allowed_vehicle_types` + `speed_by_type` 支撑 MAP-011 两个判据。
5. 跨层通道 v1.0 只建 `elevator_hall/elevator_inside` 两类站点 + `elevator` 资源；坡道/提升机（FLR-008）在 v1.1 增 `connector`，**不改表结构**（`type` 放宽为 CHECK 列表扩展）。

### 3.2 场景与车型（owner：`scn` / `fleet`）

```sql
CREATE TABLE rcs.scene (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code       text NOT NULL UNIQUE,
  name       text NOT NULL,
  status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  map_ids    uuid[] NOT NULL DEFAULT '{}',
  area_ids   text[] NOT NULL DEFAULT '{}',
  vehicle_type_ids uuid[] NOT NULL DEFAULT '{}',
  dispatch_policy jsonb NOT NULL DEFAULT '{}'::jsonb,
  charge_policy   jsonb NOT NULL DEFAULT '{}'::jsonb,
  ext_client_ids  text[] NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.vehicle_type (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code          text NOT NULL UNIQUE,            -- MachineType
  name          text NOT NULL,
  length_mm     int,
  width_mm      int,
  height_mm     int,
  payload_kg    int,
  max_speed_mps numeric(5,2),
  accel_mps2    numeric(5,2),
  min_turn_radius_mm int,
  lift_capable  boolean NOT NULL DEFAULT false,
  actions       text[] NOT NULL,                 -- 支持的动作集合（9 类子集）
  allowed_map_ids uuid[] NOT NULL DEFAULT '{}',
  state_map     jsonb NOT NULL DEFAULT '{}'::jsonb,   -- 私有状态 → 7 种对外状态
  charge_policy jsonb NOT NULL DEFAULT '{}'::jsonb,   -- {force:20,opportunity:60,target:95}
  is_enabled    boolean NOT NULL DEFAULT true,
  updated_at    timestamptz NOT NULL DEFAULT now()
);
```

**约束说明**：`actions` 不含 `load` 且 `lift_capable=false` 时，包含 `load` 的任务在下发阶段被拒绝（VEH-001 判据 3）；`state_map` 未覆盖的私有状态一律映射 `transition`（VEH-006 判据 1/2）。

### 3.3 车辆（owner：`fleet` / `vgw`）

```sql
CREATE TABLE rcs.vehicle (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code           text NOT NULL UNIQUE,           -- 现场编码 AGV-001
  type_id        uuid NOT NULL REFERENCES rcs.vehicle_type(id),
  map_id         uuid NOT NULL REFERENCES rcs.map(id),
  scene_id       uuid REFERENCES rcs.scene(id),
  home_area_id   text,
  token          text,                           -- 令牌限定（VEH-009）
  status         text NOT NULL DEFAULT 'offline'
                 CHECK (status IN ('manual','idle','work','charging','offline','error','transition')),
  internal_status text,                          -- 车端私有状态，仅排障可见
  battery        smallint CHECK (battery BETWEEN 0 AND 100),
  position       jsonb,                          -- {x,y,yaw,floorId,stationId,areaId,at}
  last_heartbeat_at timestamptz,
  lifecycle      text NOT NULL DEFAULT 'registered'
                 CHECK (lifecycle IN ('registered','active','maintenance','retired')),
  protocol       text NOT NULL DEFAULT 'vda5050',
  protocol_meta  jsonb NOT NULL DEFAULT '{}'::jsonb,   -- 厂商/固件/序列号
  version        bigint NOT NULL DEFAULT 0,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  deleted_at     timestamptz
);
CREATE INDEX idx_vehicle_map_status ON rcs.vehicle (map_id, status);
CREATE INDEX idx_vehicle_scene ON rcs.vehicle (scene_id, status);
CREATE INDEX idx_vehicle_heartbeat ON rcs.vehicle (last_heartbeat_at) WHERE status <> 'offline';

CREATE TABLE rcs.vehicle_command (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vehicle_id  uuid NOT NULL REFERENCES rcs.vehicle(id),
  task_id     uuid,
  command     text NOT NULL,                     -- pause/resume/cancel_task/to_standby/to_charge/manual/auto
  payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
  state       text NOT NULL DEFAULT 'issued'
              CHECK (state IN ('issued','acked','failed','timeout')),
  operator    text NOT NULL,
  reason      text,
  issued_at   timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  error       text
);
CREATE INDEX idx_vehicle_command_vehicle ON rcs.vehicle_command (vehicle_id, issued_at DESC);

CREATE TABLE rcs.vehicle_session (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vehicle_id    uuid NOT NULL,
  connection_id text NOT NULL,
  gateway       text NOT NULL,
  protocol      text NOT NULL,
  connected_at  timestamptz NOT NULL DEFAULT now(),
  disconnected_at timestamptz,
  close_reason  text
);
CREATE INDEX idx_vehicle_session_active ON rcs.vehicle_session (vehicle_id)
  WHERE disconnected_at IS NULL;

-- 车端订单（VDA5050 order）：下发确认、失败处理与重连续传的依据（VEH-002）
CREATE TABLE rcs.vehicle_order (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  order_id      text NOT NULL UNIQUE,             -- 下发给车端的订单号（幂等键）
  vehicle_id    uuid NOT NULL,
  task_id       uuid,
  order_update_id int NOT NULL DEFAULT 0,         -- VDA5050 orderUpdateId
  payload       jsonb NOT NULL,                   -- 节点/边/动作
  state         text NOT NULL DEFAULT 'issued'
                CHECK (state IN ('issued','accepted','rejected','running','finished','failed','superseded')),
  issued_at     timestamptz NOT NULL DEFAULT now(),
  acked_at      timestamptz,
  finished_at   timestamptz,
  error         text
);
CREATE INDEX idx_vehicle_order_vehicle ON rcs.vehicle_order (vehicle_id, issued_at DESC);
CREATE INDEX idx_vehicle_order_task ON rcs.vehicle_order (task_id);
```

**状态历史**（高基数，按日分区）：

```sql
CREATE TABLE rcs.vehicle_state_history (
  id         bigserial,
  vehicle_id uuid NOT NULL,
  status     text NOT NULL,
  battery    smallint,
  position   jsonb,
  changed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, changed_at)
) PARTITION BY RANGE (changed_at);
CREATE INDEX idx_vsh_vehicle ON rcs.vehicle_state_history (vehicle_id, changed_at DESC);
```

### 3.4 任务（owner：`task`）

> `task` 为单表（年 10 万级，加索引即可），**不分区**；高基数的 `task_event`、轨迹、报文、告警事件才分区。跨月唯一性因此可直接用唯一约束保证（SCH-008）。

```sql
CREATE TABLE rcs.task (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  client_id          text NOT NULL,
  ext_task_id        text NOT NULL,              -- 外部 Data.Id，原样保存
  scene_id           uuid,
  map_id             uuid NOT NULL,
  type               text NOT NULL,              -- 主类型 = 首个动作类型
  priority           text NOT NULL CHECK (priority IN ('high','normal','low','none')),
  status             text NOT NULL
                     CHECK (status IN ('wait','dispatch','load','unload',
                                       'finished','finished_manual','failed','cancel')),
  status_seq         int NOT NULL DEFAULT 1,
  vehicle_id         uuid,
  requested_vehicle_code text,                   -- 指定车辆（不可静默改派）
  machine_type       text,
  token              text,
  carrier_nos        text[],                     -- 多载具（C-06）
  origin             text NOT NULL DEFAULT 'external'
                     CHECK (origin IN ('external','web','mock')),
  wait_reason        text,                       -- 排队原因：无车/区域满/电梯不可用/车型无候选
  fail_reason        text,
  current_station    text,
  current_layer      smallint,
  created_at         timestamptz NOT NULL DEFAULT now(),
  dispatched_at      timestamptz,
  started_at         timestamptz,
  finished_at        timestamptz,
  version            bigint NOT NULL DEFAULT 0,  -- 乐观锁
  ext_payload        jsonb NOT NULL DEFAULT '{}'::jsonb,  -- 原始报文/透传参数
  UNIQUE (client_id, ext_task_id)                -- 幂等兜底（G-08/R11）
);
CREATE INDEX idx_task_status_priority ON rcs.task (priority, created_at)
  WHERE status = 'wait';
CREATE INDEX idx_task_vehicle ON rcs.task (vehicle_id, status);
CREATE INDEX idx_task_created ON rcs.task (created_at DESC);
CREATE INDEX idx_task_terminal ON rcs.task (finished_at)
  WHERE status IN ('finished','finished_manual','failed','cancel');
CREATE INDEX idx_task_ext ON rcs.task (ext_task_id);

CREATE TABLE rcs.task_action (
  task_id     uuid NOT NULL REFERENCES rcs.task(id) ON DELETE CASCADE,
  seq         smallint NOT NULL,
  type        text NOT NULL,                     -- 9 类
  station_id  text NOT NULL,
  layer       smallint NOT NULL,
  status      text NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending','running','done','failed','skipped')),
  params      jsonb NOT NULL DEFAULT '{}'::jsonb,   -- IsSave/StationInfos/CarrierInfos/Token
  result      jsonb,
  started_at  timestamptz,
  finished_at timestamptz,
  PRIMARY KEY (task_id, seq)
);

CREATE TABLE rcs.task_event (
  id          bigserial,
  task_id     uuid NOT NULL,
  seq         int  NOT NULL,                     -- 与 task.status_seq 对应
  from_status text,
  to_status   text NOT NULL,
  source      text NOT NULL CHECK (source IN ('external','vehicle','system','manual')),
  operator    text,
  reason      text,
  payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
CREATE INDEX idx_task_event_task ON rcs.task_event (task_id, seq);
CREATE UNIQUE INDEX uq_task_event_seq ON rcs.task_event (task_id, occurred_at, seq);

-- 幂等响应副本（PG 兜底，Redis 只是加速）
CREATE TABLE rcs.idempotency_record (
  client_id     text NOT NULL,
  req_id        text NOT NULL,
  interface     text NOT NULL,
  task_id       uuid,
  response_code smallint NOT NULL,               -- 协议 ErrorCode
  response_body jsonb NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (client_id, req_id)
);
CREATE INDEX idx_idem_created ON rcs.idempotency_record (created_at);
```

**状态机写入协议**（唯一写者 `task` 模块）：

```sql
-- 伪代码，单事务
UPDATE rcs.task
   SET status = $to, status_seq = status_seq + 1, version = version + 1,
       dispatched_at = CASE WHEN $to='dispatch' THEN now() ELSE dispatched_at END,
       finished_at   = CASE WHEN $to IN ('finished','finished_manual','failed','cancel')
                            THEN now() ELSE finished_at END
 WHERE id = $id AND status = $from AND version = $version;
-- 影响行数 = 0 → 冲突：重读并判定非法流转，记 rejected 事件
INSERT INTO rcs.task_event(task_id, seq, from_status, to_status, source, operator, reason, payload)
VALUES (...);
INSERT INTO rcs.ext_callback(...) VALUES (...) ON CONFLICT (task_id, status_seq) DO NOTHING;
INSERT INTO rcs.outbox_event(topic, partition_key, payload) VALUES (...);
```

### 3.5 资源与电梯（owner：`res` / `elev`）

```sql
CREATE TABLE rcs.resource (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id     uuid NOT NULL,
  type       text NOT NULL CHECK (type IN ('robot','door','charger','conveyor','elevator')),
  code       text NOT NULL,
  floor_id   int,
  area_id    text,
  station_id text,
  state      text NOT NULL,                      -- 见附录 B.3 各类状态
  capacity   smallint NOT NULL DEFAULT 1,        -- 电梯轿厢容量/门通过窗口
  comm_state text NOT NULL DEFAULT 'online' CHECK (comm_state IN ('online','offline','fault')),
  attrs      jsonb NOT NULL DEFAULT '{}'::jsonb, -- 载重、尺寸、快慢充、超时阈值
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (map_id, type, code)
);
CREATE INDEX idx_resource_map_type_state ON rcs.resource (map_id, type, state);

-- 占用（同一资源同一时刻仅一条未释放记录：硬约束）
CREATE TABLE rcs.resource_occupancy (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  resource_id      uuid NOT NULL REFERENCES rcs.resource(id),
  task_id          uuid,
  holder_type      text NOT NULL CHECK (holder_type IN ('vehicle','task','manual')),
  holder_id        text NOT NULL,
  state            text NOT NULL CHECK (state IN ('reserved','occupied')),
  lease_expires_at timestamptz,
  started_at       timestamptz NOT NULL DEFAULT now(),
  released_at      timestamptz,
  release_reason   text
);
CREATE UNIQUE INDEX uq_occupancy_active ON rcs.resource_occupancy (resource_id)
  WHERE released_at IS NULL;
CREATE INDEX idx_occupancy_task ON rcs.resource_occupancy (task_id) WHERE released_at IS NULL;
CREATE INDEX idx_occupancy_lease ON rcs.resource_occupancy (lease_expires_at)
  WHERE released_at IS NULL;

CREATE TABLE rcs.resource_state_history (
  id          bigserial,
  resource_id uuid NOT NULL,
  state       text NOT NULL,
  comm_state  text,
  changed_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, changed_at)
) PARTITION BY RANGE (changed_at);
CREATE INDEX idx_rsh_resource ON rcs.resource_state_history (resource_id, changed_at DESC);

CREATE TABLE rcs.elevator (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id          uuid NOT NULL,
  code            text NOT NULL,
  served_floors   int[] NOT NULL,                -- 跳层电梯如 {1,3}（FLR-001 判据 1）
  capacity        smallint NOT NULL DEFAULT 1,
  max_load_kg     int,
  cabin_length_mm int,
  cabin_width_mm  int,
  current_floor   int,
  door_state      text CHECK (door_state IN ('open','closed','moving')),
  direction       text CHECK (direction IN ('up','down','idle')),
  state           text NOT NULL DEFAULT 'idle'
                  CHECK (state IN ('idle','running','door_open','fault','offline','disabled')),
  timeout_config  jsonb NOT NULL DEFAULT '{}'::jsonb, -- 呼梯/进梯/关门/到层超时
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (map_id, code)
);

CREATE TABLE rcs.elevator_trip (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  elevator_id uuid NOT NULL REFERENCES rcs.elevator(id),
  task_id     uuid,
  vehicle_id  uuid NOT NULL,
  from_floor  int NOT NULL,
  to_floor    int NOT NULL,
  phase       text NOT NULL CHECK (phase IN
              ('call','door_open','enter_done','door_close','arrive','door_open_exit','exit_done')),
  status      text NOT NULL DEFAULT 'running'
              CHECK (status IN ('running','suspended','done','failed','cancelled')),
  phase_times jsonb NOT NULL DEFAULT '{}'::jsonb,     -- 七阶段时间戳（FLR-002 判据 2）
  fail_reason text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_trip_active ON rcs.elevator_trip (elevator_id, status)
  WHERE status IN ('running','suspended');
```

**电梯通信态（裁定 C-11）**：`elevator` 表**不建** `comm_state` 列。电梯通信态唯一来源为 `resource.comm_state`（`resource.type='elevator'`），关联键 `(map_id, code)` 对应 `resource` 的 `UNIQUE (map_id, type, code)`；BFF/推送查询按此 join，避免双写不一致。电梯建模时须同步创建对应 `resource` 行（初始化第 7 步）。

**占用语义**：`resource_occupancy` 的部分唯一索引保证"同一资源不同时被两车占用"（CHG-002 判据 1、RES-007），并发抢占时第二个事务直接违反唯一约束失败——**不依赖应用层判断**（NFR-009 判据 2）。

### 3.6 调度运行记录（owner：`dispatch` / `traffic` / `plan` / `algo`）

```sql
CREATE TABLE rcs.dispatch_log (
  id          bigserial PRIMARY KEY,
  cycle_id    text NOT NULL,                     -- 调度周期标识
  task_id     uuid NOT NULL,
  vehicle_id  uuid,
  algo        text NOT NULL,                     -- dispatch-default/v1
  candidate_count int NOT NULL,
  score       jsonb NOT NULL DEFAULT '{}'::jsonb, -- 各候选评分明细（SCH-005 判据 1）
  decision    text NOT NULL,                     -- assigned/queued/rejected
  reason      text,
  cost_ms     int NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_dispatch_task ON rcs.dispatch_log (task_id, created_at DESC);
CREATE INDEX idx_dispatch_cycle ON rcs.dispatch_log (cycle_id);

CREATE TABLE rcs.traffic_lock_event (
  id         bigserial,
  map_id     uuid NOT NULL,
  lock_type  text NOT NULL CHECK (lock_type IN ('station','edge','area','junction','elevator')),
  lock_key   text NOT NULL,
  vehicle_id uuid,
  task_id    uuid,
  action     text NOT NULL CHECK (action IN ('acquire','release','yield','rollback','timeout')),
  cycle_id   text,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
CREATE INDEX idx_lock_event_key ON rcs.traffic_lock_event (map_id, lock_key, occurred_at DESC);

CREATE TABLE rcs.deadlock_event (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id       uuid NOT NULL,
  participants jsonb NOT NULL,                   -- [{vehicleId,taskId,waitingFor,priority,waitedMs}]
  strategy     text NOT NULL,                    -- yield/reorder/rollback
  detected_at  timestamptz NOT NULL DEFAULT now(),
  resolved_at  timestamptz,
  cost_ms      int
);

CREATE TABLE rcs.replan_event (
  id          bigserial PRIMARY KEY,
  task_id     uuid NOT NULL,
  vehicle_id  uuid,
  trigger     text NOT NULL,                     -- lock/vehicle_fault/priority/map_publish/manual
  map_version int,
  cost_ms     int NOT NULL,
  result      text NOT NULL CHECK (result IN ('success','no_path','timeout','invalid')),
  detail      jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.charging_session (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vehicle_id  uuid NOT NULL,
  charger_id  uuid NOT NULL REFERENCES rcs.resource(id),
  task_id     uuid,
  trigger     text NOT NULL CHECK (trigger IN ('force','opportunity','manual')),
  start_soc   smallint,
  end_soc     smallint,
  energy_kwh  numeric(8,3),
  status      text NOT NULL DEFAULT 'charging'
              CHECK (status IN ('queued','charging','done','interrupted','failed')),
  started_at  timestamptz NOT NULL DEFAULT now(),
  ended_at    timestamptz,
  end_reason  text
);
CREATE INDEX idx_charging_active ON rcs.charging_session (vehicle_id)
  WHERE status IN ('queued','charging');
CREATE INDEX idx_charging_charger ON rcs.charging_session (charger_id, started_at DESC);
```

### 3.7 对外对接（owner：`extgw`）

```sql
CREATE TABLE rcs.ext_client (
  client_id       text PRIMARY KEY,
  name            text NOT NULL,
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  callback_url    text,
  resource_ctrl_url text,
  ip_whitelist    text[] NOT NULL DEFAULT '{}',
  auth_mode       text NOT NULL DEFAULT 'ip' CHECK (auth_mode IN ('ip','hmac','both')),
  secret_version  int NOT NULL DEFAULT 1,
  secret_hash     text,                          -- 仅存哈希，明文在密钥管理系统
  timeout_ms      int NOT NULL DEFAULT 5000,
  retry_policy    jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

-- 状态反馈任务（终态必达的唯一凭据）
CREATE TABLE rcs.ext_callback (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  client_id     text NOT NULL,
  task_id       uuid NOT NULL,
  status_seq    int  NOT NULL,                   -- 对应 task.status_seq
  status        text NOT NULL,
  payload       jsonb NOT NULL,
  state         text NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending','sending','succeeded','failed','compensating','dead')),
  attempts      int NOT NULL DEFAULT 0,
  next_retry_at timestamptz,
  last_error    text,
  req_id        text NOT NULL,                   -- 反馈报文 ReqId（全局唯一）
  created_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz,
  UNIQUE (task_id, status_seq)                   -- 终态仅一次成功（EXT-007 判据 1）
);
CREATE INDEX idx_callback_due ON rcs.ext_callback (next_retry_at)
  WHERE state IN ('pending','failed');
CREATE INDEX idx_callback_state ON rcs.ext_callback (state, created_at);

-- 报文日志（脱敏后原文）
CREATE TABLE rcs.ext_message_log (
  id          bigserial,
  direction   text NOT NULL CHECK (direction IN ('in','out')),
  interface   text NOT NULL,                     -- task/cancel/priority/status/callback/resource_ctrl
  client_id   text,
  req_id      text,
  task_id     uuid,
  http_status int,
  cost_ms     int,
  result      text NOT NULL CHECK (result IN ('success','business_fail','timeout','network','rejected')),
  req_body    jsonb,
  resp_body   jsonb,
  error_code  int,
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);
CREATE INDEX idx_msg_client ON rcs.ext_message_log (client_id, created_at DESC);
CREATE INDEX idx_msg_task ON rcs.ext_message_log (task_id, created_at DESC);

CREATE TABLE rcs.ext_reconcile (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  client_id    text NOT NULL,
  window_from  timestamptz NOT NULL,
  window_to    timestamptz NOT NULL,
  scanned      int NOT NULL,
  missing      int NOT NULL,
  resent       int NOT NULL,
  diff         jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_at   timestamptz NOT NULL DEFAULT now()
);
```

**关键约束解释**

| 约束 | 作用 |
| --- | --- |
| `UNIQUE (task_id, status_seq)` | 同一状态只允许一条回调记录 → 终态不会重复成功（EXT-007/018） |
| `req_id` 全局唯一（应用生成 ULID） | 外部按 ReqId 去重 |
| `state='dead'` | 重试耗尽后进入补偿队列并告警（EXT-011 判据 2） |
| 分区表 | 报文日志 90 天保留，按日/周分区便于 DROP |

### 3.8 配置、告警、权限与审计（owner：`cfg` / `alarm` / `iam`）

```sql
CREATE TABLE rcs.config_item (
  scope      text NOT NULL,                      -- global / map:{id} / scene:{id} / type:{code}
  key        text NOT NULL,
  value      jsonb NOT NULL,
  value_type text NOT NULL CHECK (value_type IN ('int','float','bool','string','json','enum')),
  min_value  numeric, max_value numeric,
  enum_values text[],
  version    bigint NOT NULL DEFAULT 0,
  updated_by text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (scope, key)
);

CREATE TABLE rcs.config_change_log (
  id         bigserial PRIMARY KEY,
  scope      text NOT NULL,
  key        text NOT NULL,
  old_value  jsonb,
  new_value  jsonb,
  changed_by text NOT NULL,
  changed_at timestamptz NOT NULL DEFAULT now(),
  effective_at timestamptz NOT NULL
);

CREATE TABLE rcs.alarm_rule (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code           text NOT NULL UNIQUE,
  name           text NOT NULL,
  metric         text NOT NULL,                  -- device_offline/heartbeat_latency/resource_occupied...
  operator       text NOT NULL,                  -- gt/lt/eq/absent
  threshold      numeric,
  duration_sec   int NOT NULL DEFAULT 0,         -- 持续时长
  level          text NOT NULL CHECK (level IN ('info','warn','error','critical')),
  suppress_sec   int NOT NULL DEFAULT 300,       -- 抑制窗口
  escalate_sec   int,
  channels       text[] NOT NULL DEFAULT '{}',
  is_enabled     boolean NOT NULL DEFAULT true,
  updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.alarm (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  rule_id      uuid REFERENCES rcs.alarm_rule(id),
  level        text NOT NULL CHECK (level IN ('info','warn','error','critical')),
  object_type  text NOT NULL,                    -- vehicle/elevator/door/charger/conveyor/task/ext_client
  object_id    text NOT NULL,
  task_id      uuid,
  title        text NOT NULL,
  detail       jsonb NOT NULL DEFAULT '{}'::jsonb,
  status       text NOT NULL DEFAULT 'active'
               CHECK (status IN ('active','acked','closed','suppressed')),
  first_at     timestamptz NOT NULL DEFAULT now(),
  last_at      timestamptz NOT NULL DEFAULT now(),
  count        int NOT NULL DEFAULT 1,
  acked_by     text, acked_at timestamptz,
  closed_by    text, closed_at timestamptz,
  close_reason text,
  suppressed_until timestamptz                  -- 屏蔽到期时间（C-02）；到期由 worker 恢复 active
);
CREATE INDEX idx_alarm_active ON rcs.alarm (level, last_at DESC) WHERE status='active';
CREATE INDEX idx_alarm_object ON rcs.alarm (object_type, object_id, last_at DESC);
CREATE INDEX idx_alarm_time ON rcs.alarm (last_at DESC);   -- 告警导出/时间范围检索（C-13）

CREATE TABLE rcs.alarm_event (
  id         bigserial,
  alarm_id   uuid NOT NULL,
  action     text NOT NULL CHECK (action IN ('raise','suppress','ack','close','escalate','notify')),
  operator   text,
  detail     jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);

CREATE TABLE rcs.notify_channel (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name        text NOT NULL,
  type        text NOT NULL CHECK (type IN ('webhook')),
  url         text NOT NULL,
  headers     jsonb NOT NULL DEFAULT '{}'::jsonb, -- 密钥类字段加密存储
  timeout_ms  int NOT NULL DEFAULT 3000,
  max_retry   int NOT NULL DEFAULT 3,
  is_enabled  boolean NOT NULL DEFAULT true
);

CREATE TABLE rcs.notify_record (
  id         bigserial PRIMARY KEY,
  alarm_id   uuid NOT NULL,
  channel_id uuid NOT NULL,
  state      text NOT NULL CHECK (state IN ('pending','sent','failed')),
  attempts   int NOT NULL DEFAULT 0,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  sent_at    timestamptz
);

CREATE TABLE rcs.app_user (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  username      text NOT NULL UNIQUE,
  display_name  text NOT NULL,
  password_hash text NOT NULL,                   -- Argon2id
  status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_login_at timestamptz
);

CREATE TABLE rcs.role (
  id   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code text NOT NULL UNIQUE,                     -- admin/ops/field/algo/manager/integrator
  name text NOT NULL
);
CREATE TABLE rcs.permission (
  code text PRIMARY KEY,                         -- map.publish / area.lock / task.cancel ...
  name text NOT NULL
);
CREATE TABLE rcs.role_permission (
  role_id         uuid NOT NULL REFERENCES rcs.role(id) ON DELETE CASCADE,
  permission_code text NOT NULL REFERENCES rcs.permission(code),
  PRIMARY KEY (role_id, permission_code)
);
CREATE TABLE rcs.user_role (
  user_id uuid NOT NULL REFERENCES rcs.app_user(id) ON DELETE CASCADE,
  role_id uuid NOT NULL REFERENCES rcs.role(id),
  PRIMARY KEY (user_id, role_id)
);
CREATE TABLE rcs.area_acl (
  id       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  subject_type text NOT NULL CHECK (subject_type IN ('user','role')),
  subject_id   text NOT NULL,
  map_id       uuid NOT NULL,
  area_ids     text[] NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (subject_type, subject_id, map_id)
);

-- 审计：只追加（业务账号仅 INSERT）
CREATE TABLE rcs.audit_log (
  id          bigserial PRIMARY KEY,
  actor       text NOT NULL,
  action      text NOT NULL,                     -- map.publish/area.lock/task.clear/resource.force_release...
  object_type text NOT NULL,
  object_id   text NOT NULL,
  before      jsonb,
  after       jsonb,
  reason      text,
  source_ip   inet,
  user_agent  text,
  occurred_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_actor ON rcs.audit_log (actor, occurred_at DESC);
CREATE INDEX idx_audit_object ON rcs.audit_log (object_type, object_id);
CREATE INDEX idx_audit_action ON rcs.audit_log (action, occurred_at DESC);
```

### 3.9 可靠事件与运维（owner：`task` / `extgw` / `worker` / `obs`）

```sql
-- 事务性 outbox：业务事务内写入，投递成功才标记
CREATE TABLE rcs.outbox_event (
  id             bigserial PRIMARY KEY,
  event_id       text NOT NULL UNIQUE,           -- ULID
  topic          text NOT NULL,
  partition_key  text NOT NULL,
  payload        jsonb NOT NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  published_at   timestamptz,
  attempts       int NOT NULL DEFAULT 0,
  last_error     text
);
CREATE INDEX idx_outbox_unpublished ON rcs.outbox_event (created_at)
  WHERE published_at IS NULL;

CREATE TABLE rcs.compensation_task (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind        text NOT NULL,                     -- callback/ext_reconcile/resource_release/map_switch
  ref_id      text NOT NULL,
  payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
  state       text NOT NULL DEFAULT 'pending'
              CHECK (state IN ('pending','running','done','failed','dead')),
  attempts    int NOT NULL DEFAULT 0,
  next_run_at timestamptz NOT NULL DEFAULT now(),
  last_error  text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz
);
CREATE INDEX idx_comp_due ON rcs.compensation_task (next_run_at)
  WHERE state IN ('pending','failed');

-- 调度分片主备租约（PG advisory lock 的持久观察面）
CREATE TABLE rcs.sched_shard (
  shard_key   text PRIMARY KEY,                  -- map_id
  leader_id   text,
  lease_until timestamptz,
  world_state_at timestamptz,                    -- 最近快照时间
  vehicle_count int NOT NULL DEFAULT 0,
  updated_at  timestamptz NOT NULL DEFAULT now()
);

-- 轨迹（可选表，按日分区，保留 90 天）
CREATE TABLE rcs.vehicle_track (
  id         bigserial,
  vehicle_id uuid NOT NULL,
  map_id     uuid NOT NULL,
  floor_id   int,
  x          numeric(10,2) NOT NULL,
  y          numeric(10,2) NOT NULL,
  yaw        numeric(6,3),
  battery    smallint,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, recorded_at)
) PARTITION BY RANGE (recorded_at);
CREATE INDEX idx_track_vehicle ON rcs.vehicle_track (vehicle_id, recorded_at DESC);

CREATE TABLE rcs.algo_plugin (
  kind       text NOT NULL CHECK (kind IN ('dispatch','path_planner','traffic','charging')),
  name       text NOT NULL,
  version    text NOT NULL,
  params     jsonb NOT NULL DEFAULT '{}'::jsonb,
  is_enabled boolean NOT NULL DEFAULT true,
  updated_by text,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (kind, name)
);

CREATE TABLE rcs.plugin_degrade_event (
  id         bigserial PRIMARY KEY,
  kind       text NOT NULL,
  plugin     text NOT NULL,
  scene_id   uuid,
  reason     text NOT NULL,                      -- panic/timeout/invalid_output
  detail     jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.plugin_decision_log (
  id         bigserial,
  kind       text NOT NULL,
  plugin     text NOT NULL,
  task_id    uuid,
  vehicle_id uuid,
  input_hash text,
  output     jsonb,
  cost_ms    int,
  result     text NOT NULL,                      -- ok/degraded/rejected
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE TABLE rcs.device_heartbeat_stat (
  id          bigserial,
  device_type text NOT NULL,
  device_id   text NOT NULL,
  bucket_at   timestamptz NOT NULL,              -- 5 分钟桶
  latency_ms  numeric(8,2),
  loss_rate   numeric(5,4),
  reconnects  int NOT NULL DEFAULT 0,
  PRIMARY KEY (id, bucket_at)
) PARTITION BY RANGE (bucket_at);
CREATE INDEX idx_hb_device ON rcs.device_heartbeat_stat (device_type, device_id, bucket_at DESC);
```

---

## 4. 索引与分区策略

### 4.1 分区表清单

| 表 | 分区键 | 粒度 | 保留 | 维护 |
| --- | --- | --- | --- | --- |
| `task_event` | `occurred_at` | 月 | 12 个月 | 每月预建下月分区；到期 DROP + 归档 |
| `vehicle_state_history` | `changed_at` | 日 | 30 天 | 每日预建；到期 DROP |
| `resource_state_history` | `changed_at` | 日 | 30 天 | 同上（RES-008 判据 2） |
| `ext_message_log` | `created_at` | 周 | 90 天 | 每周预建 |
| `traffic_lock_event` | `occurred_at` | 日 | 30 天 | 同上 |
| `alarm_event` | `occurred_at` | 月 | 12 个月 | 同上 |
| `plugin_decision_log` | `created_at` | 周 | 30 天 | 同上 |
| `vehicle_track` | `recorded_at` | 日 | 90 天 | 同上 |
| `device_heartbeat_stat` | `bucket_at` | 日 | 30 天 | 同上 |

**预建机制**：`rcs-worker` 每日 02:00 生成未来 7 天（日分区）/ 未来 2 个月（月分区）；缺失分区导致写入失败时降级写默认分区并告警。

### 4.2 关键索引与查询对应

| 查询场景 | 索引 | 目标 |
| --- | --- | --- |
| 待派单队列 | `(priority, created_at) WHERE status='wait'` | 调度周期取候选 ≤5ms |
| 车辆任务 | `(vehicle_id, status)` | 单车队列与串行执行 |
| 任务列表筛选 | `(created_at DESC)` + `(status)` + `(ext_task_id)` | UI-003 ≤2s |
| 终态对账 | `(finished_at) WHERE terminal` | EXT-018 扫描 |
| 活跃占用 | 部分唯一索引 `(resource_id) WHERE released_at IS NULL` | 一资源一占用 |
| 待回调 | `(next_retry_at) WHERE state IN ('pending','failed')` | 补偿及时性 |
| 未发布事件 | `(created_at) WHERE published_at IS NULL` | 重启重放 |
| 活跃告警 | `(level, last_at DESC) WHERE status='active'` | 告警中心 |
| 箱内占用 | `(elevator_id, status)` | 电梯容量与排队 |

### 4.3 并发与锁

| 场景 | 机制 |
| --- | --- |
| 任务状态并发 | `UPDATE ... WHERE status=$from AND version=$v`（乐观锁）+ 单写者 |
| 资源抢占 | 部分唯一索引（数据库级互斥），冲突返回可重试错误 |
| 补偿任务抢占 | `SELECT ... FOR UPDATE SKIP LOCKED LIMIT n` |
| 地图发布 | `map_version (map_id, version_no)` 唯一 + 发布事务内切换 `current_version_id` |
| 配置变更 | `config_item.version` 乐观锁 |

---

## 5. Redis 键设计

### 5.1 命名与总体规则

```
rcs:{env}:{用途}:{域}:{标识}
例：rcs:prod:cache:task:018f...   rcs:prod:lock:leader:m1
```

| 规则 | 内容 |
| --- | --- |
| R1 | 所有键**必须**有 TTL（唯一例外：无）。CI/日检 `SCAN` 校验并输出违规清单（NFR-024 判据 5） |
| R2 | 任何键删除后系统仍可工作，仅性能下降或功能降级（NFR-024 判据 1） |
| R3 | 键不承载唯一事实：任务状态、占用、库位状态、幂等结论最终以 PG 为准 |
| R4 | 键值不存明文口令/密钥（NFR-019） |
| R5 | 大集合用 Stream/ZSet 并设 `MAXLEN`；禁止无界 List/Hash |
| R6 | TTL 加 ±10% 抖动，避免集中过期（NFR-024 判据 4） |
| R7 | 按前缀分 ACL 账号：`cache:*` 只读写缓存、`lock:*` 只读写锁、`rt:*` 只读写推送 |

### 5.2 键清单

| 键模式 | 类型 | TTL | 内容 | 删除影响 | 重建来源 |
| --- | --- | --- | --- | --- | --- |
| `cache:map:{mapId}:v{ver}` | String(JSON) | 1h | 地图快照（只读图） | 下次加载变慢（≤200ms） | `map_version.snapshot` |
| `cache:map:current:{mapId}` | String | 5m | 当前发布版本号 | 回源 PG | `map.current_version_id` |
| `cache:task:{taskId}` | Hash | 3s | 状态/车辆/站点/seq | 查询回源，P99 略升 | `task` |
| `cache:task:terminal:{taskId}` | String | 1h | 终态只读副本 | 回源 PG | `task` + `task_event` |
| `cache:vehicle:{vehicleId}` | Hash | 5s | 状态/电量/位置摘要 | 回源/等下一拍 | `vehicle` |
| `cache:resource:{resourceId}` | Hash | 5s | 状态/占用方 | 回源/等下一拍 | `resource` + `resource_occupancy` |
| `cache:pointmap:{mapId}` | Hash | 10m | 外部编码 → 点位 | 映射查询变慢 | `map_point_mapping` |
| `cache:dict:{name}` | String(JSON) | 1h | 枚举字典 | 回源代码常量 | 代码常量 |
| `cache:config:{scope}` | Hash | 30s | 配置项 | 回源 PG，热生效延后 | `config_item` |
| `lock:leader:{shard}` | String | 10s | 主实例 ID（续约 3s） | 触发重新选主 | PG `sched_shard` |
| `lock:map:{mapId}:station:{sid}` | String | 30s | 占用车辆 ID（观测镜像） | 不影响调度（权威在内存 + PG） | 世界态重建 |
| `lock:map:{mapId}:edge:{eid}` | String | 30s | 占用车辆 ID（镜像） | 同上 | 世界态重建 |
| `lock:map:{mapId}:area:{aid}` | String(counter) | 60s | 区内车辆计数（准入加速） | 回源 PG/内存 | 世界态重建 |
| `lock:map:{mapId}:elevator:{eid}` | Set | 60s | 轿厢内车辆 | 回源 `elevator_trip` | 世界态重建 |
| `lock:sched:rebuild:{shard}` | String | 60s | 重建中标记（防双主） | 可能双主，需人工核查 | — |
| `idem:req:{clientId}:{reqId}` | String(JSON) | 24h | 首次响应副本 | 回源 `idempotency_record` | PG |
| `idem:task:{clientId}:{extTaskId}` | String | 24h | 任务 ID | 回源 `task` 唯一约束 | PG |
| `idem:api:{key}` | String(JSON) | 10m | BFF 写响应副本 | 允许重复提交一次 | PG |
| `dedup:ev:{eventId}` | String | 24h | 消费标记 | 可能重复处理（业务幂等兜底） | — |
| `dedup:alert:{ruleId}:{objectId}` | String | 抑制窗口 | 抑制标记 | 可能重复告警 | — |
| `rl:{scope}:{key}` | String(counter) | 1s～1min | 令牌桶/计数 | 限流短暂失效 | —（本地降级） |
| `q:task:ready:{mapId}` | ZSet | 1h | 待派单任务（score=优先级+时间） | 重建稍慢（回源 wait 队列） | PG `task` |
| `q:charge:{mapId}` | ZSet | 1h | 充电排队 | 重建稍慢 | PG `charging_session` + 车辆 |
| `q:elevator:{elevatorId}` | ZSet | 1h | 电梯等待队列 | 重建稍慢 | 世界态 |
| `rt:stream:{mapId}` | Stream (`MAXLEN ~200000`) | 24h | 前端推送事件 | 前端转快照 | `ev:*` Stream / PG |
| `rt:presence:{connId}` | Hash | 90s | 连接与订阅 | 连接视为断开 | — |
| `session:deny:{jti}` | String | 令牌剩余期 | 吊销名单 | 已注销令牌短暂可用 | — |
| `metric:alarm:count:{level}` | String | 1m | 告警计数（看板） | 计数重建 | PG `alarm` |
| `stream:ev:vehicle:{shard}` | Stream (`MAXLEN ~200000`) | 24h | 遥测事件 | 车辆重连补报 | 车端/`vehicle` |
| `stream:ev:task:{shard}` | Stream (`MAXLEN ~200000`) | 24h | 任务事件 | 消费方回源 PG | `task_event` |
| `stream:cmd:vehicle:{shard}` | Stream (`MAXLEN ~50000`) | 6h | 车辆指令 | 指令重发（幂等） | `outbox_event` |
| `stream:ev:resource:{mapId}` | Stream (`MAXLEN ~50000`) | 6h | 资源事件 | 回源 PG | `resource_state_history` |
| `stream:ev:map:{mapId}` | Stream (`MAXLEN ~10000`) | 24h | 地图/区域事件 | 回源 PG | `map_version`/`map_area` |

### 5.3 内存估算（基线 500 车/5 图）

| 项 | 估算 |
| --- | --- |
| 地图快照缓存 | 5 图 × 约 10–60MB（压缩 JSON）≈ 100–300MB（仅活跃图常驻，其余按需） |
| 推送 Stream | 每图 20 万条 × ~300B ≈ 60MB，5 图 ≈ 300MB（受 MAXLEN 限制） |
| 状态/队列/锁 | <100MB |
| 预留（复制/碎片） | 100MB |
| **建议规格** | **4C/8G，`maxmemory 6gb` + `allkeys-lru`（缓存类）/ 锁与 Stream 不参与 LRU 淘汰（按前缀分实例或 `volatile-*` 策略）** |

> 若单实例混用淘汰策略有风险，v1.0 采用"单实例 + 业务键全部带 TTL + 内存水位告警"，并在压测中验证；如超限再拆 `cache`/`stream` 两个实例（不改键设计）。

### 5.4 Redis 不可用时的降级矩阵

| 能力 | 正常 | Redis 不可用 |
| --- | --- | --- |
| 任务下发 | 幂等缓存 + PG | 直接走 PG 唯一约束，P99 上升但可用（NFR-024 判据 3） |
| 任务查询 | 3s 缓存 | 直读 PG |
| 调度周期 | 内存世界态 + Stream 事件 | 事件改走进程内队列（vgw 与 sched 直连 gRPC 兜底）；周期继续 |
| 前端推送 | WS + Stream | 降级轮询（≥3s）+ 界面提示 |
| 限流 | 分布式计数 | 实例内令牌桶 |
| 告警抑制 | Redis 标记 | 进程内抑制（多实例可能重复，可接受） |
| 主备租约 | Redis 辅助 | **以 PG advisory lock 为准**（Redis 不作为选主唯一依据） |

---

## 6. 缓存一致性协议

### 6.1 写路径（以任务状态为例）

```
BEGIN
  UPDATE task ... WHERE status=$from AND version=$v;      -- 强一致边界
  INSERT task_event ...;
  INSERT ext_callback ... ON CONFLICT DO NOTHING;
  INSERT outbox_event ...;
COMMIT
  → DEL cache:task:{id}；DEL cache:task:terminal:{id}（若终态）
  → 投递 outbox（异步）
```

**失败处理**：提交成功后删除失败 → 记录待删队列（PG `compensation_task`）→ 重试删除；期间读到的旧缓存最多存活 3s（TTL），且带 `version`，读取时若 `cached.version < task.version` 视为未命中（P4）。

### 6.2 读路径

```
GET cache:task:{id}
  命中且 version 与请求期望一致 → 返回
  未命中 → SELECT ... FROM task WHERE id=$1
         → SET cache:task:{id} EX 3（带 version、status_seq）
```

### 6.3 一致性巡检（每 5 分钟，`rcs-worker`）

| 巡检项 | 判定 | 处理 |
| --- | --- | --- |
| 活跃占用 vs 任务状态 | 未释放占用但任务已终态/取消/车辆离线 | 自动释放 + 告警（RES-007 判据 4） |
| 库位状态 vs 任务动作 | 取货完成仍 `occupied` 等 | 修正 + 记录（RES-009） |
| 电梯行程 vs 轿厢占用 | 无进行中行程但轿厢被占 | 释放 + 告警（RES-005 判据 2） |
| 缓存版本 vs 库版本 | 缓存 `version` 落后 | 删除缓存（NFR-009 判据 4） |
| 无 TTL 键 | 任意键 `TTL = -1` | 输出清单 + 告警（NFR-024 判据 5） |
| 终态未反馈 | 终态任务无 `succeeded` 回调 | 入补偿队列（EXT-018） |

---

## 7. 数据生命周期（NFR-013）

| 数据 | 默认保留 | 清理方式 | 归档 |
| --- | --- | --- | --- |
| 任务 / 任务动作 | 12 个月 | 分区/批量删除（`finished_at < now()-12mon`） | 导出 Parquet/CSV 后删除 |
| 任务事件 | 12 个月 | DROP 月分区 | 同任务归档 |
| 轨迹 | 90 天 | DROP 日分区 | 可按需导出 |
| 告警与告警事件 | 12 个月 | DROP 月分区 | 导出 |
| 报文日志 | 90 天 | DROP 周分区 | 导出（脱敏） |
| 应用日志 | 30 天（Loki） | 保留策略 | — |
| 审计日志 | ≥36 个月（合同可配） | 不自动删除，仅归档 | 冷存储 |
| 资源/车辆状态历史 | 30 天 | DROP 日分区 | — |
| Redis 键 | 见 5.2 TTL | 自动过期 | — |

清理任务必须写 `compensation_task`（kind=`retention`）记录执行范围与数量（判据：清理有记录可追溯）。

---

## 8. 容量估算与扩容触发

| 对象 | 首年估算 | 扩容触发 |
| --- | --- | --- |
| `task` + `task_action` | 10 万任务 × (1 + 2.5) 行 ≈ 35 万行，<2GB | 年任务 >100 万 |
| `task_event` | 100 万行/年，约 3–5GB（含索引） | 分区数 >24 |
| `ext_message_log` | 每日 5 万 × 2 方向 = 10 万行/日，90 天 ≈ 900 万行，约 8–15GB | 单分区 >2000 万行 |
| `vehicle_state_history` | 500 车 × 状态变化 20 次/日 = 1 万行/日，30 天 = 30 万行 | — |
| `vehicle_track` | 500 × 0.2Hz × 86400 ≈ 860 万/日，90 天 ≈ 7.8 亿行（约 150–250GB，压缩后 ~80GB） | 磁盘 >70% |
| `audit_log` | 日均 <1 万行 | — |
| PG 总容量 | 首年 300–500GB（含轨迹） | 剩余 <20% |

**降本措施**：轨迹按 0.2Hz 采样（可配）；可视化高频数据不落库；`ext_message_log` 只存必要字段与脱敏摘要；旧分区归档到对象存储。

---

## 9. 初始化与种子数据

| 步骤 | 内容 | 依据 |
| --- | --- | --- |
| 1 | 建 schema、扩展（`pgcrypto` 用内置 `gen_random_uuid`）、角色与最小权限 | NFR-019 |
| 2 | 建表 + 索引 + 分区（未来 7 天/2 个月） | — |
| 3 | 种子：6 个角色（admin/ops/field/algo/manager/integrator）+ 权限项 + 默认管理员 | 附录 G |
| 4 | 种子：枚举字典（8/9/4/7/2 状态与类型）、错误码表 | EXT-010、EXT-017 |
| 5 | 种子：默认配置（调度周期 100ms、心跳超时 5s、充电阈值 20/60/95、回调重试 5 档、限流 50/200 TPS、保留期） | SYS-006 |
| 6 | 种子：默认算法插件记录（dispatch-default/path-default/traffic-default/charge-default） | ALG-001 |
| 7 | 现场开站：地图导入 → 校验 → 发布；区域/电梯/门/桩/线体登记；车型与车辆注册；点位映射导入；外部系统注册 | MAP-003/008、EXT-012 |

---

## 10. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：建模原则、ER、9 组表结构（含 DDL）、索引与分区、Redis 键清单与降级矩阵、一致性协议与巡检、生命周期、容量估算、初始化种子 |
| v1.1 | 2026-12-17 | 架构师 | 原型对齐裁定：`alarm` 增 `suppressed_until`（C-02）与 `idx_alarm_time`（C-13）；明确电梯通信态取 `resource.comm_state`、不新增列（C-11）；初始化步骤补电梯资源行要求 |
