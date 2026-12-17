package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Alarm struct {
	ID          string     `json:"id"`
	RuleID      string     `json:"ruleId"`
	MapID       string     `json:"mapId"`
	Level       string     `json:"level"`
	ObjectType  string     `json:"objectType"`
	ObjectID    string     `json:"objectId"`
	ObjectLabel string     `json:"objectLabel"`
	TaskID      string     `json:"taskId"`
	Title       string     `json:"title"`
	Detail      string     `json:"detail"`
	Status      string     `json:"status"`
	FirstAt     time.Time  `json:"firstAt"`
	LastAt      time.Time  `json:"lastAt"`
	Count       int        `json:"count"`
	AckedBy     string     `json:"ackedBy"`
	AckedAt     *time.Time `json:"ackedAt"`
	ClosedBy    string     `json:"closedBy"`
	ClosedAt    *time.Time `json:"closedAt"`
	CloseReason string     `json:"closeReason"`
	SuppressedUntil *time.Time `json:"suppressedUntil,omitempty"`
}

type AlarmLog struct {
	ID       int64          `json:"id"`
	Action   string         `json:"action"`
	Operator string         `json:"operator"`
	At       time.Time      `json:"at"`
	Detail   map[string]any `json:"detail,omitempty"`
}

type AlarmNotify struct {
	ID        int64      `json:"id"`
	ChannelID string     `json:"channelId"`
	Channel   string     `json:"channelName"`
	Type      string     `json:"type"`
	State     string     `json:"state"`
	Attempts  int        `json:"attempts"`
	LastError string     `json:"lastError"`
	CreatedAt *time.Time `json:"createdAt"`
	SentAt    *time.Time `json:"sentAt"`
}

type AlarmDetail struct {
	Alarm
	Rule   *AlarmRule   `json:"rule"`
	Logs   []AlarmLog   `json:"logs"`
	Notify []AlarmNotify `json:"notify"`
}

type AlarmRule struct {
	ID           string  `json:"id"`
	Code         string  `json:"code"`
	Name         string  `json:"name"`
	Metric       string  `json:"metric"`
	Operator     string  `json:"operator"`
	Threshold    float64 `json:"threshold"`
	DurationSec  int     `json:"durationSec"`
	Level        string  `json:"level"`
	SuppressSec  int     `json:"suppressSec"`
	EscalateSec  *int    `json:"escalateSec"`
	Channels     []string `json:"channels"`
	IsEnabled    bool    `json:"isEnabled"`
	Scope        string  `json:"scope"`
}

const alarmSelect = `
	SELECT a.id::text, COALESCE(a.rule_id::text,''), COALESCE(a.map_id::text,''), a.level, a.object_type, a.object_id,
	       COALESCE(a.task_id::text,''), a.title,
	       CASE WHEN jsonb_typeof(a.detail)='string' THEN a.detail #>> '{}' ELSE COALESCE(a.detail->>'message', a.detail::text) END,
	       a.status, a.first_at, a.last_at, a.count, COALESCE(a.acked_by,''), a.acked_at,
	       COALESCE(a.closed_by,''), a.closed_at, COALESCE(a.close_reason,''), a.suppressed_until
	FROM rcs.alarm a`

func scanAlarm(row pgx.Row) (*Alarm, error) {
	var a Alarm
	if err := row.Scan(&a.ID, &a.RuleID, &a.MapID, &a.Level, &a.ObjectType, &a.ObjectID, &a.TaskID, &a.Title,
		&a.Detail, &a.Status, &a.FirstAt, &a.LastAt, &a.Count, &a.AckedBy, &a.AckedAt, &a.ClosedBy, &a.ClosedAt, &a.CloseReason,
		&a.SuppressedUntil); err != nil {
		return nil, err
	}
	a.ObjectLabel = alarmObjectLabel(a.ObjectType, a.ObjectID)
	return &a, nil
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

func (s *Store) ListAlarms(ctx context.Context, mapID string, levels, statuses []string, objectType, keyword string, from time.Time) ([]Alarm, error) {
	var where []string
	var args []any
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", fmt.Sprintf("$%d", len(args)), 1)
		}
		where = append(where, cond)
	}
	if mapID != "" {
		add("a.map_id = ?::uuid", mapID)
	}
	if len(levels) > 0 {
		add("a.level = ANY(?)", levels)
	}
	if len(statuses) > 0 {
		add("a.status = ANY(?)", statuses)
	}
	if objectType != "" {
		add("a.object_type = ?", objectType)
	}
	if keyword != "" {
		add("(a.title ILIKE ? OR a.object_id ILIKE ?)", "%"+keyword+"%", "%"+keyword+"%")
	}
	if !from.IsZero() {
		add("a.last_at >= ?", from)
	}
	sql := alarmSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += " ORDER BY a.last_at DESC LIMIT 500"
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

func (s *Store) GetAlarm(ctx context.Context, id string) (*AlarmDetail, error) {
	a, err := scanAlarm(s.PG.QueryRow(ctx, alarmSelect+` WHERE a.id=$1`, id))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d := &AlarmDetail{Alarm: *a}
	if a.RuleID != "" {
		for _, r := range mustRules(ctx, s) {
			if r.ID == a.RuleID {
				rr := r
				d.Rule = &rr
				break
			}
		}
	}
	rows, err := s.PG.Query(ctx, `SELECT id,action,COALESCE(operator,''),occurred_at,detail FROM rcs.alarm_event
		WHERE alarm_id=$1 ORDER BY occurred_at DESC LIMIT 200`, id)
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
	rows, err = s.PG.Query(ctx, `SELECT r.id, c.id::text, c.name, c.type, r.state, r.attempts, COALESCE(r.last_error,''), r.created_at, r.sent_at
		FROM rcs.notify_record r JOIN rcs.notify_channel c ON c.id=r.channel_id
		WHERE r.alarm_id=$1 ORDER BY r.created_at DESC LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n AlarmNotify
		if err := rows.Scan(&n.ID, &n.ChannelID, &n.Channel, &n.Type, &n.State, &n.Attempts, &n.LastError, &n.CreatedAt, &n.SentAt); err != nil {
			rows.Close()
			return nil, err
		}
		d.Notify = append(d.Notify, n)
	}
	rows.Close()
	if d.Logs == nil {
		d.Logs = []AlarmLog{}
	}
	if d.Notify == nil {
		d.Notify = []AlarmNotify{}
	}
	return d, nil
}

func (s *Store) AckAlarm(ctx context.Context, id, actor, ip, ua string) (*Alarm, error) {
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='acked', acked_by=$2, acked_at=now()
			WHERE id=$1 AND status IN ('active','suppressed')`, id, actor)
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
			return fmt.Errorf("%w: 告警当前状态为 %s", ErrConflict, status)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator) VALUES ($1,'ack',$2)`, id, actor); err != nil {
			return err
		}
		return InsertAudit(ctx, tx, actor, "alarm.ack", "alarm", id, nil, map[string]any{"status": "acked"}, "", ip, ua)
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
			WHERE id=$1 AND status <> 'closed'`, id, actor, reason)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, err := tx.Exec(ctx, `SELECT 1`); err != nil {
				return err
			}
			return fmt.Errorf("%w: 告警不存在或已关闭", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'close',$2,$3)`,
			id, actor, marshal(map[string]any{"reason": reason})); err != nil {
			return err
		}
		return InsertAudit(ctx, tx, actor, "alarm.close", "alarm", id, nil, map[string]any{"status": "closed"}, reason, ip, ua)
	}); err != nil {
		return nil, err
	}
	d, err := s.GetAlarm(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Alarm, nil
}

func (s *Store) SuppressAlarm(ctx context.Context, id string, seconds int, actor, ip, ua string) (*Alarm, error) {
	if seconds < 60 {
		seconds = 60
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE rcs.alarm SET status='suppressed', suppressed_until=now()+make_interval(secs => $2)
			WHERE id=$1 AND status <> 'closed'`, id, seconds)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: 告警不存在或已关闭", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'suppress',$2,$3)`,
			id, actor, marshal(map[string]any{"durationSec": seconds, "suppressedUntil": time.Now().Add(time.Duration(seconds) * time.Second).Format(time.RFC3339)})); err != nil {
			return err
		}
		return InsertAudit(ctx, tx, actor, "alarm.suppress", "alarm", id, nil, map[string]any{"durationSec": seconds}, "", ip, ua)
	}); err != nil {
		return nil, err
	}
	d, err := s.GetAlarm(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Alarm, nil
}

// NotifyAlarm 人工指定通知渠道补发：渠道名不存在/停用返回冲突，记录 pending 由 worker 外发（C-02）。
func (s *Store) NotifyAlarm(ctx context.Context, id string, channels []string, reason, actor string) ([]int64, error) {
	var ids []int64
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM rcs.alarm WHERE id=$1)`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		var channelIDs []string
		if len(channels) == 0 {
			rows, err := tx.Query(ctx, `SELECT id::text FROM rcs.notify_channel WHERE is_enabled ORDER BY name`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var cid string
				if rows.Scan(&cid) == nil {
					channelIDs = append(channelIDs, cid)
				}
			}
			rows.Close()
			if len(channelIDs) == 0 {
				return conflictf("无可用通知渠道")
			}
		} else {
			for _, name := range channels {
				var cid string
				if err := tx.QueryRow(ctx, `SELECT id::text FROM rcs.notify_channel WHERE (name=$1 OR id::text=$1) AND is_enabled`, name).Scan(&cid); err != nil {
					if pgErrNotFound(err) {
						return conflictf("通知渠道 %s 不存在或已停用", name)
					}
					return err
				}
				channelIDs = append(channelIDs, cid)
			}
		}
		for _, cid := range channelIDs {
			var nid int64
			if err := tx.QueryRow(ctx, `INSERT INTO rcs.notify_record (alarm_id,channel_id,state,attempts)
				VALUES ($1,$2,'pending',0) RETURNING id`, id, cid).Scan(&nid); err != nil {
				return err
			}
			ids = append(ids, nid)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'notify',$2,$3)`,
			id, actor, marshal(map[string]any{"channels": channels, "reason": reason, "manual": true})); err != nil {
			return err
		}
		return InsertAudit(ctx, tx, actor, "alarm.notify", "alarm", id, nil,
			map[string]any{"channels": channels, "reason": reason}, reason, "", "")
	}); err != nil {
		return nil, err
	}
	return ids, nil
}

// PendingNotification 是待外发通知记录（worker 外发，失败按 max_retry 重试）。
type PendingNotification struct {
	ID        int64
	AlarmID   string
	Title     string
	Detail    string
	Level     string
	Channel   string
	Type      string
	URL       string
	Headers   []byte
	TimeoutMs int
	MaxRetry  int
	Attempts  int
}

func (s *Store) PendingNotifications(ctx context.Context, limit int) ([]PendingNotification, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.PG.Query(ctx, `SELECT n.id, n.alarm_id::text, a.title, a.level,
		CASE WHEN jsonb_typeof(a.detail)='string' THEN a.detail #>> '{}' ELSE COALESCE(a.detail->>'message', a.detail::text) END,
		c.name, c.type, c.url, c.headers, c.timeout_ms, c.max_retry, n.attempts
		FROM rcs.notify_record n JOIN rcs.alarm a ON a.id=n.alarm_id JOIN rcs.notify_channel c ON c.id=n.channel_id
		WHERE n.state='pending' AND c.is_enabled ORDER BY n.id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingNotification
	for rows.Next() {
		var n PendingNotification
		if err := rows.Scan(&n.ID, &n.AlarmID, &n.Title, &n.Level, &n.Detail, &n.Channel, &n.Type, &n.URL, &n.Headers,
			&n.TimeoutMs, &n.MaxRetry, &n.Attempts); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkNotification 回写外发结果；失败未达上限保持 pending 供下轮重试。
func (s *Store) MarkNotification(ctx context.Context, id int64, state, errMsg string, attempts, maxRetry int) {
	if state == "failed" && attempts < maxRetry {
		_, _ = s.PG.Exec(ctx, `UPDATE rcs.notify_record SET state='pending', attempts=$2, last_error=$3 WHERE id=$1`, id, attempts, errMsg)
		return
	}
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.notify_record SET state=$2, attempts=$3, last_error=NULLIF($4,''),
		sent_at=CASE WHEN $2='sent' THEN now() ELSE sent_at END WHERE id=$1`, id, state, attempts, errMsg)
}

func mustRules(ctx context.Context, s *Store) []AlarmRule {
	list, err := s.ListAlarmRules(ctx)
	if err != nil {
		return nil
	}
	return list
}

func (s *Store) RetryNotify(ctx context.Context, id, channel, actor string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var channelID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM rcs.notify_channel WHERE name=$1`, channel).Scan(&channelID); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE rcs.notify_record SET state='sent', attempts=attempts+1, sent_at=now(), last_error=NULL
			WHERE alarm_id=$1 AND channel_id=$2`, id, channelID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.notify_record (alarm_id,channel_id,state,attempts,sent_at)
				VALUES ($1,$2,'sent',1,now())`, id, channelID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail) VALUES ($1,'notify',$2,$3)`,
			id, actor, marshal(map[string]any{"channel": channel, "manual": true}))
		return err
	})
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
		r.Scope = "全部设备"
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

// RaiseAlarm 规则触发：同规则同对象活跃告警合并计数（NET-005 抑制窗口由 worker 控制）。
func (s *Store) RaiseAlarm(ctx context.Context, in RaiseAlarmInput) (string, bool, error) {
	var id string
	created := false
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var ruleID string
		if in.RuleCode != "" {
			_ = tx.QueryRow(ctx, `SELECT id::text FROM rcs.alarm_rule WHERE code=$1`, in.RuleCode).Scan(&ruleID)
		}
		err := tx.QueryRow(ctx, `SELECT id::text FROM rcs.alarm WHERE object_type=$1 AND object_id=$2 AND status IN ('active','suppressed')
			AND ($3='' OR rule_id::text=$3) ORDER BY last_at DESC LIMIT 1`, in.ObjectType, in.ObjectID, ruleID).Scan(&id)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE rcs.alarm SET count=count+1, last_at=now(), level=$2, title=$3, detail=$4 WHERE id=$1`,
				id, in.Level, in.Title, marshal(in.Detail))
			return err
		}
		if !pgErrNotFound(err) {
			return err
		}
		created = true
		err = tx.QueryRow(ctx, `INSERT INTO rcs.alarm (rule_id,map_id,level,object_type,object_id,task_id,title,detail,status)
			VALUES (NULLIF($1,'')::uuid,NULLIF($2,'')::uuid,$3,$4,$5,NULLIF($6,'')::uuid,$7,$8,'active') RETURNING id::text`,
			ruleID, in.MapID, in.Level, in.ObjectType, in.ObjectID, in.TaskID, in.Title, marshal(in.Detail)).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator) VALUES ($1,'raise','system')`, id); err != nil {
			return err
		}
		// 通知记录（本地演示直接置 sent；生产由 worker 走 webhook）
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
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "alarm", "version": 1,
			"occurredAt": NowISO(), "mapId": in.MapID, "shardKey": in.MapID,
			"payload": map[string]any{"alarmId": id, "level": in.Level, "objectType": in.ObjectType, "objectId": in.ObjectID,
				"status": "active", "title": in.Title, "mapId": in.MapID}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:alarm", in.MapID, ev)
	})
	return id, created, err
}

// ExpireSuppressed 将到达 suppressed_until 的告警恢复 active（C-02/NET-005）。
func (s *Store) ExpireSuppressed(ctx context.Context) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE rcs.alarm SET status='active', suppressed_until=NULL
			WHERE status='suppressed' AND (suppressed_until IS NULL OR suppressed_until <= now())
			RETURNING id::text`)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail)
				VALUES ($1,'unsuppress','system','{"reason":"屏蔽到期"}')`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

var _ = json.Marshal
