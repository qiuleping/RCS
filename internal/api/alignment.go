package api

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/store"
)

// handleExportAlarms 告警导出（C-13）：CSV 流式写出，≤90 天、≤50000 行。
func (s *Server) handleExportAlarms(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	from := queryTime(r, "from")
	to := queryTime(r, "to")
	if from.IsZero() || to.IsZero() || to.Before(from) {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-4002", "导出必须提供有效的 from/to 时间范围"))
		return
	}
	if to.Sub(from) > 90*24*time.Hour {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-4002", "导出时间范围不得超过 90 天"))
		return
	}
	limit := 50000
	list, err := s.Store.ExportAlarms(r.Context(), r.URL.Query().Get("mapId"), from, to,
		queryList(r, "level"), queryList(r, "status"), limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(list) >= limit {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-4002", "导出结果超过 50000 行，请缩小筛选范围"))
		return
	}
	name := fmt.Sprintf("alarms-%s-%s.csv", from.Format("20060102"), to.Format("20060102"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{"alarmId", "level", "status", "objectType", "objectId", "title", "firstAt", "lastAt", "count",
		"ackedBy", "ackedAt", "closedBy", "closedAt", "closeReason"})
	for _, a := range list {
		_ = cw.Write([]string{a.ID, a.Level, a.Status, a.ObjectType, a.ObjectID, a.Title, a.FirstAt.Format(time.RFC3339),
			a.LastAt.Format(time.RFC3339), fmt.Sprintf("%d", a.Count), a.AckedBy, timeOrEmpty(a.AckedAt), a.ClosedBy,
			timeOrEmpty(a.ClosedAt), a.CloseReason})
	}
}

func timeOrEmpty(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339)
}

func (s *Server) handleCreateAlarmRule(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.rule") {
		return
	}
	var body map[string]any
	if err := decodeLoose(r, &body); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	rule, err := s.Store.CreateAlarmRule(r.Context(), body, httpx.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, rule)
}

func (s *Server) handleListVehicleTypes(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListVehicleTypeDetails(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleUpdateVehicleType(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "vehicle.control") {
		return
	}
	var patch map[string]any
	if err := decodeLoose(r, &patch); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	t, err := s.Store.UpdateVehicleType(r.Context(), r.PathValue("id"), patch, httpx.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, t)
}

func (s *Server) handleListLocations(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListLocations(r.Context(), r.URL.Query().Get("mapId"), r.URL.Query().Get("status"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleElevatorTrips(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListElevatorTrips(r.Context(), r.PathValue("id"), r.URL.Query().Get("status"), queryInt(r, "limit", 50))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

// handleAreaVehicles 区域车辆与清场进度（ARE-004）；mapId 必填（C-06）。
func (s *Server) handleAreaVehicles(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	mapID := r.URL.Query().Get("mapId")
	if mapID == "" {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "mapId 必填"))
		return
	}
	_, summary, err := s.Store.ListAreaVehicles(r.Context(), mapID, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, summary)
}

// handleUpdateArea 修改区域容量/名称（ARE-002）。
func (s *Server) handleUpdateArea(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "area.lock") {
		return
	}
	var req struct {
		MapID    string `json:"mapId"`
		Name     string `json:"name"`
		Capacity *int   `json:"capacity"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	mapID := firstNonEmpty(req.MapID, r.URL.Query().Get("mapId"))
	if mapID == "" {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "mapId 必填"))
		return
	}
	a, err := s.Store.UpdateArea(r.Context(), mapID, r.PathValue("id"), req.Capacity, req.Name, httpx.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, a)
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListConfig(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

type configUpdateItem struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

// handlePutConfig 配置更新（SYS-006）：items 批量写入，返回 applied/effectiveAt。
func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "config.edit") {
		return
	}
	var req struct {
		Scope string             `json:"scope"`
		Items []configUpdateItem `json:"items"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	scope := firstNonEmpty(req.Scope, "global")
	if len(req.Items) == 0 {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-7001", "items 不能为空"))
		return
	}
	var effectiveAt time.Time
	applied := 0
	for _, item := range req.Items {
		if strings.TrimSpace(item.Key) == "" {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-7001", "配置 key 不能为空"))
			return
		}
		_, at, err := s.Store.UpdateConfig(r.Context(), scope, item.Key, item.Value, httpx.Actor(r.Context()))
		if err != nil {
			if isNotFound(err) {
				httpx.Fail(w, r, httpx.Unprocessable("RCS-7001", "配置项不存在: "+item.Key))
			} else {
				httpx.Fail(w, r, httpx.Unprocessable("RCS-7001", err.Error()))
			}
			return
		}
		effectiveAt = at
		applied++
	}
	httpx.Write(w, r, map[string]any{"applied": applied, "effectiveAt": effectiveAt.Format(time.RFC3339)})
}

func (s *Server) handleConfigChanges(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ConfigChanges(r.Context(), queryInt(r, "limit", 100))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleVehicleStateMapping(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	m, err := s.Store.GetVehicleStateMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, m)
}

func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }
