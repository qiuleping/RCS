-- 0003：原型对齐裁定 C-02/C-13（api-contract/data-model v1.1）
ALTER TABLE rcs.alarm ADD COLUMN IF NOT EXISTS suppressed_until timestamptz;
CREATE INDEX IF NOT EXISTS idx_alarm_time ON rcs.alarm (last_at DESC);

COMMENT ON COLUMN rcs.alarm.suppressed_until IS '屏蔽到期时间；到期由 worker 恢复为 active（C-02）';

-- 电梯通信态唯一来源为 resource.comm_state（C-11）：为已存在的电梯补建资源行。
INSERT INTO rcs.resource (map_id, type, code, floor_id, state, capacity, comm_state, attrs)
SELECT e.map_id, 'elevator', e.code, COALESCE(e.current_floor, 1),
       CASE WHEN e.state IN ('fault', 'offline') THEN e.state ELSE 'idle' END,
       1,
       CASE WHEN e.state = 'fault' THEN 'fault' WHEN e.state = 'offline' THEN 'offline' ELSE 'online' END,
       '{}'::jsonb
FROM rcs.elevator e
ON CONFLICT (map_id, type, code) DO NOTHING;
