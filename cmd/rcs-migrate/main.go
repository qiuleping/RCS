package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/qiuleping/RCS/internal/migrate"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/logx"
	"github.com/qiuleping/RCS/internal/platform/timex"
)

func main() {
	dir := flag.String("dir", "migrations", "迁移目录")
	flag.Parse()
	cfg := config.Load()
	timex.Init("Asia/Shanghai")
	logger := logx.New("rcs-migrate", cfg.LogLevel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := (&migrate.Runner{DSN: cfg.PGDSN, Dir: *dir, Logger: logger}).Run(ctx); err != nil {
		logger.Error("迁移失败", "err", err)
		os.Exit(1)
	}
	logger.Info("迁移完成")
}
