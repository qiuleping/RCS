package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
	chargethreshold "github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold"
	dispatchnearest "github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest"
	planhierarchical "github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical"
	trafficdefault "github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/logx"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/pg"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/platform/timex"
	"github.com/qiuleping/RCS/internal/sched"
	"github.com/qiuleping/RCS/internal/store"
)

func main() {
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-sched", cfg.LogLevel)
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

	reg := algo.NewRegistry()
	reg.Register(dispatchnearest.New())
	reg.Register(planhierarchical.New())
	reg.Register(trafficdefault.New())
	reg.Register(chargethreshold.New())
	host := algo.NewHost(reg)
	host.ParamsFn = func(kind algo.Kind) map[string]any {
		return st.PluginParams(context.Background(), string(kind))
	}
	host.OnDecision = func(kind algo.Kind, plugin, taskID, vehicleID string, out any, cost time.Duration, result string) {
		st.InsertPluginDecision(context.Background(), string(kind), plugin, taskID, vehicleID, out, int(cost.Milliseconds()), result)
	}
	host.OnDegrade = func(kind algo.Kind, plugin, reason string, detail map[string]any) {
		logger.Warn("算法插件降级", "kind", kind, "plugin", plugin, "reason", reason)
		st.InsertPluginDegrade(context.Background(), string(kind), plugin, reason, detail)
		metrics.Inc("rcs_algo_degrade_total")
	}

	scheduler := sched.New(st, rdbClient, cfg, logger, host)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"rcs-sched"}`))
	})
	mux.Handle("GET /metrics", metrics.Handler())
	httpSrv := &http.Server{Addr: cfg.SchedHTTP, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("调度健康端口退出", "err", err)
		}
	}()
	go func() {
		if err := scheduler.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Error("调度核心退出", "err", err)
			cancel()
		}
	}()
	logger.Info("rcs-sched started", "shard", cfg.Shard, "cycle", cfg.Cycle, "simulate", cfg.Simulate)
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = httpSrv.Shutdown(shutdown)
	logger.Info("rcs-sched stopped")
}

var _ = slog.Info
