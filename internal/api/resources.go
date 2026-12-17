package api

import (
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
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

func (s *Server) handleManualElevator(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "elevator.manual") {
		return
	}
	var req struct {
		State        string `json:"state"`
		DoorState    string `json:"doorState"`
		Direction    string `json:"direction"`
		Phase        string `json:"phase"`
		CurrentFloor int    `json:"currentFloor"`
		Reason       string `json:"reason"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.State == "" && req.DoorState == "" && req.Direction == "" && req.Phase == "" && req.CurrentFloor == 0 {
		httpx.Fail(w, r, httpx.BadRequest("至少提供一个变更字段"))
		return
	}
	e, err := s.Store.ManualElevator(r.Context(), r.PathValue("id"), req.State, req.DoorState, req.Direction, req.Phase,
		req.CurrentFloor, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, e)
}

func (s *Server) handleListAreas(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListAreas(r.Context(), r.URL.Query().Get("mapId"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleAreaState(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "area.lock") {
		return
	}
	var req struct {
		MapID  string `json:"mapId"`
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	mapID := firstNonEmpty(req.MapID, r.URL.Query().Get("mapId"))
	if mapID == "" {
		httpx.Fail(w, r, httpx.BadRequest("mapId 必填"))
		return
	}
	switch req.State {
	case "normal", "locking", "locked", "clearing", "disabled":
	default:
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1002", "state 取值非法"))
		return
	}
	a, err := s.Store.SetAreaState(r.Context(), mapID, r.PathValue("id"), req.State, req.Reason,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, a)
}
