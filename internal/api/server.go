package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/auth"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/realtime"
	"github.com/qiuleping/RCS/internal/store"
)

type Server struct {
	Store   *store.Store
	Cfg     config.Config
	Logger  *slog.Logger
	Hub     *realtime.Hub
	Version string
}

func New(s *store.Store, cfg config.Config, logger *slog.Logger, hub *realtime.Hub, version string) *Server {
	return &Server{Store: s, Cfg: cfg, Logger: logger, Hub: hub, Version: version}
}

func (s *Server) Handler() http.Handler {
	root := http.NewServeMux()

	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.Write(w, r, map[string]any{"status": "ok", "version": s.Version, "time": store.NowISO()})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.Store.Health(ctx); err != nil {
			httpx.Fail(w, r, httpx.Unavailable("依赖未就绪: "+err.Error()))
			return
		}
		httpx.Write(w, r, map[string]any{"status": "ready"})
	})
	root.Handle("GET /metrics", metrics.Handler())

	// 登录/刷新不经过 JWT 中间件
	root.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	root.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)

	protected := http.NewServeMux()
	protected.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	protected.HandleFunc("GET /api/v1/auth/profile", s.handleProfile)

	protected.HandleFunc("GET /api/v1/overview", s.handleOverview)
	protected.HandleFunc("GET /api/v1/dict/enums", s.handleDict)

	protected.HandleFunc("GET /api/v1/maps", s.handleListMaps)
	protected.HandleFunc("GET /api/v1/maps/{id}/graph", s.handleGetGraph)
	protected.HandleFunc("PUT /api/v1/maps/{id}/graph", s.handleSaveGraph)
	protected.HandleFunc("POST /api/v1/maps/{id}/validate", s.handleValidateMap)
	protected.HandleFunc("POST /api/v1/maps/{id}/publish", s.handlePublishMap)
	protected.HandleFunc("POST /api/v1/maps/{id}/rollback", s.handleRollbackMap)
	protected.HandleFunc("GET /api/v1/maps/{id}/versions", s.handleVersions)
	protected.HandleFunc("GET /api/v1/maps/{id}/stats", s.handleMapStats)

	protected.HandleFunc("GET /api/v1/vehicles", s.handleListVehicles)
	protected.HandleFunc("GET /api/v1/vehicles/{id}", s.handleGetVehicle)
	protected.HandleFunc("GET /api/v1/vehicles/{id}/state-mapping", s.handleVehicleStateMapping)
	protected.HandleFunc("POST /api/v1/vehicles/{id}/control", s.handleVehicleControl)
	protected.HandleFunc("GET /api/v1/vehicle-types", s.handleListVehicleTypes)
	protected.HandleFunc("PUT /api/v1/vehicle-types/{id}", s.handleUpdateVehicleType)
	protected.HandleFunc("GET /api/v1/locations", s.handleListLocations)

	protected.HandleFunc("GET /api/v1/config", s.handleGetConfig)
	protected.HandleFunc("PUT /api/v1/config", s.handlePutConfig)
	protected.HandleFunc("GET /api/v1/config/changes", s.handleConfigChanges)

	protected.HandleFunc("GET /api/v1/tasks", s.handleListTasks)
	protected.HandleFunc("GET /api/v1/tasks/export", s.handleExportTasks)
	protected.HandleFunc("GET /api/v1/tasks/{id}", s.handleGetTask)
	protected.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.handleCancelTask)
	protected.HandleFunc("POST /api/v1/tasks/{id}/priority", s.handleTaskPriority)
	protected.HandleFunc("POST /api/v1/tasks/{id}/manual-finish", s.handleManualFinish)

	protected.HandleFunc("GET /api/v1/alarms", s.handleListAlarms)
	protected.HandleFunc("GET /api/v1/alarms/export", s.handleExportAlarms)
	protected.HandleFunc("GET /api/v1/alarms/{id}", s.handleGetAlarm)
	protected.HandleFunc("POST /api/v1/alarms/{id}/ack", s.handleAckAlarm)
	protected.HandleFunc("POST /api/v1/alarms/{id}/close", s.handleCloseAlarm)
	protected.HandleFunc("POST /api/v1/alarms/{id}/suppress", s.handleSuppressAlarm)
	protected.HandleFunc("POST /api/v1/alarms/{id}/notify", s.handleNotifyAlarm)
	protected.HandleFunc("GET /api/v1/alarm-rules", s.handleListAlarmRules)
	protected.HandleFunc("POST /api/v1/alarm-rules", s.handleCreateAlarmRule)
	protected.HandleFunc("PATCH /api/v1/alarm-rules/{id}", s.handleUpdateAlarmRule)

	protected.HandleFunc("GET /api/v1/resources", s.handleListResources)
	protected.HandleFunc("GET /api/v1/resources/{id}", s.handleGetResource)
	protected.HandleFunc("POST /api/v1/resources/{id}/release", s.handleReleaseResource)
	protected.HandleFunc("POST /api/v1/resources/{id}/disable", s.handleDisableResource)
	protected.HandleFunc("POST /api/v1/resources/{id}/reset", s.handleResetResource)

	protected.HandleFunc("GET /api/v1/elevators", s.handleListElevators)
	protected.HandleFunc("GET /api/v1/elevators/{id}", s.handleGetElevator)
	protected.HandleFunc("GET /api/v1/elevators/{id}/trips", s.handleElevatorTrips)
	protected.HandleFunc("POST /api/v1/elevators/{id}/manual", s.handleManualElevator)

	protected.HandleFunc("GET /api/v1/areas", s.handleListAreas)
	protected.HandleFunc("PATCH /api/v1/areas/{id}", s.handleUpdateArea)
	protected.HandleFunc("GET /api/v1/areas/{id}/vehicles", s.handleAreaVehicles)
	protected.HandleFunc("POST /api/v1/areas/{id}/state", s.handleAreaState)

	protected.HandleFunc("GET /api/v1/realtime/ticket", s.handleTicket)
	protected.HandleFunc("GET /api/v1/realtime/snapshot", s.handleSnapshot)

	root.Handle("/api/v1/", auth.Middleware(s.Cfg.JWTSecret)(protected))

	ws := realtime.Handler(s.Hub,
		func(ctx context.Context, mapID string) (*realtime.Snapshot, error) {
			return realtime.BuildSnapshot(ctx, s.Store, mapID)
		},
		func(ctx context.Context, ticket string) (string, error) {
			return realtime.ConsumeTicket(ctx, s.Store.RDB, s.Cfg.Env, ticket)
		},
		func(ctx context.Context, mapID, since string) ([]realtime.Event, bool, error) {
			if !realtime.CursorValid(ctx, s.Store.RDB, s.Cfg.Env, mapID, since) {
				return nil, false, nil
			}
			events, err := realtime.ReadSince(ctx, s.Store.RDB, s.Cfg.Env, mapID, since, 500)
			return events, err == nil, err
		}, s.Logger)
	root.Handle("GET /ws/v1", ws)

	return httpx.Chain(root, httpx.Recover, httpx.WithTrace, httpx.CORS(s.Cfg.CORSOrigin),
		func(next http.Handler) http.Handler { return httpx.Log(s.Logger, next) })
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.Fail(w, r, httpx.NotFound("对象不存在"))
	case errors.Is(err, store.ErrConflict):
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", strings.TrimPrefix(err.Error(), "conflict: ")))
	case err != nil && strings.Contains(err.Error(), "不允许的状态流转"),
		err != nil && strings.Contains(err.Error(), "已处于终态"):
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", err.Error()))
	default:
		httpx.Fail(w, r, err)
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	return host
}

func (s *Server) audit(r *http.Request, action, objectType, objectID string, before, after any, reason string) {
	_ = store.InsertAudit(r.Context(), s.Store.PG, httpx.Actor(r.Context()), action, objectType, objectID, before, after, reason, clientIP(r), r.UserAgent())
}

func (s *Server) require(w http.ResponseWriter, r *http.Request, perm string) bool {
	if httpx.HasPerm(r.Context(), perm) {
		return true
	}
	httpx.Fail(w, r, httpx.Forbidden("RCS-2003", "缺少权限: "+perm))
	return false
}
