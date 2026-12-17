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
	"github.com/qiuleping/RCS/internal/vgw"
)

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-vgw", cfg.LogLevel)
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
	gw := vgw.New(st, rdbClient, cfg, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"rcs-vgw","mode":"` + cfg.VGWMode + `"}`))
	})
	mux.Handle("GET /metrics", metrics.Handler())
	httpSrv := &http.Server{Addr: cfg.VGWAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("vgw 健康端口退出", "err", err)
		}
	}()
	go func() {
		if err := gw.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("车辆网关退出", "err", err)
			cancel()
		}
	}()
	logger.Info("rcs-vgw started", "addr", cfg.VGWAddr, "mode", cfg.VGWMode, "simSpeed", cfg.VGWSimSpeed,
		"mqtt", mask(cfg.MQTTURL))
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdown)
	logger.Info("rcs-vgw stopped")
}

func mask(v string) string {
	if v == "" {
		return "disabled(redis-stream only)"
	}
	return "configured"
}
