package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/store"
)

func (s *Server) handleListVehicles(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	list, err := s.Store.ListVehicles(r.Context(), r.URL.Query().Get("mapId"), queryList(r, "status"),
		r.URL.Query().Get("type"), r.URL.Query().Get("areaId"), queryInt(r, "floorId", 0))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleGetVehicle(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	v, err := s.Store.GetVehicle(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, v)
}

var validCommands = map[string]bool{"pause": true, "resume": true, "cancel_task": true,
	"to_standby": true, "to_charge": true, "manual": true, "auto": true}

func (s *Server) handleVehicleControl(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "vehicle.control") {
		return
	}
	var req struct {
		Command   string         `json:"command"`
		Params    map[string]any `json:"params"`
		Confirm   bool           `json:"confirm"`
		Reason    string         `json:"reason"`
		TimeoutMs int            `json:"timeoutMs"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if !validCommands[req.Command] {
		httpx.Fail(w, r, httpx.BadRequest("不支持的车辆指令: "+req.Command))
		return
	}
	id := r.PathValue("id")
	v, err := s.Store.GetVehicle(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if v.Status == "offline" {
		httpx.Fail(w, r, httpx.Conflict("RCS-3006", "车辆离线，指令无法下发"))
		return
	}
	if req.Command == "pause" && v.Status != "work" && v.Status != "transition" {
		httpx.Fail(w, r, httpx.Conflict("RCS-3006", "仅作业中/过渡态车辆可暂停"))
		return
	}
	if req.Command == "cancel_task" && (v.TaskID == nil || *v.TaskID == "") {
		httpx.Fail(w, r, httpx.Conflict("RCS-3006", "车辆当前无运行任务"))
		return
	}
	var commandID string
	err = s.Store.Tx(r.Context(), func(tx pgx.Tx) error {
		commandID, err = s.Store.InsertVehicleCommand(r.Context(), tx, id, deref(v.TaskID), req.Command,
			httpx.Actor(r.Context()), req.Reason, map[string]any{"vehicleCode": v.Code, "params": req.Params})
		if err != nil {
			return err
		}
		if err := store.InsertAudit(r.Context(), tx, httpx.Actor(r.Context()), "vehicle.control", "vehicle", id,
			map[string]any{"status": v.Status}, map[string]any{"command": req.Command, "params": req.Params, "commandId": commandID},
			req.Reason, clientIP(r), r.UserAgent()); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "vehicle.control", "version": 1,
			"occurredAt": store.NowISO(), "mapId": v.MapID, "shardKey": v.MapID,
			"payload": map[string]any{"commandId": commandID, "vehicleId": id, "vehicleCode": v.Code, "command": req.Command,
				"params": req.Params, "taskId": deref(v.TaskID), "reason": req.Reason, "operator": httpx.Actor(r.Context())}}
		return store.InsertOutbox(r.Context(), tx, ev["eventId"].(string), "cmd:vehicle", v.MapID, ev)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	httpx.Write(w, r, map[string]any{"commandId": commandID, "state": "issued", "timeoutMs": timeoutMs, "issuedAt": store.NowISO()})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
