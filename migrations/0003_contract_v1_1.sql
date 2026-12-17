-- api-contract v1.1 裁定 C-02：告警屏蔽到期恢复 + 时间检索索引（data-model v1.1）。

ALTER TABLE rcs.alarm ADD COLUMN IF NOT EXISTS suppressed_until timestamptz;

CREATE INDEX IF NOT EXISTS idx_alarm_time ON rcs.alarm (last_at DESC);
