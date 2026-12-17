package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type OutboxEvent struct {
	ID           int64
	EventID      string
	Topic        string
	PartitionKey string
	Payload      []byte
}

func (s *Store) UnpublishedOutbox(ctx context.Context, limit int) ([]OutboxEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.PG.Query(ctx, `SELECT id, event_id, topic, partition_key, payload FROM rcs.outbox_event
		WHERE published_at IS NULL ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEvent
	for rows.Next() {
		var e OutboxEvent
		if err := rows.Scan(&e.ID, &e.EventID, &e.Topic, &e.PartitionKey, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) MarkOutboxPublished(ctx context.Context, id int64) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.outbox_event SET published_at=now(), attempts=attempts+1 WHERE id=$1`, id)
	return err
}

func (s *Store) MarkOutboxError(ctx context.Context, id int64, msg string) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.outbox_event SET attempts=attempts+1, last_error=$2 WHERE id=$1`, id, msg)
	return err
}

type CallbackJob struct {
	ID         string
	ClientID   string
	TaskID     string
	StatusSeq  int
	Status     string
	ReqID      string
	Payload    []byte
	Attempts   int
	CallbackURL string
	TimeoutMs  int
}

func (s *Store) DueCallbacks(ctx context.Context, limit int) ([]CallbackJob, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.PG.Query(ctx, `SELECT c.id::text, c.client_id, c.task_id::text, c.status_seq, c.status, c.req_id, c.payload, c.attempts,
		COALESCE(e.callback_url,''), COALESCE(e.timeout_ms,5000)
		FROM rcs.ext_callback c LEFT JOIN rcs.ext_client e ON e.client_id=c.client_id
		WHERE c.state IN ('pending','failed') AND (c.next_retry_at IS NULL OR c.next_retry_at <= now())
		ORDER BY c.created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CallbackJob
	for rows.Next() {
		var j CallbackJob
		if err := rows.Scan(&j.ID, &j.ClientID, &j.TaskID, &j.StatusSeq, &j.Status, &j.ReqID, &j.Payload, &j.Attempts,
			&j.CallbackURL, &j.TimeoutMs); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) MarkCallbackSucceeded(ctx context.Context, id string) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.ext_callback SET state='succeeded', attempts=attempts+1, finished_at=now(), last_error=NULL WHERE id=$1`, id)
	return err
}

func (s *Store) RetryCallback(ctx context.Context, id, errMsg string, attempts int, next time.Time) error {
	state := "failed"
	if attempts >= 8 {
		state = "dead"
	}
	_, err := s.PG.Exec(ctx, `UPDATE rcs.ext_callback SET state=$2, attempts=$3, next_retry_at=$4, last_error=$5 WHERE id=$1`,
		id, state, attempts, next, errMsg)
	return err
}

type ExtClient struct {
	ClientID        string   `json:"clientId"`
	Name            string   `json:"name"`
	Status          string   `json:"status"`
	CallbackURL     string   `json:"callbackUrl"`
	ResourceCtrlURL string   `json:"resourceCtrlUrl"`
	IPWhitelist     []string `json:"ipWhitelist"`
	AuthMode        string   `json:"authMode"`
	TimeoutMs       int      `json:"timeoutMs"`
}

func (s *Store) GetExtClient(ctx context.Context, clientID string) (*ExtClient, error) {
	var c ExtClient
	err := s.PG.QueryRow(ctx, `SELECT client_id,name,status,COALESCE(callback_url,''),COALESCE(resource_ctrl_url,''),
		ip_whitelist,auth_mode,timeout_ms FROM rcs.ext_client WHERE client_id=$1`, clientID).
		Scan(&c.ClientID, &c.Name, &c.Status, &c.CallbackURL, &c.ResourceCtrlURL, &c.IPWhitelist, &c.AuthMode, &c.TimeoutMs)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	return &c, err
}

// IdempotencyLookup 返回已处理过的响应（EXT-005）。
func (s *Store) IdempotencyLookup(ctx context.Context, clientID, reqID string) (int, []byte, bool, error) {
	var code int
	var body []byte
	err := s.PG.QueryRow(ctx, `SELECT response_code, response_body FROM rcs.idempotency_record WHERE client_id=$1 AND req_id=$2`, clientID, reqID).
		Scan(&code, &body)
	if pgErrNotFound(err) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	return code, body, true, nil
}

func (s *Store) SaveIdempotency(ctx context.Context, tx pgx.Tx, clientID, reqID, iface string, taskID string, code int, body any) error {
	_, err := tx.Exec(ctx, `INSERT INTO rcs.idempotency_record (client_id,req_id,interface,task_id,response_code,response_body)
		VALUES ($1,$2,$3,NULLIF($4,'')::uuid,$5,$6) ON CONFLICT (client_id,req_id) DO NOTHING`,
		clientID, reqID, iface, taskID, code, marshal(body))
	return err
}

func (s *Store) InsertExtMessage(ctx context.Context, direction, iface, clientID, reqID, taskID string, httpStatus int, costMs int, result string, reqBody, respBody any, errorCode int) {
	_, _ = s.PG.Exec(ctx, `INSERT INTO rcs.ext_message_log (direction,interface,client_id,req_id,task_id,http_status,cost_ms,result,req_body,resp_body,error_code)
		VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),NULLIF($5,'')::uuid,$6,$7,$8,$9,$10,$11)`,
		direction, iface, clientID, reqID, taskID, httpStatus, costMs, result, nullableJSON(reqBody), nullableJSON(respBody), errorCode)
}

func (s *Store) InsertPluginDecision(ctx context.Context, kind, plugin, taskID, vehicleID string, output any, costMs int, result string) {
	_, _ = s.PG.Exec(ctx, `INSERT INTO rcs.plugin_decision_log (kind,plugin,task_id,vehicle_id,output,cost_ms,result)
		VALUES ($1,$2,NULLIF($3,'')::uuid,NULLIF($4,'')::uuid,$5,$6,$7)`,
		kind, plugin, taskID, vehicleID, nullableJSON(output), costMs, result)
}

func (s *Store) InsertPluginDegrade(ctx context.Context, kind, plugin, reason string, detail any) {
	_, _ = s.PG.Exec(ctx, `INSERT INTO rcs.plugin_degrade_event (kind,plugin,reason,detail) VALUES ($1,$2,$3,$4)`,
		kind, plugin, reason, nullableJSON(detail))
}

// PluginParams 读取算法插件热更新参数（ALG-001）。
func (s *Store) PluginParams(ctx context.Context, kind string) map[string]any {
	var raw []byte
	if err := s.PG.QueryRow(ctx, `SELECT params FROM rcs.algo_plugin WHERE kind=$1 ORDER BY is_enabled DESC, updated_at DESC LIMIT 1`, kind).Scan(&raw); err != nil {
		return map[string]any{}
	}
	out := map[string]any{}
	_ = scanJSONB(raw, &out)
	return out
}

func (s *Store) AcquireShard(ctx context.Context, shard, leader string, ttl time.Duration) (bool, error) {
	var ok bool
	err := s.PG.QueryRow(ctx, `INSERT INTO rcs.sched_shard (shard_key, leader_id, lease_until, updated_at)
		VALUES ($1,$2,now()+$3::interval,now())
		ON CONFLICT (shard_key) DO UPDATE SET leader_id=EXCLUDED.leader_id, lease_until=EXCLUDED.lease_until, updated_at=now()
		WHERE rcs.sched_shard.leader_id=EXCLUDED.leader_id OR rcs.sched_shard.lease_until < now()
		RETURNING leader_id=$2`, shard, leader, ttl.String()).Scan(&ok)
	if pgErrNotFound(err) {
		return false, nil
	}
	return ok, err
}

func (s *Store) HeartbeatShard(ctx context.Context, shard, leader string, vehicleCount int, ttl time.Duration) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.sched_shard SET lease_until=now()+$3::interval, world_state_at=now(),
		vehicle_count=$4, updated_at=now() WHERE shard_key=$1 AND leader_id=$2`, shard, leader, ttl.String(), vehicleCount)
}

func (s *Store) ReleaseShard(ctx context.Context, shard, leader string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.sched_shard SET lease_until=now(), updated_at=now() WHERE shard_key=$1 AND leader_id=$2`, shard, leader)
}

func (s *Store) InsertDispatchLog(ctx context.Context, cycleID, taskID, vehicleID, algoName string, candidateCount int, score any, decision, reason string, costMs int) {
	_, _ = s.PG.Exec(ctx, `INSERT INTO rcs.dispatch_log (cycle_id,task_id,vehicle_id,algo,candidate_count,score,decision,reason,cost_ms)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,$5,$6,$7,$8,$9)`,
		cycleID, taskID, vehicleID, algoName, candidateCount, nullableJSON(score), decision, reason, costMs)
}
