package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrExportTooLarge 导出条数超过契约上限（api-contract 4.2.8 → RCS-4002）。
var ErrExportTooLarge = fmt.Errorf("%w: 导出条数超过上限", ErrConflict)

type Alarm struct {
	ID              string         `json:"id"`
	RuleID          string         `json:"ruleId"`
	MapID           string         `json:"mapId"`
	Level           string         `json:"level"`
	ObjectType      string         `json:"objectType"`
	ObjectID        string         `json:"objectId"`
	ObjectLabel     string         `json:"objectLabel"`
	TaskID          *string        `json:"taskId"`
	Title           string         `json:"title"`
	Detail          map[string]any `json:"detail"`
	Status          string         `json:"status"`
	FirstAt         time.Time      `json:"firstAt"`
	LastAt          time.Time      `json:"lastAt"`
	Count           int            `json:"count"`
	AckedBy         *string        `json:"ackedBy"`
	AckedAt         *time.Time     `json:"ackedAt"`
	ClosedBy        *string        `json:"closedBy"`
	ClosedAt        *time.Time     `json:"closedAt"`
	CloseReason     *string        `json:"closeReason"`
	SuppressedUntil *time.Time     `json:"suppressedUntil"`
}

type AlarmLog struct {
	ID       int64          `json:"id"`
	Action   string         `json:"action"`
	Operator *string        `json:"operator"`
	At       time.Time      `json:"at"`
	Detail   map[string]any `json:"detail,omitempty"`
}

type AlarmNotify struct {
	ID          int64      `json:"id"`
	ChannelID   string     `json:"channelId"`
	ChannelName string     `json:"channelName"`
	State       string     `json:"state"`
	Attempts    int        `json:"attempts"`
	LastError   *string    `json:"lastError"`
	CreatedAt   time.Time  `json:"createdAt"`
	SentAt      *time.Time `json:"sentAt"`
}

// AlarmDetail 告警详情四段：顶层 summary + rule + logs[] + notify[]（裁定 C-03）。
type AlarmDetail struct {
	Alarm
	Rule   *AlarmRule    `json:"rule"`
	Logs   []AlarmLog    `json:"logs"`
	Notify []AlarmNotify `json:"notify"`
}

type AlarmRule struct {
	ID          string   `json:"id"`
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Metric      string   `json:"metric"`
	Operator    string   `json:"operator"`
	Threshold   float64  `json:"threshold"`
	DurationSec int      `json:"durationSec"`
	Level       string   `json:"level"`
	SuppressSec int      `json:"suppressSec"`
	EscalateSec *int     `json:"escalateSec"`
	Channels    []string `json:"channels"`
	IsEnabled   bool     `json:"isEnabled"`
}

// AlarmFilter 告警列表/导出筛选（api-contract 4.1、4.2.8）。
type AlarmFilter struct {
	MapID      string
	Levels     []string
	Statuses   []string
	ObjectType string
	ObjectID   string
	Keyword    string
	From       time.Time
	To         time.Time
	Limit      int
}

// AlarmExportRow 导出列（api-contract 4.2.8，脱敏：不含 detail）。
type AlarmExportRow struct {
	ID          string
	Level       string
	Status      string
	ObjectType  string
	ObjectID    string
	Title       string
	FirstAt     time.Time
	LastAt      time.Time
	Count       int
	AckedBy     string
	AckedAt     *time.Time
	ClosedBy    string
	ClosedAt    *time.Time
	CloseReason string
}

const alarmSelect = `
	SELECT a.id::text, COALESCE(a.rule_id::text,''), COALESCE(a.map_id::text,''), a.level, a.object_type, a.object_id,
	       a.task_id::text, a.title, a.detail, a.status, a.first_at, a.last_at, a.count,
	       a.acked_by, a.acked_at, a.closed_by, a.closed_at, a.close_reason,
	       a.suppressed_until
	FROM rcs.alarm a`

func scanAlarm(row pgx.Row) (*Alarm, error) {
	var a Alarm
	var raw []byte
	if err := row.Scan(&a.ID, &a.RuleID, &a.MapID, &a.Level, &a.ObjectType, &a.ObjectID, &a.TaskID, &a.Title,
		&raw, &a.Status, &a.FirstAt, &a.LastAt, &a.Count, &a.AckedBy, &a.AckedAt, &a.ClosedBy, &a.ClosedAt,
		&a.CloseReason, &a.SuppressedUntil); err != nil {
		return nil, err
	}
	a.Detail = decodeAlarmDetail(raw)
	a.ObjectLabel = alarmObjectLabel(a.ObjectType, a.ObjectID)
	return &a, nil
}

// decodeAlarmDetail 输出契约要求的对象结构（I-10：字符串 detail 改为对象）。
func decodeAlarmDetail(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return map[string]any{}
	}
	switch d := v.(type) {
	case map[string]any:
		if d == nil {
			return map[string]any{}
		}
		return d
	case string:
		if d == "" {
			return map[string]any{}
		}
		return map[string]any{"message": d}
	default:
		return map[string]any{"message": d}
	}
}

func alarmObjectLabel(objectType, objectID string) string {
	switch objectType {
	case "vehicle":
		return "车辆 " + objectID
	case "task":
		return "任务"
	case "elevator":
		return "电梯 " + objectID
	case "charger":
		return "充电桩 " + objectID
	case "door":
		return "自动门 " + objectID
	case "conveyor":
		return "滚筒线 " + objectID
	case "ext_client":
		return "外部系统 " + objectID
	case "map":
		return "地图 " + objectID
	default:
		return objectType + " " + objectID
	}
}

func (f AlarmFilter) where() (string, []any) {
	var where []string
	var args []any
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", fmt.Sprintf("$%d", len(args)), 1)
		}
		where = append(where, cond)
	}
	if f.MapID != "" {
		add("a.map_id = ?::uuid", f.MapID)
	}
	if len(f.Levels) > 0 {
		add("a.level = ANY(?)", f.Levels)
	}
	if len(f.Statuses) > 0 {
		add("a.status = ANY(?)", f.Statuses)
	}
	if f.ObjectType != "" {
		add("a.object_type = ?", f.ObjectType)
	}
	if f.ObjectID != "" {
		add("a.object_id = ?", f.ObjectID)
	}
	if f.Keyword != "" {
		add("(a.title ILIKE ? OR a.object_id ILIKE ? OR a.close_reason ILIKE ?)", "%"+f.Keyword+"%", "%"+f.Keyword+"%", "%"+f.Keyword+"%")
	}
	if !f.From.IsZero() {
		add("a.last_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("a.last_at <= ?", f.To)
	}
	if len(where) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

func (s *Store) ListAlarms(ctx context.Context, f AlarmFilter) ([]Alarm, error) {
	where, args := f.where()
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	args = append(args, limit)
	sql := alarmSelect + where + fmt.Sprintf(" ORDER BY a.last_at DESC LIMIT $%d", len(args))
	rows, err := s.PG.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alarm
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	if out == nil {
		out = []Alarm{}
	}
	return out, rows.Err()
}

// PrepareAlarmExport 先做条数上限校验，再返回流式回调（HTTP 头可在写出前设置）。
func (s *Store) PrepareAlarmExport(ctx context.Context, f AlarmFilter, maxRows int) (func(func(AlarmExportRow) error) error, error) {
	where, args := f.where()
	var total int
	if err := s.PG.QueryRow(ctx, "SELECT count(*) FROM rcs.alarm a"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	if maxRows > 0 && total > maxRows {
		return nil, ErrExportTooLarge
	}
	sql := `SELECT a.id::text, a.level, a.status, a.object_type, a.object_id, a.title, a.first_at, a.last_at, a.count,
	       COALESCE(a.acked_by,''), a.acked_at, COALESCE(a.closed_by,''), a.closed_at, COALESCE(a.close_reason,'')
		FROM rcs.alarm a` + where + ` ORDER BY a.last_at DESC`
	return func(fn func(AlarmExportRow) error) error {
		rows, err := s.PG.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r AlarmExportRow
			if err := rows.Scan(&r.ID, &r.Level, &r.Status, &r.ObjectType, &r.ObjectID, &r.Title, &r.FirstAt, &r.LastAt,
				&r.Count, &r.AckedBy, &r.AckedAt, &r.ClosedBy, &r.ClosedAt, &r.CloseReason); err != nil {
				return err
			}
			if err := fn(r); err != nil {
				return err
			}
		}
		return rows.Err()
	}, nil
}

// StreamAlarms 游标扫描 + 流式回调，内存占用与导出行数无关（裁定 C-13）。
func (s *Store) StreamAlarms(ctx context.Context, f AlarmFilter, maxRows int, fn func(AlarmExportRow) error) (int, error) {
	where, args := f.where()
	var total int
	if err := s.PG.QueryRow(ctx, "SELECT count(*) FROM rcs.alarm a"+where, args...).Scan(&total); err != nil {
		return 0, err
	}
	if maxRows > 0 && total > maxRows {
		return total, ErrExportTooLarge
	}
	sql := `SELECT a.id::text, a.level, a.status, a.object_type, a.object_id, a.title, a.first_at, a.last_at, a.count,
	       COALESCE(a.acked_by,''), a.acked_at, COALESCE(a.closed_by,''), a.closed_at, COALESCE(a.close_reason,'')
		FROM rcs.alarm a` + where + ` ORDER BY a.last_at DESC`
	rows, err := s.PG.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var r AlarmExportRow
		if err := rows.Scan(&r.ID, &r.Level, &r.Status, &r.ObjectType, &r.ObjectID, &r.Title, &r.FirstAt, &r.LastAt,
			&r.Count, &r.AckedBy, &r.AckedAt, &r.ClosedBy, &r.ClosedAt, &r.CloseReason); err != nil {
			return n, err
		}
		n++
		if err := fn(r); err != nil {
			return n, err
		}
	}
	return n, rows.Err()
}

func (s *Store) GetAlarm(ctx context.Context, id string) (*AlarmDetail, error) {
	a, err := scanAlarm(s.PG.QueryRow(ctx, alarmSelect+` WHERE a.id=$1`, id))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d := &AlarmDetail{Alarm: *a, Logs: []AlarmLog{}, Notify: []AlarmNotify{}}
	if a.RuleID != "" {
		var r AlarmRule
		err := s.PG.QueryRow(ctx, `SELECT id::text, code, name, metric, operator, COALESCE(threshold,0), duration_sec,
			level, suppress_sec, escalate_sec, channels, is_enabled FROM rcs.alarm_rule WHERE id=$1`, a.RuleID).
			Scan(&r.ID, &r.Code, &r.Name, &r.Metric, &r.Operator, &r.Threshold, &r.DurationSec, &r.Level,
				&r.SuppressSec, &r.EscalateSec, &r.Channels, &r.IsEnabled)
		if err == nil {
			d.Rule = &r
		}
	}
	rows, err := s.PG.Query(ctx, `SELECT id, action, operator, occurred_at, detail
		FROM rcs.alarm_event WHERE alarm_id=$1 ORDER BY occurred_at DESC LIMIT 200`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var l AlarmLog
		var detail []byte
		if err := rows.Scan(&l.ID, &l.Action, &l.Operator, &l.At, &detail); err != nil {
			rows.Close()
			return nil, err
		}
		_ = scanJSONB(detail, &l.Detail)
		d.Logs = append(d.Logs, l)
	}
	rows.Close()
	rows, err = s.PG.Query(ctx, `SELECT r.id, r.channel_id::text, c.name, r.state, r.attempts, r.last_error,
		r.created_at, r.sent_at
		FROM rcs.notify_record r JOIN rcs.notify_channel c ON c.id=r.channel_id
		WHERE r.alarm_id=$1 ORDER BY r.created_at DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n AlarmNotify
		if err := rows.Scan(&n.ID, &n.ChannelID, &n.ChannelName, &n.State, &n.Attempts, &n.LastError,
			&n.CreatedAt, &n.SentAt); err != nil {
			rows.Close()
			return nil, err
		}
		d.Notify = append(d.Notify, n)
	}
	rows.Close()
	return d, rows.Err()
}

func (s *Store) AckAlarm(ctx context.Context, id, actor, ip, ua string) (*Alarm, error) {
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='acked', acked_by=$2, acked_at=now()
			WHERE id=$1 AND status='active'`, id, actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var status string
			if err := tx.QueryRow(ctx, `SELECT status FROM rcs.alarm WHERE id=$1`, id).Scan(&status); err != nil {
				if pgErrNotFound(err) {
					return ErrNotFound
				}
				return err
			}
			if status == "acked" {
				return nil // 幂等：重复确认返回首次结果
			}
			return fmt.Errorf("%w: 告警当前状态为 %s，仅 active 可确认", ErrConflict, status)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator) VALUES ($1,'ack',$2)`, id, actor); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "alarm.ack", "alarm", id, nil, map[string]any{"status": "acked"}, "", ip, ua); err != nil {
			return err
		}
		return insertAlarmOutbox(ctx, tx, "alarm.ack", id)
	}); err != nil {
		return nil, err
	}
	d, err := s.GetAlarm(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Alarm, nil
}

func (s *Store) CloseAlarm(ctx context.Context, id, reason, actor, ip, ua string) (*Alarm, error) {
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='closed', closed_by=$2, closed_at=now(), close_reason=$3
			WHERE id=$1 AND status IN ('active','acked','suppressed')`, id, actor, reason)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var status string
			if err := tx.QueryRow(ctx, `SELECT status FROM rcs.alarm WHERE id=$1`, id).Scan(&status); err != nil {
				if pgErrNotFound(err) {
					return ErrNotFound
				}
				return err
			}
			return fmt.Errorf("%w: 告警当前状态为 %s，不允许关闭", ErrConflict, status)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'close',$2,$3)`,
			id, actor, marshal(map[string]any{"reason": reason})); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "alarm.close", "alarm", id, nil, map[string]any{"status": "closed"}, reason, ip, ua); err != nil {
			return err
		}
		return insertAlarmOutbox(ctx, tx, "alarm.close", id)
	}); err != nil {
		return nil, err
	}
	d, err := s.GetAlarm(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Alarm, nil
}

// SuppressAlarm 屏蔽告警：durationSec=0 时取 rule.suppressSec（默认 300），到期由 worker 恢复（裁定 C-02）。
func (s *Store) SuppressAlarm(ctx context.Context, id string, durationSec int, reason, actor, ip, ua string) (*Alarm, error) {
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		var status string
		var ruleSec int
		if err := tx.QueryRow(ctx, `SELECT a.status, COALESCE(r.suppress_sec,300) FROM rcs.alarm a
			LEFT JOIN rcs.alarm_rule r ON r.id=a.rule_id WHERE a.id=$1`, id).Scan(&status, &ruleSec); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if status != "active" && status != "acked" {
			return fmt.Errorf("%w: 告警当前状态为 %s，仅 active/acked 可屏蔽", ErrConflict, status)
		}
		if durationSec <= 0 {
			durationSec = ruleSec
			if durationSec <= 0 {
				durationSec = 300
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='suppressed', suppressed_until=now()+make_interval(secs=>$2)
			WHERE id=$1`, id, durationSec); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'suppress',$2,$3)`,
			id, actor, marshal(map[string]any{"durationSec": durationSec, "reason": reason})); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "alarm.suppress", "alarm", id, map[string]any{"status": status},
			map[string]any{"status": "suppressed", "durationSec": durationSec}, reason, ip, ua); err != nil {
			return err
		}
		return insertAlarmOutbox(ctx, tx, "alarm.suppress", id)
	}); err != nil {
		return nil, err
	}
	d, err := s.GetAlarm(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Alarm, nil
}

// NotifyAlarm 通知重发：channelIDs 空 = 全部启用渠道；无可用渠道返回 ErrNoChannel（RCS-4001）。
func (s *Store) NotifyAlarm(ctx context.Context, id string, channelIDs []string, reason, actor, ip, ua string) ([]string, error) {
	var ids []string
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM rcs.alarm WHERE id=$1`, id).Scan(&status); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if status != "active" && status != "acked" && status != "suppressed" {
			return fmt.Errorf("%w: 告警当前状态为 %s，不允许重发通知", ErrConflict, status)
		}
		var rows pgx.Rows
		var err error
		if len(channelIDs) == 0 {
			rows, err = tx.Query(ctx, `SELECT id::text, name FROM rcs.notify_channel WHERE is_enabled ORDER BY name`)
		} else {
			rows, err = tx.Query(ctx, `SELECT id::text, name FROM rcs.notify_channel
				WHERE is_enabled AND (id::text = ANY($1) OR name = ANY($1)) ORDER BY name`, channelIDs)
		}
		if err != nil {
			return err
		}
		type channel struct{ id, name string }
		var channels []channel
		for rows.Next() {
			var c channel
			if err := rows.Scan(&c.id, &c.name); err != nil {
				rows.Close()
				return err
			}
			channels = append(channels, c)
		}
		rows.Close()
		if len(channels) == 0 {
			return ErrNoChannel
		}
		for _, c := range channels {
			var notifyID int64
			if err := tx.QueryRow(ctx, `INSERT INTO rcs.notify_record (alarm_id,channel_id,state,attempts)
				VALUES ($1,$2,'pending',0) RETURNING id`, id, c.id).Scan(&notifyID); err != nil {
				return err
			}
			ids = append(ids, fmt.Sprintf("%d", notifyID))
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'notify',$2,$3)`,
				id, actor, marshal(map[string]any{"channelId": c.id, "channelName": c.name, "state": "pending", "reason": reason})); err != nil {
				return err
			}
		}
		if err := InsertAudit(ctx, tx, actor, "alarm.notify", "alarm", id, nil,
			map[string]any{"channels": len(channels)}, reason, ip, ua); err != nil {
			return err
		}
		return insertAlarmOutbox(ctx, tx, "alarm.notify", id)
	})
	if err != nil {
		return nil, err
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// ExpireSuppressed 屏蔽到期处理：条件已消失则正常关闭，否则恢复 active 并留痕（裁定 C-02）。
func (s *Store) ExpireSuppressed(ctx context.Context) error {
	rows, err := s.PG.Query(ctx, `SELECT a.id::text, COALESCE(r.code,''), a.object_type, a.object_id
		FROM rcs.alarm a LEFT JOIN rcs.alarm_rule r ON r.id=a.rule_id
		WHERE a.status='suppressed' AND a.suppressed_until IS NOT NULL AND a.suppressed_until <= now()`)
	if err != nil {
		return err
	}
	type expired struct{ id, ruleCode, objectType, objectID string }
	var list []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.id, &e.ruleCode, &e.objectType, &e.objectID); err != nil {
			rows.Close()
			return err
		}
		list = append(list, e)
	}
	rows.Close()
	for _, e := range list {
		err := s.Tx(ctx, func(tx pgx.Tx) error {
			active, err := alarmConditionActive(ctx, tx, e.ruleCode, e.objectType, e.objectID)
			if err != nil {
				return err
			}
			if active {
				if _, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='active', suppressed_until=NULL WHERE id=$1`, e.id); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail)
					VALUES ($1,'raise','system','{"reason":"suppress_expired"}'::jsonb)`, e.id); err != nil {
					return err
				}
				return insertAlarmOutbox(ctx, tx, "alarm.raise", e.id)
			}
			if _, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='closed', suppressed_until=NULL,
				closed_by='system', closed_at=now(), close_reason='屏蔽到期且条件已恢复' WHERE id=$1`, e.id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail)
				VALUES ($1,'close','system','{"reason":"suppress_expired_condition_cleared"}'::jsonb)`, e.id); err != nil {
				return err
			}
			return insertAlarmOutbox(ctx, tx, "alarm.close", e.id)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// alarmConditionActive 判断告警对应条件是否仍然成立；未知规则按仍成立处理（保守恢复 active）。
func alarmConditionActive(ctx context.Context, tx pgx.Tx, ruleCode, objectType, objectID string) (bool, error) {
	var active bool
	var sql string
	switch ruleCode {
	case "device_offline":
		sql = `SELECT EXISTS (SELECT 1 FROM rcs.vehicle WHERE code=$1 AND status='offline' AND deleted_at IS NULL)`
	case "battery_force":
		sql = `SELECT EXISTS (SELECT 1 FROM rcs.vehicle WHERE code=$1 AND COALESCE(battery,0) < 20 AND deleted_at IS NULL)`
	case "resource_occupied_long":
		sql = `SELECT EXISTS (SELECT 1 FROM rcs.resource_occupancy o JOIN rcs.resource r ON r.id=o.resource_id
			WHERE r.code=$1 AND o.released_at IS NULL AND o.started_at < now() - interval '10 minutes')`
	case "task_failed":
		sql = `SELECT EXISTS (SELECT 1 FROM rcs.task WHERE (id::text=$1 OR ext_task_id=$1) AND status='failed'
			AND finished_at > now() - interval '5 minutes')`
	default:
		return true, nil
	}
	if err := tx.QueryRow(ctx, sql, objectID).Scan(&active); err != nil {
		return false, err
	}
	return active, nil
}

// CloseRecoveredOfflineAlarms 车辆心跳恢复后自动关闭对应的设备离线告警（避免启动抖动留下长期 active 告警）。
func (s *Store) CloseRecoveredOfflineAlarms(ctx context.Context) (int, error) {
	rows, err := s.PG.Query(ctx, `SELECT a.id::text FROM rcs.alarm a
		JOIN rcs.vehicle v ON v.code = a.object_id
		JOIN rcs.alarm_rule r ON r.id = a.rule_id
		WHERE r.code='device_offline' AND a.status IN ('active','acked')
		  AND v.status <> 'offline' AND v.deleted_at IS NULL`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	closed := 0
	for _, id := range ids {
		err := s.Tx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='closed', closed_by='system', closed_at=now(),
				close_reason='车辆恢复在线' WHERE id=$1 AND status IN ('active','acked')`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail)
				VALUES ($1,'close','system','{"reason":"vehicle_online"}'::jsonb)`, id); err != nil {
				return err
			}
			return insertAlarmOutbox(ctx, tx, "alarm.close", id)
		})
		if err != nil {
			return closed, err
		}
		closed++
	}
	return closed, nil
}

func insertAlarmOutbox(ctx context.Context, tx pgx.Tx, typ, alarmID string) error {
	var mapID, level, objectType, objectID, status, title string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(map_id::text,''), level, object_type, object_id, status, title
		FROM rcs.alarm WHERE id=$1`, alarmID).Scan(&mapID, &level, &objectType, &objectID, &status, &title); err != nil {
		return err
	}
	eventID := "evt-" + fmt.Sprintf("%d", time.Now().UnixNano())
	ev := map[string]any{"eventId": eventID, "type": typ, "version": 1,
		"occurredAt": NowISO(), "mapId": mapID, "shardKey": mapID,
		"payload": map[string]any{"alarmId": alarmID, "level": level, "objectType": objectType, "objectId": objectID,
			"status": status, "title": title, "mapId": mapID}}
	return InsertOutbox(ctx, tx, eventID, "ev:alarm", mapID, ev)
}

func (s *Store) ListAlarmRules(ctx context.Context) ([]AlarmRule, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, code, name, metric, operator, COALESCE(threshold,0), duration_sec, level,
		suppress_sec, escalate_sec, channels, is_enabled FROM rcs.alarm_rule ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlarmRule
	for rows.Next() {
		var r AlarmRule
		if err := rows.Scan(&r.ID, &r.Code, &r.Name, &r.Metric, &r.Operator, &r.Threshold, &r.DurationSec, &r.Level,
			&r.SuppressSec, &r.EscalateSec, &r.Channels, &r.IsEnabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if out == nil {
		out = []AlarmRule{}
	}
	return out, rows.Err()
}

func (s *Store) UpdateAlarmRule(ctx context.Context, id string, patch map[string]any, actor string) (*AlarmRule, error) {
	sets := []string{}
	args := []any{id}
	i := 2
	for key, col := range map[string]string{
		"threshold": "threshold", "durationSec": "duration_sec", "level": "level", "suppressSec": "suppress_sec",
		"escalateSec": "escalate_sec", "isEnabled": "is_enabled", "name": "name", "channels": "channels",
	} {
		if v, ok := patch[key]; ok {
			sets = append(sets, fmt.Sprintf("%s=$%d", col, i))
			args = append(args, v)
			i++
		}
	}
	if len(sets) == 0 {
		return nil, fmt.Errorf("%w: 无可更新字段", ErrConflict)
	}
	sets = append(sets, "updated_at=now()")
	rows, err := s.PG.Exec(ctx, `UPDATE rcs.alarm_rule SET `+strings.Join(sets, ",")+` WHERE id=$1`, args...)
	if err != nil {
		return nil, err
	}
	if rows.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := InsertAudit(ctx, s.PG, actor, "alarm.rule.update", "alarm_rule", id, nil, patch, "", "", ""); err != nil {
		return nil, err
	}
	list, err := s.ListAlarmRules(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

type RaiseAlarmInput struct {
	RuleCode   string
	MapID      string
	Level      string
	ObjectType string
	ObjectID   string
	TaskID     string
	Title      string
	Detail     string
}

// RaiseAlarm 规则触发：同规则同对象活跃告警合并计数（NET-005）。
func (s *Store) RaiseAlarm(ctx context.Context, in RaiseAlarmInput) (string, bool, error) {
	var id string
	created := false
	detail := marshal(map[string]any{"message": in.Detail})
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var ruleID string
		if in.RuleCode != "" {
			_ = tx.QueryRow(ctx, `SELECT id::text FROM rcs.alarm_rule WHERE code=$1`, in.RuleCode).Scan(&ruleID)
		}
		err := tx.QueryRow(ctx, `SELECT id::text FROM rcs.alarm WHERE object_type=$1 AND object_id=$2 AND status IN ('active','suppressed')
			AND ($3='' OR rule_id::text=$3) ORDER BY last_at DESC LIMIT 1`, in.ObjectType, in.ObjectID, ruleID).Scan(&id)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE rcs.alarm SET count=count+1, last_at=now(), level=$2, title=$3, detail=$4 WHERE id=$1`,
				id, in.Level, in.Title, detail)
			return err
		}
		if !pgErrNotFound(err) {
			return err
		}
		created = true
		err = tx.QueryRow(ctx, `INSERT INTO rcs.alarm (rule_id,map_id,level,object_type,object_id,task_id,title,detail,status)
			VALUES (NULLIF($1,'')::uuid,NULLIF($2,'')::uuid,$3,$4,$5,NULLIF($6,'')::uuid,$7,$8,'active') RETURNING id::text`,
			ruleID, in.MapID, in.Level, in.ObjectType, in.ObjectID, in.TaskID, in.Title, detail).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator) VALUES ($1,'raise','system')`, id); err != nil {
			return err
		}
		chRows, err := tx.Query(ctx, `SELECT id FROM rcs.notify_channel WHERE is_enabled LIMIT 2`)
		if err != nil {
			return err
		}
		var channelIDs []string
		for chRows.Next() {
			var cid string
			if err := chRows.Scan(&cid); err != nil {
				chRows.Close()
				return err
			}
			channelIDs = append(channelIDs, cid)
		}
		chRows.Close()
		for _, cid := range channelIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.notify_record (alarm_id,channel_id,state,attempts,sent_at)
				VALUES ($1,$2,'sent',1,now())`, id, cid); err != nil {
				return err
			}
		}
		return insertAlarmOutbox(ctx, tx, "alarm.raise", id)
	})
	return id, created, err
}
