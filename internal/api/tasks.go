package api

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"time"

	"github.com/qiuleping/RCS/internal/domain"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/store"
)

func (s *Server) taskFilter(r *http.Request) store.TaskFilter {
	f := store.TaskFilter{
		MapID:    r.URL.Query().Get("mapId"),
		Status:   queryList(r, "status"),
		Priority: queryList(r, "priority"),
		ClientID: r.URL.Query().Get("clientId"),
		Vehicle:  firstNonEmpty(r.URL.Query().Get("vehicleId"), r.URL.Query().Get("vehicleCode")),
		AreaID:   r.URL.Query().Get("areaId"),
		SceneID:  r.URL.Query().Get("sceneId"),
		Keyword:  r.URL.Query().Get("keyword"),
		From:     queryTime(r, "from"),
		To:       queryTime(r, "to"),
		Cursor:   r.URL.Query().Get("cursor"),
		Limit:    queryInt(r, "limit", 50),
	}
	if f.From.IsZero() && f.To.IsZero() {
		f.From = time.Now().AddDate(0, 0, -7)
	}
	return f
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.view") {
		return
	}
	items, total, hasMore, next, err := s.Store.ListTasks(r.Context(), s.taskFilter(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.WritePage(w, r, items, httpx.Page{Total: total, TotalExact: false, NextCursor: next, HasMore: hasMore})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.view") {
		return
	}
	d, err := s.Store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, d)
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.cancel") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.Decode(r, &req)
	task, err := s.Store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !domain.CanCancel(task.Status) {
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", fmt.Sprintf("任务当前状态为 %s，仅 wait 状态可取消", task.Status)))
		return
	}
	reason := defaultReason(req.Reason, "运营在任务中心取消")
	updated, err := s.Store.TransitionTask(r.Context(), store.TransitionInput{TaskID: task.ID, From: task.Status, To: domain.TaskCancel,
		Source: "manual", Operator: httpx.Actor(r.Context()), Reason: reason})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "task.cancel", "task", task.ID, map[string]any{"status": task.Status}, map[string]any{"status": updated.Status}, reason)
	httpx.Write(w, r, updated)
}

func (s *Server) handleTaskPriority(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.priority") {
		return
	}
	var req struct {
		Priority string `json:"priority"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if !domain.Contains(domain.Priorities, req.Priority) {
		httpx.Fail(w, r, httpx.BadRequest("priority 取值非法"))
		return
	}
	task, err := s.Store.SetTaskPriority(r.Context(), r.PathValue("id"), req.Priority, httpx.Actor(r.Context()), "调整优先级为 "+req.Priority)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "task.priority", "task", task.ID, nil, map[string]any{"priority": req.Priority}, "")
	httpx.Write(w, r, task)
}

func (s *Server) handleManualFinish(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.manual_finish") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if len([]rune(req.Reason)) < 1 || len([]rune(req.Reason)) > 200 {
		httpx.Fail(w, r, httpx.BadRequest("人工完成必须填写原因（1..200 字）"))
		return
	}
	task, err := s.Store.GetTask(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !domain.CanManualFinish(task.Status) {
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", fmt.Sprintf("任务当前状态为 %s，不可人工强制完成", task.Status)))
		return
	}
	updated, err := s.Store.TransitionTask(r.Context(), store.TransitionInput{TaskID: task.ID, From: task.Status,
		To: domain.TaskFinishedManual, Source: "manual", Operator: httpx.Actor(r.Context()), Reason: req.Reason})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "task.manual_finish", "task", task.ID, map[string]any{"status": task.Status}, map[string]any{"status": updated.Status}, req.Reason)
	httpx.Write(w, r, updated)
}

// handleExportTasks 同步导出（v1.0 上限 2000 行；大数据量导出在 v1.1 走异步作业）。
func (s *Server) handleExportTasks(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "task.view") {
		return
	}
	f := s.taskFilter(r)
	f.Cursor = ""
	var items []store.TaskListItem
	for len(items) < 2000 {
		f.Limit = 200
		page, _, hasMore, next, err := s.Store.ListTasks(r.Context(), f)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		items = append(items, page...)
		if !hasMore || next == "" {
			break
		}
		f.Cursor = next
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rcs-tasks.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"taskId", "extTaskId", "clientId", "status", "priority", "vehicleId", "vehicleCode",
		"mapId", "type", "currentStation", "createdAt", "dispatchedAt", "finishedAt"})
	for _, t := range items {
		_ = cw.Write([]string{t.ID, t.ExtTaskID, t.ClientID, t.Status, t.Priority, deref(t.VehicleID), deref(t.VehicleCode),
			t.MapID, t.Type, t.CurrentStation, t.CreatedAt.Format(time.RFC3339), fmtTimePtr(t.DispatchedAt), fmtTimePtr(t.FinishedAt)})
	}
	cw.Flush()
}

func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339)
}

func defaultReason(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
