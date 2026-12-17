package extgw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/qiuleping/RCS/internal/domain"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/platform/metrics"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

type Server struct {
	Store  *store.Store
	Cfg    struct{ Env string }
	Logger *slog.Logger

	mu       sync.Mutex
	rate     map[string]*bucket
}

type bucket struct {
	second int64
	count  int
}

func New(s *store.Store, env string, logger *slog.Logger) *Server {
	return &Server{Store: s, Cfg: struct{ Env string }{Env: env}, Logger: logger, rate: map[string]*bucket{}}
}

type extRequest struct {
	ReqID    string          `json:"ReqId"`
	ClientID string          `json:"ClientId"`
	ReqTime  string          `json:"ReqTime"`
	Data     json.RawMessage `json:"Data"`
}

type extResponse struct {
	ReqID     string `json:"ReqId"`
	IsSuccess bool   `json:"IsSuccess"`
	ErrorCode int    `json:"ErrorCode"`
	Message   string `json:"Message"`
	Data      any    `json:"Data"`
}

type extAction struct {
	Type          string         `json:"Type"`
	Station       string         `json:"Station"`
	Layer         int            `json:"Layer"`
	Token         string         `json:"Token"`
	IsSave        bool           `json:"IsSave"`
	StationInfos  map[string]any `json:"StationInfos"`
	CarrierInfos  []any          `json:"CarrierInfos"`
}

type createData struct {
	ID          string      `json:"Id"`
	Priority    string      `json:"Priority"`
	MachineType string      `json:"MachineType"`
	VehicleID   string      `json:"VehicleId"`
	Token       string      `json:"Token"`
	CarrierNo   string      `json:"CarrierNo"`
	Tasks       []extAction `json:"Tasks"`
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ep/rcs/v2.0/task", s.handleCreate)
	mux.HandleFunc("POST /ep/rcs/v2.0/task/cancel", s.handleCancel)
	mux.HandleFunc("POST /ep/rcs/v2.0/task/priority", s.handlePriority)
	mux.HandleFunc("POST /ep/rcs/v2.0/task/status", s.handleStatus)
	mux.HandleFunc("POST /ep/rcs/v2.0/task/clear", s.handleClear)
	mux.HandleFunc("POST /mock/external/task-status", s.handleMockReceiver)
	mux.HandleFunc("POST /mock/external/notify", s.handleMockReceiver)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Store.Health(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	})
	mux.Handle("GET /metrics", metrics.Handler())
	return httpx.Chain(mux, httpx.Recover, httpx.WithTrace,
		func(next http.Handler) http.Handler { return httpx.Log(s.Logger, next) })
}

func (s *Server) reply(w http.ResponseWriter, r *http.Request, reqID string, code int, msg string, data any) {
	body := extResponse{ReqID: reqID, IsSuccess: code == 0, ErrorCode: code, Message: msg, Data: data}
	if data == nil {
		body.Data = map[string]any{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(body)
}

func (s *Server) readReq(w http.ResponseWriter, r *http.Request) (*extRequest, []byte, bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if err != nil {
		s.reply(w, r, "", 1, "请求体读取失败", nil)
		return nil, nil, false
	}
	var req extRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		s.reply(w, r, "", 1, "请求体不是合法 JSON", nil)
		return nil, nil, false
	}
	if req.ReqID == "" || req.ClientID == "" {
		s.reply(w, r, req.ReqID, 1, "ReqId/ClientId 必填", nil)
		return nil, nil, false
	}
	if req.ReqTime != "" {
		if _, err := parseReqTime(req.ReqTime); err != nil {
			s.reply(w, r, req.ReqID, 1, "ReqTime 格式非法", nil)
			return nil, nil, false
		}
	}
	client, err := s.Store.GetExtClient(r.Context(), req.ClientID)
	if err != nil || client.Status != "active" {
		s.reply(w, r, req.ReqID, 6, "鉴权失败：客户端未注册或已禁用", nil)
		return nil, nil, false
	}
	if len(client.IPWhitelist) > 0 && !ipAllowed(client.IPWhitelist, clientIP(r)) {
		s.reply(w, r, req.ReqID, 6, "鉴权失败：来源 IP 不在白名单", nil)
		return nil, nil, false
	}
	if !s.allow(req.ClientID) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		s.reply(w, r, req.ReqID, 8, "限流：超过 100 TPS", nil)
		return nil, nil, false
	}
	// 幂等回放
	key := rdb.Key(s.Cfg.Env, "idem", "req", req.ClientID+":"+req.ReqID)
	if rawResp, err := s.Store.RDB.Get(r.Context(), key).Result(); err == nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(rawResp))
		return nil, nil, false
	}
	return &req, raw, true
}

func (s *Server) cache(reqID, clientID string, code int, msg string, data any) {
	body, _ := json.Marshal(extResponse{ReqID: reqID, IsSuccess: code == 0, ErrorCode: code, Message: msg, Data: data})
	_ = s.Store.RDB.Set(context.Background(), rdb.Key(s.Cfg.Env, "idem", "req", clientID+":"+reqID), string(body), 24*time.Hour).Err()
}

func (s *Server) allow(clientID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	b := s.rate[clientID]
	if b == nil || b.second != now {
		s.rate[clientID] = &bucket{second: now, count: 1}
		return true
	}
	b.count++
	return b.count <= 100
}

func parseReqTime(v string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid")
}

func ipAllowed(list []string, ip string) bool {
	for _, w := range list {
		if w == ip || w == "*" {
			return true
		}
	}
	return false
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	req, raw, ok := s.readReq(w, r)
	if !ok {
		return
	}
	start := time.Now()
	var data createData
	if err := json.Unmarshal(req.Data, &data); err != nil {
		s.reply(w, r, req.ReqID, 1, "Data 结构非法", nil)
		return
	}
	if data.ID == "" || len(data.Tasks) == 0 || len(data.Tasks) > 20 {
		s.reply(w, r, req.ReqID, 1, "Data.Id 必填且 Tasks 数量需为 1..20", nil)
		return
	}
	if !domain.Contains(domain.Priorities, data.Priority) {
		s.reply(w, r, req.ReqID, 1, "Data.Priority 取值非法", nil)
		return
	}
	mapID := ""
	actions := make([]store.CreateAction, 0, len(data.Tasks))
	for _, t := range data.Tasks {
		if t.Type == "" || t.Station == "" {
			s.reply(w, r, req.ReqID, 1, "Task.Type/Station 必填", nil)
			return
		}
		mapped, floor, errMsg := s.resolveStation(r.Context(), req.ClientID, t.Station)
		if errMsg != "" {
			s.reply(w, r, req.ReqID, 5, errMsg, nil)
			return
		}
		if mapID == "" {
			mapID = mapped
		} else if mapID != mapped {
			s.reply(w, r, req.ReqID, 5, "多个点位不在同一地图", nil)
			return
		}
		if t.Layer == 0 {
			t.Layer = floor
		} else if floor > 0 && t.Layer != floor {
			s.reply(w, r, req.ReqID, 1, fmt.Sprintf("Task.Layer=%d 与站点楼层 %d 不一致", t.Layer, floor), nil)
			return
		}
		actions = append(actions, store.CreateAction{Type: t.Type, Station: t.Station, Layer: t.Layer,
			Params: map[string]any{"IsSave": t.IsSave, "StationInfos": t.StationInfos, "CarrierInfos": t.CarrierInfos, "Token": t.Token}})
	}
	if data.MachineType != "" {
		if ok, _ := s.exists(r.Context(), `SELECT 1 FROM rcs.vehicle_type WHERE code=$1 AND is_enabled`, data.MachineType); !ok {
			s.reply(w, r, req.ReqID, 4, "车型不存在或未启用: "+data.MachineType, nil)
			return
		}
	}
	if data.VehicleID != "" {
		v, err := s.Store.GetVehicleByCode(r.Context(), data.VehicleID)
		if err != nil {
			s.reply(w, r, req.ReqID, 4, "指定车辆不存在: "+data.VehicleID, nil)
			return
		}
		if v.Status == "offline" || v.Status == "error" {
			s.reply(w, r, req.ReqID, 4, "指定车辆不可用: "+data.VehicleID, nil)
			return
		}
		if data.Token != "" && v.Token != data.Token {
			s.reply(w, r, req.ReqID, 4, "令牌与车辆不匹配", nil)
			return
		}
	}
	// 站点编码映射回写：create 需要真实 station id
	for i := range actions {
		target, _, _ := s.resolveStation(r.Context(), req.ClientID, actions[i].Station)
		_ = target
	}
	realActions, errMsg := s.mapActions(r.Context(), req.ClientID, data.Tasks)
	if errMsg != "" {
		s.reply(w, r, req.ReqID, 5, errMsg, nil)
		return
	}
	carriers := splitCarriers(data.CarrierNo)
	extPayload := map[string]any{"ReqId": req.ReqID, "ClientId": req.ClientID, "ReqTime": req.ReqTime, "Data": json.RawMessage(req.Data)}
	task, created, err := s.Store.CreateTask(r.Context(), store.CreateTaskInput{ClientID: req.ClientID, ExtTaskID: data.ID,
		MapID: mapID, Priority: data.Priority, MachineType: data.MachineType, VehicleCode: data.VehicleID,
		Token: data.Token, CarrierNos: carriers, Origin: "external", Actions: realActions, ExtPayload: extPayload})
	if err != nil {
		s.reply(w, r, req.ReqID, 1, "任务落库失败: "+err.Error(), nil)
		return
	}
	respData := map[string]any{"Id": task.ExtTaskID, "Status": task.Status, "CreatedAt": store.ISO(task.CreatedAt)}
	s.cache(req.ReqID, req.ClientID, 0, "", respData)
	s.Store.InsertExtMessage(r.Context(), "in", "task.create", req.ClientID, req.ReqID, task.ID, 200,
		int(time.Since(start).Milliseconds()), "success", json.RawMessage(raw), respData, 0)
	_ = created
	s.reply(w, r, req.ReqID, 0, "", respData)
}

func (s *Server) mapActions(ctx context.Context, clientID string, tasks []extAction) ([]store.CreateAction, string) {
	out := make([]store.CreateAction, 0, len(tasks))
	for _, t := range tasks {
		mapID, floor, errMsg := s.resolveStation(ctx, clientID, t.Station)
		if errMsg != "" {
			return nil, errMsg
		}
		real, errMsg := s.realStation(ctx, mapID, t.Station)
		if errMsg != "" {
			return nil, errMsg
		}
		layer := t.Layer
		if layer == 0 {
			layer = floor
		}
		out = append(out, store.CreateAction{Type: t.Type, Station: real, Layer: layer,
			Params: map[string]any{"IsSave": t.IsSave, "StationInfos": t.StationInfos, "CarrierInfos": t.CarrierInfos, "Token": t.Token, "ExtStation": t.Station}})
	}
	return out, ""
}

// resolveStation 返回地图与楼层；优先使用显式映射，其次按站点/库位编码（同名取 map code 排序最小者）。
func (s *Server) resolveStation(ctx context.Context, clientID, code string) (string, int, string) {
	var mapID, targetType, targetID string
	err := s.Store.PG.QueryRow(ctx, `SELECT map_id::text, target_type, target_id FROM rcs.map_point_mapping
		WHERE ext_code=$1 AND (client_id=$2 OR client_id='') ORDER BY (client_id=$2) DESC LIMIT 1`, code, clientID).
		Scan(&mapID, &targetType, &targetID)
	if err == nil {
		var floor int
		if targetType == "location" {
			_ = s.Store.PG.QueryRow(ctx, `SELECT COALESCE(floor_id,0) FROM rcs.map_location WHERE map_id=$1 AND location_id=$2`, mapID, targetID).Scan(&floor)
		} else {
			_ = s.Store.PG.QueryRow(ctx, `SELECT floor_id FROM rcs.map_station WHERE map_id=$1 AND station_id=$2`, mapID, targetID).Scan(&floor)
		}
		return mapID, floor, ""
	}
	err = s.Store.PG.QueryRow(ctx, `SELECT s.map_id::text, s.floor_id FROM rcs.map_station s JOIN rcs.map m ON m.id=s.map_id
		WHERE s.station_id=$1 ORDER BY m.code LIMIT 1`, code).Scan(&mapID, new(int))
	if err == nil {
		var floor int
		_ = s.Store.PG.QueryRow(ctx, `SELECT floor_id FROM rcs.map_station WHERE map_id=$1 AND station_id=$2`, mapID, code).Scan(&floor)
		return mapID, floor, ""
	}
	err = s.Store.PG.QueryRow(ctx, `SELECT l.map_id::text, COALESCE(l.floor_id,0) FROM rcs.map_location l JOIN rcs.map m ON m.id=l.map_id
		WHERE l.location_id=$1 ORDER BY m.code LIMIT 1`, code).Scan(&mapID, new(int))
	if err == nil {
		var floor int
		_ = s.Store.PG.QueryRow(ctx, `SELECT COALESCE(floor_id,0) FROM rcs.map_location WHERE map_id=$1 AND location_id=$2`, mapID, code).Scan(&floor)
		return mapID, floor, ""
	}
	return "", 0, "点位编码未映射: " + code
}

func (s *Server) realStation(ctx context.Context, mapID, code string) (string, string) {
	var stationID string
	_ = s.Store.PG.QueryRow(ctx, `SELECT target_id FROM rcs.map_point_mapping WHERE map_id=$1 AND ext_code=$2 LIMIT 1`, mapID, code).Scan(&stationID)
	if stationID != "" {
		var locStation string
		_ = s.Store.PG.QueryRow(ctx, `SELECT station_id FROM rcs.map_location WHERE map_id=$1 AND location_id=$2`, mapID, stationID).Scan(&locStation)
		if locStation != "" {
			return locStation, ""
		}
		return stationID, ""
	}
	if ok, _ := s.exists(ctx, `SELECT 1 FROM rcs.map_station WHERE map_id=$1 AND station_id=$2`, mapID, code); ok {
		return code, ""
	}
	if ok, _ := s.exists(ctx, `SELECT 1 FROM rcs.map_location WHERE map_id=$1 AND location_id=$2`, mapID, code); ok {
		var st string
		_ = s.Store.PG.QueryRow(ctx, `SELECT station_id FROM rcs.map_location WHERE map_id=$1 AND location_id=$2`, mapID, code).Scan(&st)
		return st, ""
	}
	return "", "点位编码未映射: " + code
}

func (s *Server) exists(ctx context.Context, sql string, args ...any) (bool, error) {
	var n int
	err := s.Store.PG.QueryRow(ctx, sql, args...).Scan(&n)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return false, nil
		}
		return false, err
	}
	return n == 1, nil
}

func splitCarriers(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	req, _, ok := s.readReq(w, r)
	if !ok {
		return
	}
	var data struct{ ID string `json:"Id"` }
	_ = json.Unmarshal(req.Data, &data)
	task, err := s.Store.GetTaskByExt(r.Context(), req.ClientID, data.ID)
	if err != nil {
		s.reply(w, r, req.ReqID, 2, "任务不存在", nil)
		return
	}
	switch task.Status {
	case domain.TaskCancel:
		s.reply(w, r, req.ReqID, 0, "", map[string]any{"Id": task.ExtTaskID, "Status": task.Status})
		return
	case domain.TaskWait:
	default:
		s.reply(w, r, req.ReqID, 3, "任务当前状态为 "+task.Status+"，不可取消", nil)
		return
	}
	updated, err := s.Store.TransitionTask(r.Context(), store.TransitionInput{TaskID: task.ID, From: task.Status, To: domain.TaskCancel,
		Source: "external", Operator: req.ClientID, Reason: "外部取消"})
	if err != nil {
		s.reply(w, r, req.ReqID, 3, err.Error(), nil)
		return
	}
	s.reply(w, r, req.ReqID, 0, "", map[string]any{"Id": updated.ExtTaskID, "Status": updated.Status})
}

func (s *Server) handlePriority(w http.ResponseWriter, r *http.Request) {
	req, _, ok := s.readReq(w, r)
	if !ok {
		return
	}
	var data struct {
		ID       string `json:"Id"`
		Priority string `json:"Priority"`
	}
	_ = json.Unmarshal(req.Data, &data)
	if !domain.Contains(domain.Priorities, data.Priority) {
		s.reply(w, r, req.ReqID, 1, "Priority 取值非法", nil)
		return
	}
	task, err := s.Store.GetTaskByExt(r.Context(), req.ClientID, data.ID)
	if err != nil {
		s.reply(w, r, req.ReqID, 2, "任务不存在", nil)
		return
	}
	if task.Status != domain.TaskWait {
		s.reply(w, r, req.ReqID, 3, "仅 wait 状态可调整优先级", nil)
		return
	}
	updated, err := s.Store.SetTaskPriority(r.Context(), task.ID, data.Priority, req.ClientID, "外部调整优先级")
	if err != nil {
		s.reply(w, r, req.ReqID, 3, err.Error(), nil)
		return
	}
	s.reply(w, r, req.ReqID, 0, "", map[string]any{"Id": updated.ExtTaskID, "Priority": updated.Priority, "Status": updated.Status})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	req, _, ok := s.readReq(w, r)
	if !ok {
		return
	}
	var data struct{ ID string `json:"Id"` }
	_ = json.Unmarshal(req.Data, &data)
	task, err := s.Store.GetTaskByExt(r.Context(), req.ClientID, data.ID)
	if err != nil {
		s.reply(w, r, req.ReqID, 2, "任务不存在", nil)
		return
	}
	opTime := task.CreatedAt
	if task.FinishedAt != nil {
		opTime = *task.FinishedAt
	} else if task.StartedAt != nil {
		opTime = *task.StartedAt
	} else if task.DispatchedAt != nil {
		opTime = *task.DispatchedAt
	}
	s.reply(w, r, req.ReqID, 0, "", map[string]any{"Id": task.ExtTaskID, "Status": task.Status,
		"VehicleId": task.VehicleCode, "Station": task.CurrentStation, "Layer": task.CurrentLayer, "OpTime": store.ISO(opTime)})
}

func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	req, _, ok := s.readReq(w, r)
	if !ok {
		return
	}
	s.reply(w, r, req.ReqID, 3, "v1.0 不提供该接口", nil)
}

// handleMockReceiver 模拟外部系统接收 RCS 状态反馈/通知（本地联调）。
func (s *Server) handleMockReceiver(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReqID string `json:"ReqId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	if req.ReqID == "" {
		req.ReqID = "mock"
	}
	s.Logger.Info("mock external received", "path", r.URL.Path, "reqId", req.ReqID)
	s.reply(w, r, req.ReqID, 0, "", nil)
}
