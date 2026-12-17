package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

type Worker struct {
	Store  *store.Store
	RDB    *redis.Client
	Cfg    config.Config
	Logger *slog.Logger
	HTTP   *http.Client

	mu        sync.Mutex
	firstSeen map[string]time.Time
}

func New(s *store.Store, r *redis.Client, cfg config.Config, logger *slog.Logger) *Worker {
	return &Worker{Store: s, RDB: r, Cfg: cfg, Logger: logger, HTTP: &http.Client{Timeout: 5 * time.Second}, firstSeen: map[string]time.Time{}}
}

func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.Cfg.WorkerEvery)
	defer ticker.Stop()
	w.runOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

func (w *Worker) runOnce(ctx context.Context) {
	w.publishOutbox(ctx)
	w.dispatchCallbacks(ctx)
	w.evaluateAlarms(ctx)
	_ = w.Store.ExpireSuppressed(ctx)
	w.sendNotifications(ctx)
}

// sendNotifications 外发 pending 通知（webhook），失败按 max_retry 重试（NET-004）。
func (w *Worker) sendNotifications(ctx context.Context) {
	list, err := w.Store.PendingNotifications(ctx, 20)
	if err != nil {
		return
	}
	for _, n := range list {
		body := map[string]any{"alarmId": n.AlarmID, "title": n.Title, "level": n.Level, "detail": n.Detail,
			"channel": n.Channel, "sentAt": time.Now().Format(time.RFC3339)}
		raw, _ := json.Marshal(body)
		timeout := time.Duration(n.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = 3 * time.Second
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, bytes.NewReader(raw))
		if err != nil {
			w.Store.MarkNotification(ctx, n.ID, "failed", err.Error(), n.Attempts+1, n.MaxRetry)
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		var headers map[string]string
		_ = json.Unmarshal(n.Headers, &headers)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(req)
		if err != nil {
			w.Store.MarkNotification(ctx, n.ID, "failed", err.Error(), n.Attempts+1, n.MaxRetry)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			w.Store.MarkNotification(ctx, n.ID, "failed", fmt.Sprintf("http %d", resp.StatusCode), n.Attempts+1, n.MaxRetry)
			continue
		}
		w.Store.MarkNotification(ctx, n.ID, "sent", "", n.Attempts+1, n.MaxRetry)
	}
}

func (w *Worker) publishOutbox(ctx context.Context) {
	events, err := w.Store.UnpublishedOutbox(ctx, 200)
	if err != nil {
		w.Logger.Warn("读取 outbox 失败", "err", err)
		return
	}
	for _, e := range events {
		stream := rdb.StreamKey(w.Cfg.Env, e.Topic, e.PartitionKey)
		err := w.RDB.XAdd(ctx, &redis.XAddArgs{Stream: stream, MaxLen: 100000, Approx: true,
			Values: map[string]any{"event": string(e.Payload), "type": e.Topic}}).Err()
		if err != nil {
			_ = w.Store.MarkOutboxError(ctx, e.ID, err.Error())
			metrics.Inc("rcs_outbox_publish_failed_total")
			continue
		}
		_ = w.Store.MarkOutboxPublished(ctx, e.ID)
		metrics.Inc("rcs_outbox_published_total")
	}
}

func (w *Worker) dispatchCallbacks(ctx context.Context) {
	jobs, err := w.Store.DueCallbacks(ctx, 50)
	if err != nil {
		w.Logger.Warn("读取回调任务失败", "err", err)
		return
	}
	for _, j := range jobs {
		if j.CallbackURL == "" {
			_ = w.Store.MarkCallbackSucceeded(ctx, j.ID)
			continue
		}
		status, errMsg := w.postCallback(ctx, j.CallbackURL, j.TimeoutMs, j.Payload, j.ReqID)
		if errMsg == "" {
			_ = w.Store.MarkCallbackSucceeded(ctx, j.ID)
			w.Store.InsertExtMessage(ctx, "out", "task.status", j.ClientID, j.ReqID, j.TaskID, status, 0, "success", nil, nil, 0)
			metrics.Inc("rcs_callback_success_total")
			continue
		}
		attempts := j.Attempts + 1
		backoff := time.Duration(1<<min(attempts, 8)) * 5 * time.Second
		if backoff > 5*time.Minute {
			backoff = 5 * time.Minute
		}
		_ = w.Store.RetryCallback(ctx, j.ID, errMsg, attempts, time.Now().Add(backoff))
		w.Store.InsertExtMessage(ctx, "out", "task.status", j.ClientID, j.ReqID, j.TaskID, status, 0, "network", nil, nil, 0)
		metrics.Inc("rcs_callback_failed_total")
		if attempts >= 8 {
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "ext_callback_fail", Level: "error",
				ObjectType: "ext_client", ObjectID: j.ClientID, TaskID: j.TaskID,
				Title: "任务状态回调重试耗尽", Detail: fmt.Sprintf("回调 %s 连续失败 %d 次：%s", j.CallbackURL, attempts, errMsg)})
		}
	}
}

func (w *Worker) postCallback(ctx context.Context, url string, timeoutMs int, payload []byte, reqID string) (int, string) {
	cctx := ctx
	if timeoutMs > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Rcs-Req-Id", reqID)
	resp, err := w.HTTP.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, ""
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// evaluateAlarms 运行规则：离线、心跳延迟、低电量、资源超时占用、任务失败、区域容量、电梯故障（NET-001/003）。
func (w *Worker) evaluateAlarms(ctx context.Context) {
	cfg, _ := w.Store.LoadConfig(ctx)
	offlineSec := cfgInt(cfg, "vehicle.heartbeatTimeoutSec", 30)
	rows, err := w.Store.PG.Query(ctx, `UPDATE rcs.vehicle SET status='offline', updated_at=now()
		WHERE status <> 'offline' AND lifecycle='active' AND last_heartbeat_at IS NOT NULL
		  AND last_heartbeat_at < now() - make_interval(secs => $1)
		RETURNING id::text, code, map_id::text`, offlineSec)
	if err == nil {
		for rows.Next() {
			var id, code, mapID string
			if err := rows.Scan(&id, &code, &mapID); err != nil {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "device_offline", MapID: mapID, Level: "error",
				ObjectType: "vehicle", ObjectID: code, Title: "车辆离线", Detail: fmt.Sprintf("车辆 %s 心跳超时 %ds，已置离线", code, offlineSec)})
			w.Store.ReleaseVehicleCharging(ctx, id, "车辆离线")
		}
		rows.Close()
	}

	// 心跳延迟：以 2s 期望上报周期为基线，超过规则阈值（毫秒）持续 30s 触发预警（NET-002）。
	rows, err = w.Store.PG.Query(ctx, `SELECT id::text, code, map_id::text,
		GREATEST(0, EXTRACT(EPOCH FROM (now() - last_heartbeat_at)) * 1000 - 2000)::int AS latency_ms
		FROM rcs.vehicle WHERE deleted_at IS NULL AND status NOT IN ('offline')
		  AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at > now() - interval '30 seconds'`)
	if err == nil {
		threshold := w.ruleThreshold(ctx, "heartbeat_latency", 800)
		for rows.Next() {
			var id, code, mapID string
			var latency int
			if err := rows.Scan(&id, &code, &mapID, &latency); err != nil {
				continue
			}
			if float64(latency) < threshold {
				w.clearLatency(ctx, id)
				continue
			}
			if !w.sustained(ctx, "latency:"+id, 30*time.Second) {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "heartbeat_latency", MapID: mapID, Level: "warn",
				ObjectType: "vehicle", ObjectID: code, Title: "车辆心跳延迟升高",
				Detail: fmt.Sprintf("车辆 %s 心跳延迟约 %dms，超过阈值 %.0fms", code, latency, threshold)})
		}
		rows.Close()
	}

	rows, err = w.Store.PG.Query(ctx, `SELECT id::text, code, map_id::text, COALESCE(battery,0)
		FROM rcs.vehicle WHERE battery < 20 AND status NOT IN ('offline') AND deleted_at IS NULL`)
	if err == nil {
		for rows.Next() {
			var id, code, mapID string
			var battery int
			if err := rows.Scan(&id, &code, &mapID, &battery); err != nil {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "battery_force", MapID: mapID, Level: "warn",
				ObjectType: "vehicle", ObjectID: code, Title: "电量低于强制阈值", Detail: fmt.Sprintf("车辆 %s 电量 %d%%，应尽快回充", code, battery)})
		}
		rows.Close()
	}
	rows, err = w.Store.PG.Query(ctx, `SELECT r.code, r.map_id::text, COALESCE(o.holder_id,''), r.updated_at
		FROM rcs.resource_occupancy o JOIN rcs.resource r ON r.id=o.resource_id
		WHERE o.released_at IS NULL AND o.started_at < now() - interval '10 minutes'`)
	if err == nil {
		for rows.Next() {
			var code, mapID, holder string
			var since time.Time
			if err := rows.Scan(&code, &mapID, &holder, &since); err != nil {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "resource_occupied_long", MapID: mapID, Level: "warn",
				ObjectType: "resource", ObjectID: code, Title: "资源超时占用",
				Detail: fmt.Sprintf("资源 %s 被 %s 占用超过 10 分钟", code, holder)})
		}
		rows.Close()
	}
	rows, err = w.Store.PG.Query(ctx, `SELECT id::text, ext_task_id, map_id::text FROM rcs.task
		WHERE status='failed' AND finished_at > now() - interval '5 minutes'`)
	if err == nil {
		for rows.Next() {
			var id, ext, mapID string
			if err := rows.Scan(&id, &ext, &mapID); err != nil {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "task_failed", MapID: mapID, Level: "error",
				ObjectType: "task", ObjectID: id, TaskID: id, Title: "任务失败", Detail: "任务 " + ext + " 执行失败，请检查车辆与资源状态"})
		}
		rows.Close()
	}

	// 区域容量：在区车辆数达到容量上限并持续规则时长（ARE-002、NET-003）。
	dur := time.Duration(w.ruleDuration(ctx, "area_capacity_full", 15)) * time.Second
	rows, err = w.Store.PG.Query(ctx, `SELECT a.map_id::text, a.area_id, a.capacity,
		(SELECT count(*) FROM rcs.vehicle v WHERE v.map_id=a.map_id AND COALESCE(v.position->>'areaId','')=a.area_id AND v.deleted_at IS NULL)
		FROM rcs.map_area a WHERE a.capacity > 0`)
	if err == nil {
		for rows.Next() {
			var mapID, areaID string
			var capacity, count int
			if err := rows.Scan(&mapID, &areaID, &capacity, &count); err != nil {
				continue
			}
			key := "area:" + mapID + ":" + areaID
			if count < capacity {
				w.clearSustained(key)
				continue
			}
			if !w.sustained(ctx, key, dur) {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "area_capacity_full", MapID: mapID, Level: "warn",
				ObjectType: "area", ObjectID: areaID, Title: "区域容量已满",
				Detail: fmt.Sprintf("区域 %s 在区车辆 %d/%d，已满并暂停新任务准入", areaID, count, capacity)})
		}
		rows.Close()
	}

	// 电梯故障/离线：状态为 fault/offline，或存在挂起乘梯流程（FLR-004、NET-001）。
	rows, err = w.Store.PG.Query(ctx, `SELECT e.id::text, e.code, e.map_id::text, e.state,
		(SELECT count(*) FROM rcs.elevator_trip t WHERE t.elevator_id=e.id AND t.status='suspended')
		FROM rcs.elevator e WHERE e.state IN ('fault','offline') OR EXISTS
		(SELECT 1 FROM rcs.elevator_trip t WHERE t.elevator_id=e.id AND t.status='suspended')`)
	if err == nil {
		for rows.Next() {
			var id, code, mapID, state string
			var suspended int
			if err := rows.Scan(&id, &code, &mapID, &state, &suspended); err != nil {
				continue
			}
			detail := "电梯 " + code + " 状态 " + state
			if suspended > 0 {
				detail += fmt.Sprintf("，存在 %d 个挂起乘梯流程待人工处置", suspended)
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "elevator_fault", MapID: mapID, Level: "critical",
				ObjectType: "elevator", ObjectID: code, Title: "电梯故障", Detail: detail})
		}
		rows.Close()
	}
}

func cfgInt(cfg map[string]any, key string, def int) int {
	if v, ok := cfg[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		}
	}
	return def
}

func (w *Worker) ruleThreshold(ctx context.Context, code string, def float64) float64 {
	var v float64
	if err := w.Store.PG.QueryRow(ctx, `SELECT COALESCE(threshold,$2::numeric) FROM rcs.alarm_rule WHERE code=$1 AND is_enabled`, code, def).Scan(&v); err != nil {
		return def
	}
	if v <= 0 {
		return def
	}
	return v
}

func (w *Worker) ruleDuration(ctx context.Context, code string, def int) int {
	var v int
	if err := w.Store.PG.QueryRow(ctx, `SELECT duration_sec FROM rcs.alarm_rule WHERE code=$1 AND is_enabled`, code).Scan(&v); err != nil || v <= 0 {
		return def
	}
	return v
}

// sustained 记录首次满足条件的时间，达到持续时长后返回 true。
func (w *Worker) sustained(_ context.Context, key string, window time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.firstSeen == nil {
		w.firstSeen = map[string]time.Time{}
	}
	first, ok := w.firstSeen[key]
	if !ok {
		w.firstSeen[key] = time.Now()
		return false
	}
	return time.Since(first) >= window
}

func (w *Worker) clearSustained(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.firstSeen, key)
}

func (w *Worker) clearLatency(ctx context.Context, vehicleID string) {
	w.clearSustained("latency:" + vehicleID)
}
