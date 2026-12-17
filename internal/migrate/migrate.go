package migrate

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Runner 执行 migrations/*.sql（按文件名排序），用 schema_migrations 去重。
type Runner struct {
	DSN    string
	Dir    string
	Logger *slog.Logger
}

func (r *Runner) Run(ctx context.Context) error {
	adminDSN, appDSN, dbName, err := splitDSN(r.DSN)
	if err != nil {
		return err
	}
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("连接维护库失败: %w", err)
	}
	var exists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)`, dbName).Scan(&exists); err != nil {
		_ = admin.Close(ctx)
		return err
	}
	if !exists {
		if _, err := admin.Exec(ctx, `CREATE DATABASE "`+strings.ReplaceAll(dbName, `"`, `""`)+`"`); err != nil {
			_ = admin.Close(ctx)
			return fmt.Errorf("创建数据库失败: %w", err)
		}
		r.Logger.Info("已创建数据库", "database", dbName)
	}
	_ = admin.Close(ctx)

	conn, err := pgx.Connect(ctx, appDSN)
	if err != nil {
		return fmt.Errorf("连接业务库失败: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.schema_migrations (
		filename text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(r.Dir, "*.sql"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		name := filepath.Base(f)
		var applied bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename=$1)`, name).Scan(&applied); err != nil {
			return err
		}
		if applied {
			r.Logger.Info("跳过已执行迁移", "file", name)
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, string(raw)); err != nil {
			return fmt.Errorf("执行迁移 %s 失败: %w", name, err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO public.schema_migrations (filename) VALUES ($1)`, name); err != nil {
			return err
		}
		r.Logger.Info("迁移已执行", "file", name)
	}
	return nil
}

func splitDSN(dsn string) (adminDSN, appDSN, dbName string, err error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", "", "", err
	}
	dbName = strings.TrimPrefix(u.Path, "/")
	if dbName == "" {
		dbName = "rcs"
	}
	appDSN = dsn
	admin := *u
	admin.Path = "/postgres"
	if admin.Path == "" {
		admin.Path = "/postgres"
	}
	return admin.String(), appDSN, dbName, nil
}
