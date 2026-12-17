-- 中力 RCS 调度系统 v1.0 初始化 schema
-- 依据：docs/data-model.md（RCS-DATA-001）第 3 章；本文件即迁移事实源。
-- 约定：schema=rcs；枚举使用 text + CHECK；时间统一 timestamptz；审计只追加。

BEGIN;

CREATE SCHEMA IF NOT EXISTS rcs;

-- ---------------------------------------------------------------------------
-- 3.1 地图与空间（owner: mapdoc / space）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.map (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code              text NOT NULL UNIQUE,
  name              text NOT NULL,
  status            text NOT NULL DEFAULT 'draft'
                    CHECK (status IN ('draft','published','archived')),
  current_version_id uuid,
  draft_version     bigint NOT NULL DEFAULT 0,   -- 草稿乐观锁版本（BFF PUT /maps/{id}/graph）
  station_count     int  NOT NULL DEFAULT 0,
  edge_count        int  NOT NULL DEFAULT 0,
  area_count        int  NOT NULL DEFAULT 0,
  location_count    int  NOT NULL DEFAULT 0,
  vehicle_count     int  NOT NULL DEFAULT 0,
  created_by        text,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz
);

CREATE TABLE rcs.map_version (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id         uuid NOT NULL REFERENCES rcs.map(id),
  version_no     int  NOT NULL,
  snapshot       jsonb NOT NULL,
  snapshot_sha256 text NOT NULL,
  floor_count    int NOT NULL,
  station_count  int NOT NULL,
  edge_count     int NOT NULL,
  area_count     int NOT NULL,
  location_count int NOT NULL,
  validation     jsonb NOT NULL DEFAULT '{}'::jsonb,
  change_summary text,
  published_by   text NOT NULL,
  published_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (map_id, version_no)
);
CREATE INDEX idx_map_version_map ON rcs.map_version (map_id, published_at DESC);

CREATE TABLE rcs.map_floor (
  map_id   uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  floor_id int  NOT NULL,
  name     text NOT NULL,
  origin_x numeric(10,2) NOT NULL DEFAULT 0,
  origin_y numeric(10,2) NOT NULL DEFAULT 0,
  z_index  int  NOT NULL DEFAULT 1,
  PRIMARY KEY (map_id, floor_id)
);

CREATE TABLE rcs.map_area (
  map_id           uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  area_id          text NOT NULL,
  floor_id         int  NOT NULL,
  name             text NOT NULL,
  parent_area_id   text,
  boundary         jsonb NOT NULL,
  capacity         int  NOT NULL DEFAULT 0,
  state            text NOT NULL DEFAULT 'normal'
                   CHECK (state IN ('normal','locking','locked','clearing','disabled')),
  state_reason     text,
  state_changed_at timestamptz,
  state_changed_by text,
  allowed_vehicle_types text[],
  PRIMARY KEY (map_id, area_id)
);
CREATE INDEX idx_area_state ON rcs.map_area (map_id, state);

CREATE TABLE rcs.map_station (
  map_id     uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  station_id text NOT NULL,
  floor_id   int  NOT NULL,
  area_id    text,
  type       text NOT NULL CHECK (type IN
             ('normal','location','charger','standby','handover','elevator_hall',
              'elevator_inside','buffer','safe_park')),
  x          numeric(10,2) NOT NULL,
  y          numeric(10,2) NOT NULL,
  yaw        numeric(6,3),
  elevator_id text,
  location_id text,
  attrs      jsonb NOT NULL DEFAULT '{}'::jsonb,
  PRIMARY KEY (map_id, station_id)
);
CREATE INDEX idx_station_floor_area ON rcs.map_station (map_id, floor_id, area_id);
CREATE INDEX idx_station_type ON rcs.map_station (map_id, type);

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
  allowed_vehicle_types text[],
  speed_by_type jsonb NOT NULL DEFAULT '{}'::jsonb,
  attrs        jsonb NOT NULL DEFAULT '{}'::jsonb,
  PRIMARY KEY (map_id, edge_id)
);
CREATE INDEX idx_edge_from ON rcs.map_edge (map_id, from_station);
CREATE INDEX idx_edge_to   ON rcs.map_edge (map_id, to_station);

CREATE TABLE rcs.map_location (
  map_id       uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  location_id  text NOT NULL,
  station_id   text NOT NULL,
  area_id      text,
  floor_id     int,
  status       text NOT NULL DEFAULT 'free'
               CHECK (status IN ('free','occupied','locked')),
  lock_reason  text,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  version      bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (map_id, location_id),
  UNIQUE (map_id, station_id)
);

CREATE TABLE rcs.map_point_mapping (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id      uuid NOT NULL REFERENCES rcs.map(id) ON DELETE CASCADE,
  client_id   text NOT NULL DEFAULT '',
  ext_code    text NOT NULL,
  target_type text NOT NULL CHECK (target_type IN ('station','location')),
  target_id   text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz,
  UNIQUE (map_id, client_id, ext_code)
);
CREATE INDEX idx_point_mapping_target ON rcs.map_point_mapping (map_id, target_type, target_id);

-- ---------------------------------------------------------------------------
-- 3.2 场景与车型（owner: scn / fleet）
-- ---------------------------------------------------------------------------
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
  code          text NOT NULL UNIQUE,
  name          text NOT NULL,
  length_mm     int,
  width_mm      int,
  height_mm     int,
  payload_kg    int,
  max_speed_mps numeric(5,2),
  accel_mps2    numeric(5,2),
  min_turn_radius_mm int,
  lift_capable  boolean NOT NULL DEFAULT false,
  actions       text[] NOT NULL,
  allowed_map_ids uuid[] NOT NULL DEFAULT '{}',
  state_map     jsonb NOT NULL DEFAULT '{}'::jsonb,
  charge_policy jsonb NOT NULL DEFAULT '{}'::jsonb,
  is_enabled    boolean NOT NULL DEFAULT true,
  updated_at    timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- 3.3 车辆（owner: fleet / vgw）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.vehicle (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code           text NOT NULL UNIQUE,
  type_id        uuid NOT NULL REFERENCES rcs.vehicle_type(id),
  map_id         uuid NOT NULL REFERENCES rcs.map(id),
  scene_id       uuid REFERENCES rcs.scene(id),
  home_area_id   text,
  token          text,
  status         text NOT NULL DEFAULT 'offline'
                 CHECK (status IN ('manual','idle','work','charging','offline','error','transition')),
  internal_status text,
  battery        smallint CHECK (battery BETWEEN 0 AND 100),
  position       jsonb,
  last_heartbeat_at timestamptz,
  lifecycle      text NOT NULL DEFAULT 'registered'
                 CHECK (lifecycle IN ('registered','active','maintenance','retired')),
  protocol       text NOT NULL DEFAULT 'vda5050',
  protocol_meta  jsonb NOT NULL DEFAULT '{}'::jsonb,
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
  command     text NOT NULL,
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

CREATE TABLE rcs.vehicle_order (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  order_id      text NOT NULL UNIQUE,
  vehicle_id    uuid NOT NULL,
  task_id       uuid,
  order_update_id int NOT NULL DEFAULT 0,
  payload       jsonb NOT NULL,
  state         text NOT NULL DEFAULT 'issued'
                CHECK (state IN ('issued','accepted','rejected','running','finished','failed','superseded')),
  issued_at     timestamptz NOT NULL DEFAULT now(),
  acked_at      timestamptz,
  finished_at   timestamptz,
  error         text
);
CREATE INDEX idx_vehicle_order_vehicle ON rcs.vehicle_order (vehicle_id, issued_at DESC);
CREATE INDEX idx_vehicle_order_task ON rcs.vehicle_order (task_id);

CREATE TABLE rcs.vehicle_state_history (
  id         bigserial,
  vehicle_id uuid NOT NULL,
  status     text NOT NULL,
  battery    smallint,
  position   jsonb,
  changed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, changed_at)
) PARTITION BY RANGE (changed_at);
CREATE TABLE rcs.vehicle_state_history_default PARTITION OF rcs.vehicle_state_history DEFAULT;
CREATE INDEX idx_vsh_vehicle ON rcs.vehicle_state_history (vehicle_id, changed_at DESC);

-- ---------------------------------------------------------------------------
-- 3.4 任务（owner: task）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.task (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  client_id          text NOT NULL,
  ext_task_id        text NOT NULL,
  scene_id           uuid,
  map_id             uuid NOT NULL,
  type               text NOT NULL,
  priority           text NOT NULL CHECK (priority IN ('high','normal','low','none')),
  status             text NOT NULL
                     CHECK (status IN ('wait','dispatch','load','unload',
                                       'finished','finished_manual','failed','cancel')),
  status_seq         int NOT NULL DEFAULT 1,
  vehicle_id         uuid,
  requested_vehicle_code text,
  machine_type       text,
  token              text,
  carrier_nos        text[],
  origin             text NOT NULL DEFAULT 'external'
                     CHECK (origin IN ('external','web','mock')),
  wait_reason        text,
  fail_reason        text,
  current_station    text,
  current_layer      smallint,
  created_at         timestamptz NOT NULL DEFAULT now(),
  dispatched_at      timestamptz,
  started_at         timestamptz,
  finished_at        timestamptz,
  version            bigint NOT NULL DEFAULT 0,
  ext_payload        jsonb NOT NULL DEFAULT '{}'::jsonb,
  UNIQUE (client_id, ext_task_id)
);
CREATE INDEX idx_task_status_priority ON rcs.task (priority, created_at) WHERE status = 'wait';
CREATE INDEX idx_task_vehicle ON rcs.task (vehicle_id, status);
CREATE INDEX idx_task_created ON rcs.task (created_at DESC);
CREATE INDEX idx_task_terminal ON rcs.task (finished_at)
  WHERE status IN ('finished','finished_manual','failed','cancel');
CREATE INDEX idx_task_ext ON rcs.task (ext_task_id);

CREATE TABLE rcs.task_action (
  task_id     uuid NOT NULL REFERENCES rcs.task(id) ON DELETE CASCADE,
  seq         smallint NOT NULL,
  type        text NOT NULL,
  station_id  text NOT NULL,
  layer       smallint NOT NULL,
  status      text NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending','running','done','failed','skipped')),
  params      jsonb NOT NULL DEFAULT '{}'::jsonb,
  result      jsonb,
  started_at  timestamptz,
  finished_at timestamptz,
  PRIMARY KEY (task_id, seq)
);

CREATE TABLE rcs.task_event (
  id          bigserial,
  task_id     uuid NOT NULL,
  seq         int  NOT NULL,
  from_status text,
  to_status   text NOT NULL,
  source      text NOT NULL CHECK (source IN ('external','vehicle','system','manual')),
  operator    text,
  reason      text,
  payload     jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
CREATE TABLE rcs.task_event_default PARTITION OF rcs.task_event DEFAULT;
CREATE INDEX idx_task_event_task ON rcs.task_event (task_id, seq);
CREATE UNIQUE INDEX uq_task_event_seq ON rcs.task_event (task_id, occurred_at, seq);

CREATE TABLE rcs.idempotency_record (
  client_id     text NOT NULL,
  req_id        text NOT NULL,
  interface     text NOT NULL,
  task_id       uuid,
  response_code smallint NOT NULL,
  response_body jsonb NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (client_id, req_id)
);
CREATE INDEX idx_idem_created ON rcs.idempotency_record (created_at);

-- ---------------------------------------------------------------------------
-- 3.5 资源与电梯（owner: res / elev）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.resource (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id     uuid NOT NULL,
  type       text NOT NULL CHECK (type IN ('robot','door','charger','conveyor','elevator')),
  code       text NOT NULL,
  floor_id   int,
  area_id    text,
  station_id text,
  state      text NOT NULL,
  capacity   smallint NOT NULL DEFAULT 1,
  comm_state text NOT NULL DEFAULT 'online' CHECK (comm_state IN ('online','offline','fault')),
  attrs      jsonb NOT NULL DEFAULT '{}'::jsonb,
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (map_id, type, code)
);
CREATE INDEX idx_resource_map_type_state ON rcs.resource (map_id, type, state);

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
CREATE TABLE rcs.resource_state_history_default PARTITION OF rcs.resource_state_history DEFAULT;
CREATE INDEX idx_rsh_resource ON rcs.resource_state_history (resource_id, changed_at DESC);

CREATE TABLE rcs.elevator (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id          uuid NOT NULL,
  code            text NOT NULL,
  served_floors   int[] NOT NULL,
  capacity        smallint NOT NULL DEFAULT 1,
  max_load_kg     int,
  cabin_length_mm int,
  cabin_width_mm  int,
  current_floor   int,
  door_state      text CHECK (door_state IN ('open','closed','moving')),
  direction       text CHECK (direction IN ('up','down','idle')),
  state           text NOT NULL DEFAULT 'idle'
                  CHECK (state IN ('idle','running','door_open','fault','offline','disabled')),
  timeout_config  jsonb NOT NULL DEFAULT '{}'::jsonb,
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
  phase_times jsonb NOT NULL DEFAULT '{}'::jsonb,
  fail_reason text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_trip_active ON rcs.elevator_trip (elevator_id, status)
  WHERE status IN ('running','suspended');

-- ---------------------------------------------------------------------------
-- 3.6 调度运行记录（owner: dispatch / traffic / plan / algo）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.dispatch_log (
  id          bigserial PRIMARY KEY,
  cycle_id    text NOT NULL,
  task_id     uuid NOT NULL,
  vehicle_id  uuid,
  algo        text NOT NULL,
  candidate_count int NOT NULL,
  score       jsonb NOT NULL DEFAULT '{}'::jsonb,
  decision    text NOT NULL,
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
CREATE TABLE rcs.traffic_lock_event_default PARTITION OF rcs.traffic_lock_event DEFAULT;
CREATE INDEX idx_lock_event_key ON rcs.traffic_lock_event (map_id, lock_key, occurred_at DESC);

CREATE TABLE rcs.deadlock_event (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  map_id       uuid NOT NULL,
  participants jsonb NOT NULL,
  strategy     text NOT NULL,
  detected_at  timestamptz NOT NULL DEFAULT now(),
  resolved_at  timestamptz,
  cost_ms      int
);

CREATE TABLE rcs.replan_event (
  id          bigserial PRIMARY KEY,
  task_id     uuid NOT NULL,
  vehicle_id  uuid,
  trigger     text NOT NULL,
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

-- ---------------------------------------------------------------------------
-- 3.7 对外对接（owner: extgw）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.ext_client (
  client_id       text PRIMARY KEY,
  name            text NOT NULL,
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  callback_url    text,
  resource_ctrl_url text,
  ip_whitelist    text[] NOT NULL DEFAULT '{}',
  auth_mode       text NOT NULL DEFAULT 'ip' CHECK (auth_mode IN ('ip','hmac','both')),
  secret_version  int NOT NULL DEFAULT 1,
  secret_hash     text,
  timeout_ms      int NOT NULL DEFAULT 5000,
  retry_policy    jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.ext_callback (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  client_id     text NOT NULL,
  task_id       uuid NOT NULL,
  status_seq    int  NOT NULL,
  status        text NOT NULL,
  payload       jsonb NOT NULL,
  state         text NOT NULL DEFAULT 'pending'
                CHECK (state IN ('pending','sending','succeeded','failed','compensating','dead')),
  attempts      int NOT NULL DEFAULT 0,
  next_retry_at timestamptz,
  last_error    text,
  req_id        text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz,
  UNIQUE (task_id, status_seq)
);
CREATE INDEX idx_callback_due ON rcs.ext_callback (next_retry_at)
  WHERE state IN ('pending','failed');
CREATE INDEX idx_callback_state ON rcs.ext_callback (state, created_at);

CREATE TABLE rcs.ext_message_log (
  id          bigserial,
  direction   text NOT NULL CHECK (direction IN ('in','out')),
  interface   text NOT NULL,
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
CREATE TABLE rcs.ext_message_log_default PARTITION OF rcs.ext_message_log DEFAULT;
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

-- ---------------------------------------------------------------------------
-- 3.8 配置、告警、权限与审计（owner: cfg / alarm / iam）
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.config_item (
  scope      text NOT NULL,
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
  metric         text NOT NULL,
  operator       text NOT NULL,
  threshold      numeric,
  duration_sec   int NOT NULL DEFAULT 0,
  level          text NOT NULL CHECK (level IN ('info','warn','error','critical')),
  suppress_sec   int NOT NULL DEFAULT 300,
  escalate_sec   int,
  channels       text[] NOT NULL DEFAULT '{}',
  is_enabled     boolean NOT NULL DEFAULT true,
  updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rcs.alarm (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  rule_id      uuid REFERENCES rcs.alarm_rule(id),
  map_id       uuid,
  level        text NOT NULL CHECK (level IN ('info','warn','error','critical')),
  object_type  text NOT NULL,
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
  close_reason text
);
CREATE INDEX idx_alarm_active ON rcs.alarm (level, last_at DESC) WHERE status='active';
CREATE INDEX idx_alarm_object ON rcs.alarm (object_type, object_id, last_at DESC);
CREATE INDEX idx_alarm_map ON rcs.alarm (map_id, last_at DESC);

CREATE TABLE rcs.alarm_event (
  id         bigserial,
  alarm_id   uuid NOT NULL,
  action     text NOT NULL CHECK (action IN ('raise','suppress','ack','close','escalate','notify')),
  operator   text,
  detail     jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
CREATE TABLE rcs.alarm_event_default PARTITION OF rcs.alarm_event DEFAULT;

CREATE TABLE rcs.notify_channel (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name        text NOT NULL,
  type        text NOT NULL CHECK (type IN ('webhook')),
  url         text NOT NULL,
  headers     jsonb NOT NULL DEFAULT '{}'::jsonb,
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
  password_hash text NOT NULL,
  status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_login_at timestamptz
);

CREATE TABLE rcs.role (
  id   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code text NOT NULL UNIQUE,
  name text NOT NULL
);
CREATE TABLE rcs.permission (
  code text PRIMARY KEY,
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

CREATE TABLE rcs.audit_log (
  id          bigserial PRIMARY KEY,
  actor       text NOT NULL,
  action      text NOT NULL,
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

-- ---------------------------------------------------------------------------
-- 3.9 可靠事件与运维
-- ---------------------------------------------------------------------------
CREATE TABLE rcs.outbox_event (
  id             bigserial PRIMARY KEY,
  event_id       text NOT NULL UNIQUE,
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
  kind        text NOT NULL,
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

CREATE TABLE rcs.sched_shard (
  shard_key   text PRIMARY KEY,
  leader_id   text,
  lease_until timestamptz,
  world_state_at timestamptz,
  vehicle_count int NOT NULL DEFAULT 0,
  updated_at timestamptz NOT NULL DEFAULT now()
);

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
CREATE TABLE rcs.vehicle_track_default PARTITION OF rcs.vehicle_track DEFAULT;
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
  reason     text NOT NULL,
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
  result     text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);
CREATE TABLE rcs.plugin_decision_log_default PARTITION OF rcs.plugin_decision_log DEFAULT;

CREATE TABLE rcs.device_heartbeat_stat (
  id          bigserial,
  device_type text NOT NULL,
  device_id   text NOT NULL,
  bucket_at   timestamptz NOT NULL,
  latency_ms  numeric(8,2),
  loss_rate   numeric(5,4),
  reconnects  int NOT NULL DEFAULT 0,
  PRIMARY KEY (id, bucket_at)
) PARTITION BY RANGE (bucket_at);
CREATE TABLE rcs.device_heartbeat_stat_default PARTITION OF rcs.device_heartbeat_stat DEFAULT;
CREATE INDEX idx_hb_device ON rcs.device_heartbeat_stat (device_type, device_id, bucket_at DESC);

COMMIT;
