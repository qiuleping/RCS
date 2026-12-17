package api

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/store"
)

func (s *Server) alarmFilter(r *http.Request) store.AlarmFilter {
	return store.AlarmFilter{
		MapID:      r.URL.Query().Get("mapId"),
		Levels:     queryList(r, "level"),
		Statuses:   queryList(r, "status"),
		ObjectType: r.URL.Query().Get("objectType"),
		ObjectID:   r.URL.Query().Get("objectId"),
		Keyword:    r.URL.Query().Get("keyword"),
		From:       queryTime(r, "from"),
		To:         queryTime(r, "to"),
		Limit:      queryInt(r, "limit", 500),
	}
}

func (s *Server) handleListAlarms(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	list, err := s.Store.ListAlarms(r.Context(), s.alarmFilter(r))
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
	if n := len([]rune(req.Reason)); n < 1 || n > 200 {
		httpx.Fail(w, r, httpx.BadRequest("关闭告警必须填写原因（1..200 字）"))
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
		DurationSec int    `json:"durationSec"`
		Reason      string `json:"reason"`
		Confirm     bool   `json:"confirm"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.BadRequest("危险操作需 confirm=true"))
		return
	}
	if req.DurationSec != 0 && (req.DurationSec < 60 || req.DurationSec > 86400) {
		httpx.Fail(w, r, httpx.BadRequest("durationSec 需在 60~86400 秒之间"))
		return
	}
	if n := len([]rune(req.Reason)); n < 1 || n > 200 {
		httpx.Fail(w, r, httpx.BadRequest("屏蔽原因必填（1..200 字）"))
		return
	}
	a, err := s.Store.SuppressAlarm(r.Context(), r.PathValue("id"), req.DurationSec, req.Reason,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"id": a.ID, "status": a.Status, "suppressedUntil": a.SuppressedUntil})
}

func (s *Server) handleNotifyAlarm(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.ack") {
		return
	}
	var req struct {
		ChannelIDs []string `json:"channelIds"`
		Reason     string   `json:"reason"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	ids, err := s.Store.NotifyAlarm(r.Context(), r.PathValue("id"), req.ChannelIDs,
		defaultReason(req.Reason, "人工补发"), httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, store.ErrNoChannel) {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-4001", "无可用通知渠道"))
			return
		}
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"notifyIds": ids, "state": "pending"})
}

// handleExportAlarms 导出筛选结果：CSV + BOM + 流式写出（裁定 C-13）。
func (s *Server) handleExportAlarms(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "alarm.view") {
		return
	}
	f := s.alarmFilter(r)
	if f.From.IsZero() || f.To.IsZero() {
		httpx.Fail(w, r, httpx.BadRequest("from/to 必填"))
		return
	}
	if f.To.Before(f.From) {
		httpx.Fail(w, r, httpx.BadRequest("to 必须晚于 from"))
		return
	}
	if f.To.Sub(f.From) > 90*24*time.Hour {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-4002", "导出时间范围不得超过 90 天"))
		return
	}
	rows, err := s.Store.PrepareAlarmExport(r.Context(), f, 50000)
	if err != nil {
		if errors.Is(err, store.ErrExportTooLarge) {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-4002", "导出条数超过 50000 行，请缩小筛选范围"))
			return
		}
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="alarms-%s-%s.csv"`,
		f.From.Format("20060102"), f.To.Format("20060102")))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"alarmId", "level", "status", "objectType", "objectId", "title", "firstAt", "lastAt",
		"count", "ackedBy", "ackedAt", "closedBy", "closedAt", "closeReason"})
	werr := rows(func(row store.AlarmExportRow) error {
		return cw.Write([]string{row.ID, row.Level, row.Status, row.ObjectType, row.ObjectID, row.Title,
			row.FirstAt.Format(time.RFC3339), row.LastAt.Format(time.RFC3339), fmt.Sprint(row.Count),
			row.AckedBy, fmtTimePtr(row.AckedAt), row.ClosedBy, fmtTimePtr(row.ClosedAt), row.CloseReason})
	})
	if werr != nil {
		s.Logger.Warn("告警导出中断", "err", werr)
	}
	cw.Flush()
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
