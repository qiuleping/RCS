package main

import (
	"context"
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
	"github.com/qiuleping/RCS/internal/store"
	"github.com/qiuleping/RCS/internal/worker"
)

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-worker", cfg.LogLevel)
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
	w := worker.New(st, rdbClient, cfg, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"rcs-worker"}`))
	})
	mux.Handle("GET /metrics", metrics.Handler())
	addr := os.Getenv("RCS_WORKER_ADDR")
	if addr == "" {
		addr = ":8085"
	}
	httpSrv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("worker 健康端口退出", "err", err)
		}
	}()
	go func() {
		if err := w.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("异步任务进程退出", "err", err)
			cancel()
		}
	}()
	logger.Info("rcs-worker started", "addr", addr, "interval", cfg.WorkerEvery)
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdown)
	logger.Info("rcs-worker stopped")
}
