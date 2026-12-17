package logx

import (
	"log/slog"
	"os"
	"strings"
)

// New 返回结构化 JSON 日志；字段约定 traceId/taskId/vehicleId/shardId（架构 7.9）。
func New(service, level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv})
	return slog.New(h).With("service", service)
}
