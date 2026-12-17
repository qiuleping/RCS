package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	// ErrVersionConflict 草稿版本号乐观锁冲突（api-contract 4.2.10 → RCS-1002）。
	ErrVersionConflict = errors.New("version conflict")
	// ErrNoChannel 无可用通知渠道（api-contract 4.2.8 → RCS-4001）。
	ErrNoChannel = errors.New("no notify channel")
	// ErrElevatorUnavailable 电梯离线/禁用/故障（api-contract 4.2.9 → RCS-3002）。
	ErrElevatorUnavailable = errors.New("elevator unavailable")
	// ErrFloorNotServed 楼层不在 servedFloors（api-contract 4.2.9 → RCS-4001）。
	ErrFloorNotServed = errors.New("floor not served")
)

// VersionConflictError 携带当前草稿版本，供前端刷新后重试。
type VersionConflictError struct {
	Current int64
}

func (e *VersionConflictError) Error() string { return "draft version conflict" }
func (e *VersionConflictError) Is(target error) bool {
	return target == ErrVersionConflict
}

// PublishValidationError 地图发布校验未通过：blocking → RCS-3003，仅 warnings → RCS-3005。
type PublishValidationError struct {
	Blocking []MapIssue
	Warnings []MapIssue
}

func (e *PublishValidationError) Error() string {
	if len(e.Blocking) > 0 {
		return "map has blocking issues"
	}
	return "map has warnings"
}

type Store struct {
	PG  *pgxpool.Pool
	RDB *redis.Client
	Env string
}

func New(pg *pgxpool.Pool, rdb *redis.Client, env string) *Store {
	return &Store{PG: pg, RDB: rdb, Env: env}
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// Tx 便捷事务封装；出错回滚。
func (s *Store) Tx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.PG.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// InsertOutbox 在业务事务内写事务性 outbox（architecture 7.5）。
func InsertOutbox(ctx context.Context, tx pgx.Tx, eventID, topic, partitionKey string, payload any) error {
	_, err := tx.Exec(ctx, `INSERT INTO rcs.outbox_event (event_id, topic, partition_key, payload)
		VALUES ($1,$2,$3,$4)`, eventID, topic, partitionKey, marshal(payload))
	return err
}

func InsertAudit(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, actor, action, objectType, objectID string, before, after any, reason, ip, ua string) error {
	_, err := q.Exec(ctx, `INSERT INTO rcs.audit_log (actor, action, object_type, object_id, before, after, reason, source_ip, user_agent)
		VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::inet,$9)`,
		actor, action, objectType, objectID, nullableJSON(before), nullableJSON(after), reason, ip, ua)
	return err
}

func nullableJSON(v any) any {
	if v == nil {
		return nil
	}
	return marshal(v)
}

// NowISO 返回契约口径 ISO 8601（+08:00，毫秒）。
func NowISO() string { return time.Now().Format("2006-01-02T15:04:05.000-07:00") }

func ISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02T15:04:05.000-07:00")
}

func ISOPtr(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return ISO(*t)
}

func scanJSONB(raw []byte, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func pgErrNotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func (s *Store) Health(ctx context.Context) error {
	if err := s.PG.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	if s.RDB != nil {
		if err := s.RDB.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("redis: %w", err)
		}
	}
	return nil
}
