-- 静态种子：角色 / 权限 / 演示账号 / 默认配置 / 告警规则 / 算法插件
-- 依据 data-model.md 第 9 章「初始化与种子数据」。
-- 演示账号：ops.wang / admin 口令均为 Rcs@12345（Argon2id 在 v1.0 由 PBKDF2-SHA256 演示实现替代，
-- 差异见 docs/implementation-notes.md）。

BEGIN;

INSERT INTO rcs.permission (code, name) VALUES
  ('monitor.view', '查看实时监控'),
  ('task.view', '查看任务'),
  ('task.cancel', '取消任务'),
  ('task.priority', '调整任务优先级'),
  ('task.manual_finish', '人工强制完成任务'),
  ('map.edit', '编辑地图草稿'),
  ('map.publish', '发布/回滚地图'),
  ('alarm.view', '查看告警'),
  ('alarm.ack', '确认告警'),
  ('alarm.close', '关闭告警'),
  ('alarm.rule', '维护告警规则'),
  ('vehicle.control', '车辆控制'),
  ('area.lock', '区域封锁/恢复'),
  ('elevator.manual', '电梯人工介入'),
  ('resource.release', '资源强制释放'),
  ('config.write', '配置修改'),
  ('audit.view', '审计查看'),
  ('ext.manage', '外部系统与报文管理')
ON CONFLICT (code) DO NOTHING;

INSERT INTO rcs.role (code, name) VALUES
  ('admin', '系统管理员'),
  ('ops', '运营调度员'),
  ('field', '现场运维'),
  ('algo', '算法工程师'),
  ('manager', '管理者'),
  ('integrator', '集成商')
ON CONFLICT (code) DO NOTHING;

-- admin：全部权限
INSERT INTO rcs.role_permission (role_id, permission_code)
SELECT r.id, p.code FROM rcs.role r CROSS JOIN rcs.permission p WHERE r.code = 'admin'
ON CONFLICT DO NOTHING;

-- ops：四页面核心操作
INSERT INTO rcs.role_permission (role_id, permission_code)
SELECT r.id, p.code FROM rcs.role r JOIN rcs.permission p ON p.code IN (
  'monitor.view','task.view','task.cancel','task.priority','task.manual_finish',
  'map.edit','map.publish','alarm.view','alarm.ack','alarm.close',
  'vehicle.control','area.lock','elevator.manual','resource.release'
) WHERE r.code = 'ops'
ON CONFLICT DO NOTHING;

-- field：现场处理
INSERT INTO rcs.role_permission (role_id, permission_code)
SELECT r.id, p.code FROM rcs.role r JOIN rcs.permission p ON p.code IN (
  'monitor.view','task.view','alarm.view','alarm.ack','alarm.close',
  'vehicle.control','elevator.manual','resource.release'
) WHERE r.code = 'field'
ON CONFLICT DO NOTHING;

INSERT INTO rcs.app_user (username, display_name, password_hash)
VALUES
  ('admin', '系统管理员', 'sha256$rcs-demo-salt$175b910e7208ed80db1b8d259120cce15d6e9a18d8cd8077541839cc8005fd66'),
  ('ops.wang', '王操作', 'sha256$rcs-demo-salt$175b910e7208ed80db1b8d259120cce15d6e9a18d8cd8077541839cc8005fd66')
ON CONFLICT (username) DO NOTHING;

INSERT INTO rcs.user_role (user_id, role_id)
SELECT u.id, r.id FROM rcs.app_user u JOIN rcs.role r ON r.code IN ('admin','ops') WHERE u.username = 'admin'
ON CONFLICT DO NOTHING;
INSERT INTO rcs.user_role (user_id, role_id)
SELECT u.id, r.id FROM rcs.app_user u JOIN rcs.role r ON r.code = 'ops' WHERE u.username = 'ops.wang'
ON CONFLICT DO NOTHING;

-- 默认配置（SYS-006）
INSERT INTO rcs.config_item (scope, key, value, value_type, min_value, max_value, updated_by) VALUES
  ('global', 'sched.cycleMs', '100'::jsonb, 'int', 50, 200, 'system'),
  ('global', 'vehicle.heartbeatTimeoutSec', '5'::jsonb, 'int', 1, 60, 'system'),
  ('global', 'charge.forceThreshold', '20'::jsonb, 'int', 5, 50, 'system'),
  ('global', 'charge.opportunityThreshold', '60'::jsonb, 'int', 30, 90, 'system'),
  ('global', 'charge.targetSOC', '95'::jsonb, 'int', 50, 100, 'system'),
  ('global', 'callback.maxAttempts', '8'::jsonb, 'int', 1, 20, 'system'),
  ('global', 'ratelimit.extTps', '50'::jsonb, 'int', 1, 500, 'system'),
  ('global', 'retention.taskMonths', '12'::jsonb, 'int', 1, 60, 'system'),
  ('global', 'path.cacheTTLSec', '5'::jsonb, 'int', 1, 60, 'system')
ON CONFLICT (scope, key) DO NOTHING;

-- 告警规则（NET-003 分级）
INSERT INTO rcs.alarm_rule (code, name, metric, operator, threshold, duration_sec, level, suppress_sec, escalate_sec, channels, is_enabled) VALUES
  ('device_offline', '设备离线', 'device_offline', 'eq', 1, 10, 'error', 300, 900, ARRAY['webhook-ops'], true),
  ('heartbeat_latency', '心跳延迟升高', 'heartbeat_latency', 'gt', 800, 30, 'warn', 600, NULL, ARRAY['webhook-ops'], true),
  ('battery_force', '电量低于强制阈值', 'battery', 'lt', 20, 0, 'warn', 1800, NULL, ARRAY['webhook-ops'], true),
  ('resource_occupied_long', '资源超时占用', 'resource_occupied', 'gt', 600, 0, 'warn', 900, NULL, ARRAY['webhook-ops'], true),
  ('task_failed', '任务失败', 'task_failed', 'eq', 1, 0, 'error', 60, 600, ARRAY['webhook-ops','webhook-wms'], true),
  ('area_capacity_full', '区域容量满', 'area_capacity', 'gte', 100, 15, 'warn', 600, NULL, ARRAY['webhook-ops'], true),
  ('elevator_fault', '电梯故障', 'elevator_fault', 'eq', 1, 0, 'critical', 120, 300, ARRAY['webhook-ops'], true),
  ('ext_callback_fail', '回调重试耗尽', 'callback_failed', 'gte', 8, 0, 'error', 300, NULL, ARRAY['webhook-wms'], false)
ON CONFLICT (code) DO NOTHING;

-- 默认算法插件记录（ALG-001）
INSERT INTO rcs.algo_plugin (kind, name, version, params, updated_by) VALUES
  ('dispatch', 'dispatch-nearest', '1.0.0',
   '{"etaWeight":1.0,"queueWeight":0.3,"batteryWeight":0.2,"idleWeight":0.1,"areaBalanceWeight":0.2,"idleCapSec":300,"minBattery":15}'::jsonb, 'system'),
  ('path_planner', 'plan-hierarchical-astar', '1.0.0',
   '{"lengthWeight":1.0,"timeWeight":1.0,"roadClassWeight":0.5,"congestionWeight":0.8,"turnWeight":0.3,"elevatorWaitWeight":1.0,"reverseWeight":5.0,"maxDetourRatio":1.5}'::jsonb, 'system'),
  ('traffic', 'traffic-priority-fifo', '1.0.0',
   '{"priorityAgingSec":60,"maxLeaseMs":5000,"junctionExclusive":true,"oneWayEnforced":true,"maxWaitBeforeRollbackMs":60000,"deadlockCheckCycles":5,"retryBackoffMs":300}'::jsonb, 'system'),
  ('charging', 'charge-threshold', '1.0.0',
   '{"forceThreshold":20,"opportunityThreshold":60,"safeThreshold":15,"targetSOC":95,"reserveBattery":5,"noChargerBehavior":"queue","preferType":"any","allowInterruptOpportunity":true,"maxQueueLen":3}'::jsonb, 'system')
ON CONFLICT (kind, name) DO NOTHING;

-- 外部系统（演示；回调地址指向 rcs-ext 内置 Mock 接收端）
INSERT INTO rcs.ext_client (client_id, name, status, callback_url, ip_whitelist, auth_mode) VALUES
  ('WMS-SH-01', 'WMS 华东一号仓', 'active', 'http://127.0.0.1:8082/mock/external/task-status', ARRAY['127.0.0.1','::1'], 'ip'),
  ('MES-LINE-A', 'MES 线边配送 A 区', 'active', 'http://127.0.0.1:8082/mock/external/task-status', ARRAY['127.0.0.1','::1'], 'ip')
ON CONFLICT (client_id) DO NOTHING;

INSERT INTO rcs.notify_channel (name, type, url) VALUES
  ('webhook-ops', 'webhook', 'http://127.0.0.1:8082/mock/external/notify'),
  ('webhook-wms', 'webhook', 'http://127.0.0.1:8082/mock/external/notify')
ON CONFLICT DO NOTHING;

COMMIT;
