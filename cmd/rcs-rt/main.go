package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/logx"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/pg"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/platform/timex"
	"github.com/qiuleping/RCS/internal/realtime"
	"github.com/qiuleping/RCS/internal/store"
)

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-rt", cfg.LogLevel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	pool, err := pg.Connect(ctx, cfg.PGDSN, 30*time.Second)
	if err != nil {
		logger.Error("连接 PostgreSQL 失败", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	rdbClient, err := rdb.Connect(ctx, cfg.RedisAddr, cfg.RedisPass, cfg.RedisDB)
	if err != nil {
		logger.Error("连接 Redis 失败", "err", err)
		os.Exit(1)
	}
	defer rdbClient.Close()
	st := store.New(pool, rdbClient, cfg.Env)

	hub := realtime.NewHub()
	consumer := &realtime.Consumer{RDB: rdbClient, Env: cfg.Env, Hub: hub, Logger: logger, MaxLen: cfg.StreamMaxLen}
	go consumer.Run(ctx)

	mux := http.NewServeMux()
	mux.Handle("GET /ws/v1", realtime.Handler(hub,
		func(ctx context.Context, mapID string) (*realtime.Snapshot, error) { return realtime.BuildSnapshot(ctx, st, mapID) },
		func(ctx context.Context, ticket string) (string, error) {
			return realtime.ConsumeTicket(ctx, rdbClient, cfg.Env, ticket)
		},
		func(ctx context.Context, mapID, since string) ([]realtime.Event, bool, error) {
			if !realtime.CursorValid(ctx, rdbClient, cfg.Env, mapID, since) {
				return nil, false, nil
			}
			events, err := realtime.ReadSince(ctx, rdbClient, cfg.Env, mapID, since, 500)
			return events, err == nil, err
		}, logger))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "clients": hub.Count()})
	})
	mux.Handle("GET /metrics", metrics.Handler())

	srv := &http.Server{Addr: cfg.RTAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		logger.Info("rcs-rt listening", "addr", cfg.RTAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("rcs-rt 退出", "err", err)
			cancel()
		}
	}()
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = srv.Shutdown(shutdown)
	logger.Info("rcs-rt stopped")
}
