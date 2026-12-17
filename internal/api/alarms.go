package api

import (
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

func (s *Server) handleListAlarms(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	from := queryTime(r, "from")
	list, err := s.Store.ListAlarms(r.Context(), r.URL.Query().Get("mapId"), queryList(r, "level"),
		queryList(r, "status"), r.URL.Query().Get("objectType"), r.URL.Query().Get("keyword"), from)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.WritePage(w, r, list, httpx.Page{Total: len(list), TotalExact: true})
}

func (s *Server) handleGetAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	d, err := s.Store.GetAlarm(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, d)
}

func (s *Server) handleAckAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.ack") {
		return
	}
	a, err := s.Store.AckAlarm(r.Context(), r.PathValue("id"), httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, a)
}

func (s *Server) handleCloseAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.close") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if len([]rune(req.Reason)) < 2 {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1003", "关闭告警必须填写原因"))
		return
	}
	a, err := s.Store.CloseAlarm(r.Context(), r.PathValue("id"), req.Reason, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, a)
}

func (s *Server) handleSuppressAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.close") {
		return
	}
	var req struct {
		Seconds int `json:"seconds"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.Seconds < 60 || req.Seconds > 86400 {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1002", "屏蔽时长需在 60~86400 秒之间"))
		return
	}
	a, err := s.Store.SuppressAlarm(r.Context(), r.PathValue("id"), req.Seconds, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, a)
}

func (s *Server) handleNotifyAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.ack") {
		return
	}
	var req struct {
		Channel string `json:"channel"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.Channel == "" {
		httpx.Fail(w, r, httpx.BadRequest("channel 必填"))
		return
	}
	if err := s.Store.RetryNotify(r.Context(), r.PathValue("id"), req.Channel, httpx.Actor(r.Context())); err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.Store.GetAlarm(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, d.Notify)
}

func (s *Server) handleListAlarmRules(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	list, err := s.Store.ListAlarmRules(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleUpdateAlarmRule(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.rule") {
		return
	}
	var patch map[string]any
	if err := decodeLoose(r, &patch); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	rule, err := s.Store.UpdateAlarmRule(r.Context(), r.PathValue("id"), patch, httpx.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, rule)
}
