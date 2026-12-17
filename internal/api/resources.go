package api

import (
	"errors"
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/store"
)

func (s *Server) handleListResources(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListResources(r.Context(), r.URL.Query().Get("mapId"), r.URL.Query().Get("type"), r.URL.Query().Get("state"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleGetResource(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	res, err := s.Store.GetResource(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleReleaseResource(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "resource.release") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.Decode(r, &req)
	res, err := s.Store.ReleaseResource(r.Context(), r.PathValue("id"), req.Reason, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleDisableResource(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "resource.release") {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.Decode(r, &req)
	res, err := s.Store.SetResourceState(r.Context(), r.PathValue("id"), "disabled", httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleResetResource(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "resource.release") {
		return
	}
	res, err := s.Store.SetResourceState(r.Context(), r.PathValue("id"), "idle", httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleListElevators(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListElevators(r.Context(), r.URL.Query().Get("mapId"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleGetElevator(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	e, err := s.Store.GetElevator(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, e)
}

// handleManualElevator 手动呼梯/放行/确认楼层，按 action 语义（裁定 C-05）。
func (s *Server) handleManualElevator(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "elevator.manual") {
		return
	}
	var req struct {
		Action  string `json:"action"`
		Floor   int    `json:"floor"`
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	switch req.Action {
	case "call", "confirm_floor", "release":
	default:
		httpx.Fail(w, r, httpx.BadRequest("action 取值须为 call/confirm_floor/release"))
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.BadRequest("危险操作需 confirm=true"))
		return
	}
	if n := len([]rune(req.Reason)); n < 1 || n > 200 {
		httpx.Fail(w, r, httpx.BadRequest("reason 必填（1..200 字）"))
		return
	}
	if (req.Action == "call" || req.Action == "confirm_floor") && req.Floor <= 0 {
		httpx.Fail(w, r, httpx.BadRequest("call/confirm_floor 必须提供 floor"))
		return
	}
	e, err := s.Store.ManualElevator(r.Context(), r.PathValue("id"), req.Action, req.Floor, req.Reason,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrElevatorUnavailable):
			httpx.Fail(w, r, httpx.Conflict("RCS-3002", err.Error()))
		case errors.Is(err, store.ErrFloorNotServed):
			httpx.Fail(w, r, httpx.Unprocessable("RCS-4001", err.Error()))
		default:
			s.fail(w, r, err)
		}
		return
	}
	phase := map[string]string{"call": "call", "confirm_floor": "arrive", "release": "exit_done"}[req.Action]
	httpx.Write(w, r, map[string]any{"elevatorId": e.ID, "action": req.Action, "accepted": true,
		"phase": phase, "state": e.State, "timeoutMs": 60000})
}

func (s *Server) handleListAreas(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	mapID := r.URL.Query().Get("mapId")
	if mapID == "" {
		httpx.Fail(w, r, httpx.BadRequest("mapId 必填"))
		return
	}
	list, err := s.Store.ListAreas(r.Context(), mapID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleAreaVehicles(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	mapID := r.URL.Query().Get("mapId")
	if mapID == "" {
		httpx.Fail(w, r, httpx.BadRequest("mapId 必填"))
		return
	}
	res, err := s.Store.AreaVehicles(r.Context(), mapID, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

// handleAreaState 区域封锁/清场/恢复：mapId 必填 + confirm=true（裁定 C-06）。
func (s *Server) handleAreaState(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "area.lock") {
		return
	}
	var req struct {
		MapID   string `json:"mapId"`
		State   string `json:"state"`
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.MapID == "" {
		httpx.Fail(w, r, httpx.BadRequest("mapId 必填"))
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.BadRequest("危险操作需 confirm=true"))
		return
	}
	if n := len([]rune(req.Reason)); n < 1 || n > 200 {
		httpx.Fail(w, r, httpx.BadRequest("reason 必填（1..200 字）"))
		return
	}
	switch req.State {
	case "normal", "locking", "locked", "clearing", "disabled":
	default:
		httpx.Fail(w, r, httpx.BadRequest("state 取值非法"))
		return
	}
	a, err := s.Store.SetAreaState(r.Context(), req.MapID, r.PathValue("id"), req.State, req.Reason,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"state": a.State, "vehiclesInArea": a.VehiclesInArea, "clearingProgress": a.ClearingProgress})
}
