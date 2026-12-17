package vgw

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// 电梯七阶段：call → door_open → enter_done → door_close → arrive → door_open_exit → exit_done。
// v1.0 梯控协议未定义（REQ-INT-001 归 v1.1），VGW 以设备适配器模拟阶段并按同一契约回执，
// 调度核心只依赖阶段事件，后续接入真实梯控时替换本文件的设备侧实现即可。

const elevatorPhaseDelay = 700 * time.Millisecond

type elevatorCmd struct {
	TripID        string `json:"tripId"`
	ElevatorID    string `json:"elevatorId"`
	VehicleID     string `json:"vehicleId"`
	Phase         string `json:"phase"`
	FromFloor     int    `json:"fromFloor"`
	ToFloor       int    `json:"toFloor"`
	StationID     string `json:"stationId"` // 本阶段完成后车辆所在站点（进梯/到层）
	HallStation   string `json:"hallStation"`
	InsideStation string `json:"insideStation"`
}

// handleElevatorCommand 处理调度下发的电梯阶段指令，模拟设备执行并回执阶段事件。
func (g *Gateway) handleElevatorCommand(ctx context.Context, mapID string, payload map[string]any) {
	raw, _ := json.Marshal(payload)
	var cmd elevatorCmd
	if err := json.Unmarshal(raw, &cmd); err != nil || cmd.TripID == "" || cmd.Phase == "" {
		return
	}
	go func() {
		time.Sleep(elevatorPhaseDelay)
		done := context.Background()
		var currentFloor int
		switch cmd.Phase {
		case "call":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='running', door_state='closed',
				direction=CASE WHEN $2>$3 THEN 'up' WHEN $2<$3 THEN 'down' ELSE direction END, updated_at=now()
				WHERE id=$1 AND state NOT IN ('fault','offline','disabled')`, cmd.ElevatorID, cmd.ToFloor, cmd.FromFloor)
		case "door_open":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='door_open', door_state='open', current_floor=$2, updated_at=now() WHERE id=$1`, cmd.ElevatorID, cmd.FromFloor)
			g.moveSimVehicle(mapID, cmd.VehicleID, cmd.InsideStation, cmd.FromFloor)
		case "enter_done":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='door_open', door_state='open', updated_at=now() WHERE id=$1`, cmd.ElevatorID)
		case "door_close":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='running', door_state='closed', updated_at=now() WHERE id=$1`, cmd.ElevatorID)
		case "arrive":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='running', current_floor=$2, direction='idle', updated_at=now() WHERE id=$1`, cmd.ElevatorID, cmd.ToFloor)
			currentFloor = cmd.ToFloor
			g.moveSimVehicle(mapID, cmd.VehicleID, cmd.StationID, cmd.ToFloor)
		case "door_open_exit":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='door_open', door_state='open', current_floor=$2, updated_at=now() WHERE id=$1`, cmd.ElevatorID, cmd.ToFloor)
		case "exit_done":
			_, _ = g.Store.PG.Exec(done, `UPDATE rcs.elevator SET state='idle', door_state='closed', direction='idle', updated_at=now() WHERE id=$1`, cmd.ElevatorID)
			g.moveSimVehicle(mapID, cmd.VehicleID, cmd.StationID, cmd.ToFloor)
			currentFloor = cmd.ToFloor
		}
		_ = g.Store.PG.QueryRow(done, `SELECT COALESCE(current_floor,0) FROM rcs.elevator WHERE id=$1`, cmd.ElevatorID).Scan(&currentFloor)

		ev := map[string]any{"eventId": "evt-" + randomSuffix(), "type": "elevator.phase", "version": 1,
			"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"tripId": cmd.TripID, "elevatorId": cmd.ElevatorID, "vehicleId": cmd.VehicleID,
				"phase": cmd.Phase, "fromFloor": cmd.FromFloor, "toFloor": cmd.ToFloor, "currentFloor": currentFloor}}
		rawEv, _ := json.Marshal(ev)
		_ = g.RDB.XAdd(done, &redis.XAddArgs{Stream: rdb.StreamKey(g.Cfg.Env, "ev:vehicle", mapID), MaxLen: 50000, Approx: true,
			Values: map[string]any{"event": string(rawEv), "type": "elevator.phase"}}).Err()
	}()
}

// moveSimVehicle 模拟车辆在电梯内的位置切换；真实接入模式由车端状态上报驱动，不在此改写。
func (g *Gateway) moveSimVehicle(mapID, vehicleID, stationID string, floor int) {
	if stationID == "" || g.VDA != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	sim := g.maps[mapID]
	if sim == nil || sim.Graph == nil {
		return
	}
	v := sim.Vehicles[vehicleID]
	if v == nil {
		return
	}
	st, ok := sim.Graph.Station(stationID)
	if !ok {
		return
	}
	v.Pos.X, v.Pos.Y, v.Pos.Yaw = st.X, st.Y, st.Yaw
	v.Pos.StationID, v.Pos.FloorID, v.Pos.AreaID = st.StationID, st.FloorID, st.AreaID
	v.Pos.At = timePtr(time.Now())
	v.Target = ""
	// 同步路线游标，避免电梯换层后重复回退
	for i, node := range v.Route {
		if node == stationID {
			v.RouteIdx = i + 1
			if v.RouteIdx < len(v.Route) {
				v.Target = v.Route[v.RouteIdx]
			}
			break
		}
	}
}
