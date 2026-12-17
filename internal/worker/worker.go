package worker

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
	"github.com/redis/go-redis/v9"
)

type Worker struct {
	Store  *store.Store
	RDB    *redis.Client
	Cfg    config.Config
	Logger *slog.Logger
	HTTP   *http.Client
}

func New(s *store.Store, r *redis.Client, cfg config.Config, logger *slog.Logger) *Worker {
	return &Worker{Store: s, RDB: r, Cfg: cfg, Logger: logger, HTTP: &http.Client{Timeout: 5 * time.Second}}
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
	if n, err := w.Store.CloseRecoveredOfflineAlarms(ctx); err != nil {
		w.Logger.Warn("恢复在线告警关闭失败", "err", err)
	} else if n > 0 {
		w.Logger.Info("车辆恢复在线，已关闭离线告警", "alarms", n)
	}
	if n, err := w.Store.CompleteAreaClearing(ctx); err != nil {
		w.Logger.Warn("区域清场完成处理失败", "err", err)
	} else if n > 0 {
		w.Logger.Info("区域清场完成，已转 locked", "areas", n)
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

// evaluateAlarms 运行轻量规则：离线、低电量、资源超时占用、任务失败（NET-001）。
func (w *Worker) evaluateAlarms(ctx context.Context) {
	rows, err := w.Store.PG.Query(ctx, `UPDATE rcs.vehicle SET status='offline', updated_at=now()
		WHERE status <> 'offline' AND lifecycle='active' AND last_heartbeat_at IS NOT NULL
		  AND last_heartbeat_at < now() - interval '30 seconds'
		RETURNING id::text, code, map_id::text`)
	if err == nil {
		for rows.Next() {
			var id, code, mapID string
			if err := rows.Scan(&id, &code, &mapID); err != nil {
				continue
			}
			_, _, _ = w.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "device_offline", MapID: mapID, Level: "error",
				ObjectType: "vehicle", ObjectID: code, Title: "车辆离线", Detail: fmt.Sprintf("车辆 %s 心跳超时 30s，已置离线", code)})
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
}
