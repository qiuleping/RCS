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
	list, total, hasMore, next, err := s.Store.ListVehiclesPage(r.Context(), store.VehiclePageFilter{
		MapID:    r.URL.Query().Get("mapId"),
		Statuses: queryList(r, "status"),
		TypeCode: r.URL.Query().Get("type"),
		AreaID:   r.URL.Query().Get("areaId"),
		FloorID:  queryInt(r, "floorId", 0),
		Cursor:   r.URL.Query().Get("cursor"),
		Limit:    queryInt(r, "limit", 0),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.WritePage(w, r, list, httpx.Page{Total: total, TotalExact: true, NextCursor: next, HasMore: hasMore})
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
		Command string         `json:"command"`
		Params  map[string]any `json:"params"`
		Confirm bool           `json:"confirm"`
		Reason  string         `json:"reason"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if !validCommands[req.Command] {
		httpx.Fail(w, r, httpx.BadRequest("不支持的车辆指令: "+req.Command))
		return
	}
	if !req.Confirm {
		httpx.Fail(w, r, httpx.BadRequest("危险操作需 confirm=true"))
		return
	}
	id := r.PathValue("id")
	v, err := s.Store.GetVehicle(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if v.Status == "offline" {
		httpx.Fail(w, r, httpx.Unprocessable("RCS-4001", "车辆离线，指令无法下发"))
		return
	}
	if req.Command == "pause" && v.Status != "work" && v.Status != "transition" {
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", "仅作业中/过渡态车辆可暂停"))
		return
	}
	if req.Command == "cancel_task" && (v.TaskID == nil || *v.TaskID == "") {
		httpx.Fail(w, r, httpx.Conflict("RCS-3002", "车辆当前无运行任务"))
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
			map[string]any{"status": v.Status}, map[string]any{"command": req.Command, "commandId": commandID, "params": req.Params}, req.Reason, clientIP(r), r.UserAgent()); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "vehicle.control", "version": 1,
			"occurredAt": store.NowISO(), "mapId": v.MapID, "shardKey": v.MapID,
			"payload": map[string]any{"commandId": commandID, "vehicleId": id, "vehicleCode": v.Code, "command": req.Command,
				"params": req.Params, "taskId": deref(v.TaskID), "reason": req.Reason, "operator": httpx.Actor(r.Context())}}
		if err := store.InsertOutbox(r.Context(), tx, ev["eventId"].(string), "cmd:vehicle", v.MapID, ev); err != nil {
			return err
		}
		// 三态第一态：issued 同步推送 WS vehicle.command（api-contract 4.2.5 / 6.3）。
		issuedID := "evt-" + fmt.Sprintf("%d-issued", time.Now().UnixNano())
		issued := map[string]any{"eventId": issuedID, "type": "vehicle.command", "version": 1,
			"occurredAt": store.NowISO(), "mapId": v.MapID, "shardKey": v.MapID,
			"payload": map[string]any{"vehicleId": id, "commandId": commandID, "command": req.Command, "state": "issued", "error": ""}}
		return store.InsertOutbox(r.Context(), tx, issuedID, "ev:vehicle", v.MapID, issued)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"commandId": commandID, "state": "issued", "timeoutMs": 5000})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
