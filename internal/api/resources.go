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
		Action  string `json:"action"`
		Floor   int    `json:"floor"`
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "电梯人工介入需 confirm=true"))
		return
	}
	if len([]rune(req.Reason)) < 1 || len([]rune(req.Reason)) > 200 {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "reason 必填且不超过 200 字"))
		return
	}
	e, err := s.Store.GetElevator(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if e.State == "offline" || e.State == "disabled" || e.State == "fault" {
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", "电梯当前状态为 "+e.State+"，无法人工操作"))
		return
	}
	var state, door, direction, phase string
	switch req.Action {
	case "call":
		if req.Floor == 0 {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "call 必须指定 floor"))
			return
		}
		if !containsInt(e.ServedFloors, req.Floor) {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-4001", "楼层不在电梯服务范围内"))
			return
		}
		state, door, phase = "running", "closed", "call"
		if req.Floor > e.CurrentFloor {
			direction = "up"
		} else if req.Floor < e.CurrentFloor {
			direction = "down"
		} else {
			direction = "idle"
		}
	case "confirm_floor":
		if req.Floor == 0 {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "confirm_floor 必须指定 floor"))
			return
		}
		if !containsInt(e.ServedFloors, req.Floor) {
			httpx.Fail(w, r, httpx.Unprocessable("RCS-4001", "楼层不在电梯服务范围内"))
			return
		}
		phase = "call"
	case "release":
		state, door, direction, phase = "idle", "closed", "idle", "exit_done"
	default:
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "action 取值必须为 call/confirm_floor/release"))
		return
	}
	updated, err := s.Store.ManualElevator(r.Context(), e.ID, state, door, direction, phase, req.Floor,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"elevatorId": updated.ID, "action": req.Action, "accepted": true,
		"phase": phaseOfState(updated.State), "state": updated.State, "timeoutMs": 60000})
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func phaseOfState(state string) string {
	switch state {
	case "running":
		return "door_close"
	case "door_open":
		return "door_open"
	case "idle":
		return "exit_done"
	default:
		return "call"
	}
}

func (s *Server) handleListAreas(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	mapID := r.URL.Query().Get("mapId")
	if mapID == "" {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "mapId 必填"))
		return
	}
	list, err := s.Store.ListAreas(r.Context(), mapID)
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
		MapID   string `json:"mapId"`
		State   string `json:"state"`
		Reason  string `json:"reason"`
		Confirm bool   `json:"confirm"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	mapID := firstNonEmpty(req.MapID, r.URL.Query().Get("mapId"))
	if mapID == "" {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "mapId 必填"))
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "区域状态变更为危险操作，需 confirm=true"))
		return
	}
	if len([]rune(req.Reason)) == 0 || len([]rune(req.Reason)) > 200 {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "reason 必填且不超过 200 字"))
		return
	}
	switch req.State {
	case "normal", "locking", "locked", "clearing", "disabled":
	default:
		httpx.Fail(w, r, httpx.Unprocessable("RCS-1001", "state 取值非法"))
		return
	}
	a, err := s.Store.SetAreaState(r.Context(), mapID, r.PathValue("id"), req.State, req.Reason,
		httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"state": a.State, "vehiclesInArea": a.VehiclesInArea, "clearingProgress": a.ClearingProgress})
}
