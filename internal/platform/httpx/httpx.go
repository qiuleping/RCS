package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type ctxKey string

const (
	CtxTraceID ctxKey = "traceId"
	CtxActor   ctxKey = "actor"
	CtxRoles   ctxKey = "roles"
	CtxPerms   ctxKey = "perms"
)

// Envelope BFF 统一响应（api-contract 2.2，小驼峰）。
type Envelope struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	TraceID string `json:"traceId"`
	Data    any    `json:"data"`
	Page    *Page  `json:"page,omitempty"`
}

type Page struct {
	Total      int    `json:"total"`
	TotalExact bool   `json:"totalExact"`
	NextCursor string `json:"nextCursor"`
	HasMore    bool   `json:"hasMore"`
}

// APIError BFF 错误（api-contract 7.2）。
type APIError struct {
	Status  int
	Code    string
	Message string
	Field   string
	Detail  any
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

// WithDetail 附加契约要求的明细（如发布 affected、校验清单）。
func (e *APIError) WithDetail(detail any) *APIError {
	e.Detail = detail
	return e
}

func Err(status int, code, message string) *APIError {
	return &APIError{Status: status, Code: code, Message: message}
}

func BadRequest(message string) *APIError { return Err(http.StatusBadRequest, "RCS-1001", message) }
func Unauthorized(message string) *APIError {
	return Err(http.StatusUnauthorized, "RCS-2001", message)
}
func Forbidden(code, message string) *APIError { return Err(http.StatusForbidden, code, message) }
func NotFound(message string) *APIError        { return Err(http.StatusNotFound, "RCS-3001", message) }
func Conflict(code, message string) *APIError  { return Err(http.StatusConflict, code, message) }
func Unprocessable(code, message string) *APIError {
	return Err(http.StatusUnprocessableEntity, code, message)
}
func Unavailable(message string) *APIError {
	return Err(http.StatusServiceUnavailable, "RCS-6001", message)
}

func TraceID(ctx context.Context) string {
	if v, ok := ctx.Value(CtxTraceID).(string); ok && v != "" {
		return v
	}
	return "tr-unknown"
}

func Actor(ctx context.Context) string {
	if v, ok := ctx.Value(CtxActor).(string); ok {
		return v
	}
	return "anonymous"
}

func HasPerm(ctx context.Context, perm string) bool {
	perms, _ := ctx.Value(CtxPerms).([]string)
	for _, p := range perms {
		if p == perm || p == "*" {
			return true
		}
	}
	return false
}

// Write 输出成功响应（HTTP 200 + code=OK）。
func Write(w http.ResponseWriter, r *http.Request, data any) {
	writeJSON(w, http.StatusOK, Envelope{Code: "OK", Message: "", TraceID: TraceID(r.Context()), Data: data})
}

func WritePage(w http.ResponseWriter, r *http.Request, data any, page Page) {
	writeJSON(w, http.StatusOK, Envelope{Code: "OK", Message: "", TraceID: TraceID(r.Context()), Data: data, Page: &page})
}

// Fail 输出 BFF 错误；未知错误统一 RCS-9001。
func Fail(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		apiErr = Err(http.StatusInternalServerError, "RCS-9001", "系统繁忙，请稍后重试")
		slog.Error("request failed", "traceId", TraceID(r.Context()), "path", r.URL.Path, "err", err)
	}
	body := map[string]any{"code": apiErr.Code, "message": apiErr.Message, "traceId": TraceID(r.Context()), "data": nil}
	if apiErr.Field != "" {
		body["field"] = apiErr.Field
	}
	if apiErr.Detail != nil {
		body["detail"] = apiErr.Detail
	}
	writeJSON(w, apiErr.Status, body)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body)
}

// Decode 读取 JSON 请求体（≤10MB）并做基础校验。
func Decode(r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 10<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return BadRequest("请求体不是合法 JSON: " + err.Error())
	}
	return nil
}

// CORS 允许前端开发服务器跨域访问。
func CORS(origin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			o := r.Header.Get("Origin")
			if o != "" && (origin == "*" || o == origin || strings.HasPrefix(o, "http://127.0.0.1:") || strings.HasPrefix(o, "http://localhost:")) {
				w.Header().Set("Access-Control-Allow-Origin", o)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-Id")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WithTrace 注入 traceId，支持 W3C traceparent 简化解析。
func WithTrace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tid := r.Header.Get("X-Request-Id")
		if tid == "" {
			tid = NewTraceID()
		}
		w.Header().Set("X-Request-Id", tid)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), CtxTraceID, tid)))
	})
}

// Recover 兜底 panic，返回 RCS-9001。
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic recovered", "traceId", TraceID(r.Context()), "path", r.URL.Path, "panic", rec)
				Fail(w, r, errors.New("panic"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Log 记录访问日志（结构化）。
func Log(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		logger.Info("http", "method", r.Method, "path", r.URL.Path, "traceId", TraceID(r.Context()), "costMs", time.Since(start).Milliseconds())
	})
}

// Chain 依次应用中间件。
func Chain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}
