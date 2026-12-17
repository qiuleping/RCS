package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Resource struct {
	ID        string         `json:"id"`
	MapID     string         `json:"mapId"`
	Type      string         `json:"type"`
	Code      string         `json:"code"`
	FloorID   int            `json:"floorId"`
	AreaID    string         `json:"areaId"`
	StationID string         `json:"stationId"`
	State     string         `json:"state"`
	CommState string         `json:"commState"`
	Capacity  int            `json:"capacity"`
	Attrs     map[string]any `json:"attrs"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

type ElevatorView struct {
	ID            string         `json:"id"`
	MapID         string         `json:"mapId"`
	Code          string         `json:"code"`
	ServedFloors  []int          `json:"servedFloors"`
	Capacity      int            `json:"capacity"`
	CurrentFloor  int            `json:"currentFloor"`
	DoorState     string         `json:"doorState"`
	Direction     string         `json:"direction"`
	State         string         `json:"state"`
	CommState     string         `json:"commState"`
	Phase         string         `json:"phase"`
	TimeoutConfig map[string]int `json:"timeoutConfig"`
	HallStation   string         `json:"hallStation"`
	InsideStation string         `json:"insideStation"`
	Trips         []ElevatorTrip `json:"trips"`
}

type ElevatorTrip struct {
	ID         string         `json:"id"`
	TaskID     string         `json:"taskId"`
	Vehicle    string         `json:"vehicleCode"`
	FromFloor  int            `json:"fromFloor"`
	ToFloor    int            `json:"toFloor"`
	Phase      string         `json:"phase"`
	Status     string         `json:"status"`
	PhaseTimes map[string]any `json:"phaseTimes"`
	FailReason string         `json:"failReason"`
	CreatedAt  time.Time      `json:"createdAt"`
}

type AreaView struct {
	AreaID              string      `json:"areaId"`
	FloorID             int         `json:"floorId"`
	Name                string      `json:"name"`
	ParentAreaID        string      `json:"parentAreaId"`
	Boundary            [][]float64 `json:"boundary"`
	Capacity            int         `json:"capacity"`
	State               string      `json:"state"`
	StateReason         string      `json:"stateReason"`
	StateChangedAt      string      `json:"stateChangedAt"`
	StateChangedBy      string      `json:"stateChangedBy"`
	AllowedVehicleTypes []string    `json:"allowedVehicleTypes"`
	VehiclesInArea      int         `json:"vehiclesInArea"`
	ClearingProgress    int         `json:"clearingProgress"`
	MapID               string      `json:"mapId"`
}

func (s *Store) ListResources(ctx context.Context, mapID, typ, state string) ([]Resource, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, map_id::text, type, code, COALESCE(floor_id,0), COALESCE(area_id,''),
		COALESCE(station_id,''), state, comm_state, capacity, attrs, updated_at
		FROM rcs.resource WHERE ($1='' OR map_id::text=$1) AND ($2='' OR type=$2) AND ($3='' OR state=$3)
		ORDER BY type, code`, mapID, typ, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Resource
	for rows.Next() {
		var r Resource
		var attrs []byte
		if err := rows.Scan(&r.ID, &r.MapID, &r.Type, &r.Code, &r.FloorID, &r.AreaID, &r.StationID, &r.State,
			&r.CommState, &r.Capacity, &attrs, &r.UpdatedAt); err != nil {
			return nil, err
		}
		_ = scanJSONB(attrs, &r.Attrs)
		out = append(out, r)
	}
	if out == nil {
		out = []Resource{}
	}
	return out, rows.Err()
}

func (s *Store) GetResource(ctx context.Context, id string) (*Resource, error) {
	var r Resource
	var attrs []byte
	err := s.PG.QueryRow(ctx, `SELECT id::text, map_id::text, type, code, COALESCE(floor_id,0), COALESCE(area_id,''),
		COALESCE(station_id,''), state, comm_state, capacity, attrs, updated_at FROM rcs.resource WHERE id=$1`, id).
		Scan(&r.ID, &r.MapID, &r.Type, &r.Code, &r.FloorID, &r.AreaID, &r.StationID, &r.State, &r.CommState, &r.Capacity, &attrs, &r.UpdatedAt)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	_ = scanJSONB(attrs, &r.Attrs)
	return &r, err
}

// ReleaseResource 强制释放占用（RES-004），审计留痕并广播。
func (s *Store) ReleaseResource(ctx context.Context, id, reason, actor, ip, ua string) (*Resource, error) {
	r, err := s.GetResource(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE rcs.resource_occupancy SET released_at=now(), release_reason=$2
			WHERE resource_id=$1 AND released_at IS NULL`, id, defaultStr(reason, "人工释放")); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.resource SET state='idle', updated_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "resource.release", "resource", id, map[string]any{"state": r.State}, map[string]any{"state": "idle"}, reason, ip, ua); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "resource.state", "version": 1,
			"occurredAt": NowISO(), "mapId": r.MapID, "shardKey": r.MapID,
			"payload": map[string]any{"resourceId": id, "type": r.Type, "code": r.Code, "state": "idle",
				"occupied": false, "holder": ""}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:resource", r.MapID, ev)
	}); err != nil {
		return nil, err
	}
	return s.GetResource(ctx, id)
}

func (s *Store) SetResourceState(ctx context.Context, id, state, actor, ip, ua string) (*Resource, error) {
	before, err := s.GetResource(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.PG.Exec(ctx, `UPDATE rcs.resource SET state=$2, updated_at=now() WHERE id=$1`, id, state); err != nil {
		return nil, err
	}
	_ = InsertAudit(ctx, s.PG, actor, "resource.state", "resource", id, map[string]any{"state": before.State}, map[string]any{"state": state}, "", ip, ua)
	return s.GetResource(ctx, id)
}

const elevatorSelect = `SELECT e.id::text, e.map_id::text, e.code, e.served_floors, e.capacity, COALESCE(e.current_floor,0),
	COALESCE(e.door_state,'closed'), COALESCE(e.direction,'idle'), e.state,
	COALESCE(r.comm_state, CASE WHEN e.state='offline' THEN 'offline' ELSE 'online' END), e.timeout_config,
	COALESCE((SELECT st.station_id FROM rcs.map_station st WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_hall' ORDER BY st.floor_id LIMIT 1),''),
	COALESCE((SELECT st.station_id FROM rcs.map_station st WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_inside' ORDER BY st.floor_id LIMIT 1),'')
	FROM rcs.elevator e
	LEFT JOIN rcs.resource r ON r.map_id=e.map_id AND r.type='elevator' AND r.code=e.code`

func (s *Store) ListElevators(ctx context.Context, mapID string) ([]ElevatorView, error) {
	rows, err := s.PG.Query(ctx, elevatorSelect+` WHERE ($1='' OR e.map_id::text=$1) ORDER BY e.code`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ElevatorView
	for rows.Next() {
		var e ElevatorView
		var timeout []byte
		if err := rows.Scan(&e.ID, &e.MapID, &e.Code, &e.ServedFloors, &e.Capacity, &e.CurrentFloor, &e.DoorState,
			&e.Direction, &e.State, &e.CommState, &timeout, &e.HallStation, &e.InsideStation); err != nil {
			return nil, err
		}
		_ = scanJSONB(timeout, &e.TimeoutConfig)
		e.Phase = phaseOf(e.State)
		out = append(out, e)
	}
	if out == nil {
		out = []ElevatorView{}
	}
	return out, rows.Err()
}

func (s *Store) GetElevator(ctx context.Context, id string) (*ElevatorView, error) {
	e := &ElevatorView{}
	var timeout []byte
	err := s.PG.QueryRow(ctx, elevatorSelect+` WHERE e.id=$1`, id).Scan(&e.ID, &e.MapID, &e.Code, &e.ServedFloors,
		&e.Capacity, &e.CurrentFloor, &e.DoorState, &e.Direction, &e.State, &e.CommState, &timeout, &e.HallStation, &e.InsideStation)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = scanJSONB(timeout, &e.TimeoutConfig)
	e.Phase = phaseOf(e.State)
	rows, err := s.PG.Query(ctx, `SELECT t.id::text, COALESCE(t.task_id::text,''), COALESCE(v.code,''), t.from_floor, t.to_floor,
		t.phase, t.status, t.phase_times, COALESCE(t.fail_reason,''), t.created_at
		FROM rcs.elevator_trip t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id
		WHERE t.elevator_id=$1 ORDER BY t.created_at DESC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t ElevatorTrip
		var times []byte
		if err := rows.Scan(&t.ID, &t.TaskID, &t.Vehicle, &t.FromFloor, &t.ToFloor, &t.Phase, &t.Status, &times, &t.FailReason, &t.CreatedAt); err != nil {
			return nil, err
		}
		_ = scanJSONB(times, &t.PhaseTimes)
		e.Trips = append(e.Trips, t)
	}
	if e.Trips == nil {
		e.Trips = []ElevatorTrip{}
	}
	return e, rows.Err()
}

// ManualElevator 人工介入：action = call / confirm_floor / release（裁定 C-05）。
func (s *Store) ManualElevator(ctx context.Context, id, action string, floor int, reason, actor, ip, ua string) (*ElevatorView, error) {
	before, err := s.GetElevator(ctx, id)
	if err != nil {
		return nil, err
	}
	switch before.State {
	case "offline", "disabled", "fault":
		return nil, fmt.Errorf("%w: 电梯当前状态为 %s", ErrElevatorUnavailable, before.State)
	}
	if action == "call" || action == "confirm_floor" {
		if floor <= 0 || !containsIntValue(before.ServedFloors, floor) {
			return nil, fmt.Errorf("%w: 楼层 %d 不在服务楼层内", ErrFloorNotServed, floor)
		}
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		switch action {
		case "call":
			dir := "idle"
			if floor > before.CurrentFloor {
				dir = "up"
			} else if floor < before.CurrentFloor {
				dir = "down"
			}
			_, err = tx.Exec(ctx, `UPDATE rcs.elevator SET state='running', door_state='closed', direction=$2,
				current_floor=$3, updated_at=now() WHERE id=$1`, id, dir, floor)
		case "confirm_floor":
			_, err = tx.Exec(ctx, `UPDATE rcs.elevator SET current_floor=$2, updated_at=now() WHERE id=$1`, id, floor)
		case "release":
			if _, err = tx.Exec(ctx, `UPDATE rcs.elevator SET state='idle', direction='idle', door_state='closed',
				updated_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE rcs.resource_occupancy o SET released_at=now(), release_reason='elevator manual release'
				FROM rcs.resource r WHERE r.id=o.resource_id AND r.map_id=$1 AND r.type='elevator' AND r.code=$2
				AND o.released_at IS NULL`, before.MapID, before.Code)
		default:
			return fmt.Errorf("%w: 不支持的 action %s", ErrConflict, action)
		}
		if err != nil {
			return err
		}
		var evState, door, dir, comm string
		var curFloor int
		if err := tx.QueryRow(ctx, `SELECT e.state, COALESCE(e.current_floor,0), COALESCE(e.door_state,'closed'),
			COALESCE(e.direction,'idle'),
			COALESCE(r.comm_state, CASE WHEN e.state IN ('offline','fault') THEN e.state ELSE 'online' END)
			FROM rcs.elevator e LEFT JOIN rcs.resource r ON r.map_id=e.map_id AND r.type='elevator' AND r.code=e.code
			WHERE e.id=$1`, id).Scan(&evState, &curFloor, &door, &dir, &comm); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "elevator.manual", "elevator", id,
			map[string]any{"state": before.State, "floor": before.CurrentFloor},
			map[string]any{"action": action, "floor": floor}, reason, ip, ua); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "elevator.phase", "version": 1,
			"occurredAt": NowISO(), "mapId": before.MapID, "shardKey": before.MapID,
			"payload": map[string]any{"elevatorId": id, "code": before.Code, "state": evState, "phase": phaseOf(evState),
				"currentFloor": curFloor, "doorState": door, "direction": dir, "commState": comm,
				"action": action, "floor": floor, "reason": reason}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:resource", before.MapID, ev)
	}); err != nil {
		return nil, err
	}
	return s.GetElevator(ctx, id)
}

func containsIntValue(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

type AreaVehicle struct {
	VehicleID string `json:"vehicleId"`
	Code      string `json:"code"`
	Status    string `json:"status"`
	StationID string `json:"stationId"`
}

type AreaVehicles struct {
	MapID            string        `json:"mapId"`
	AreaID           string        `json:"areaId"`
	State            string        `json:"state"`
	VehiclesInArea   int           `json:"vehiclesInArea"`
	ClearingProgress int           `json:"clearingProgress"`
	Vehicles         []AreaVehicle `json:"vehicles"`
}

func (s *Store) AreaVehicles(ctx context.Context, mapID, areaID string) (*AreaVehicles, error) {
	out := &AreaVehicles{MapID: mapID, AreaID: areaID, Vehicles: []AreaVehicle{}}
	var changedAt *time.Time
	if err := s.PG.QueryRow(ctx, `SELECT state, state_changed_at FROM rcs.map_area WHERE map_id=$1 AND area_id=$2`,
		mapID, areaID).Scan(&out.State, &changedAt); err != nil {
		if pgErrNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if changedAt != nil && out.State == "clearing" {
		p := int(time.Since(*changedAt).Seconds() / 60 * 100)
		if p > 100 {
			p = 100
		}
		out.ClearingProgress = p
	}
	rows, err := s.PG.Query(ctx, `SELECT id::text, code, status, COALESCE(position->>'stationId','')
		FROM rcs.vehicle WHERE map_id=$1 AND COALESCE(position->>'areaId','')=$2 AND deleted_at IS NULL ORDER BY code`,
		mapID, areaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v AreaVehicle
		if err := rows.Scan(&v.VehicleID, &v.Code, &v.Status, &v.StationID); err != nil {
			return nil, err
		}
		out.Vehicles = append(out.Vehicles, v)
	}
	out.VehiclesInArea = len(out.Vehicles)
	return out, rows.Err()
}

func (s *Store) ListAreas(ctx context.Context, mapID string) ([]AreaView, error) {
	rows, err := s.PG.Query(ctx, `SELECT a.map_id::text, a.area_id, a.floor_id, a.name, COALESCE(a.parent_area_id,''), a.boundary,
		a.capacity, a.state, COALESCE(a.state_reason,''), a.state_changed_at, COALESCE(a.state_changed_by,''), a.allowed_vehicle_types,
		(SELECT count(*) FROM rcs.vehicle v WHERE v.map_id=a.map_id AND COALESCE(v.position->>'areaId','')=a.area_id)
		FROM rcs.map_area a WHERE ($1='' OR a.map_id::text=$1) ORDER BY a.floor_id, a.area_id`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AreaView
	for rows.Next() {
		var a AreaView
		var boundary []byte
		var changedAt *time.Time
		if err := rows.Scan(&a.MapID, &a.AreaID, &a.FloorID, &a.Name, &a.ParentAreaID, &boundary, &a.Capacity, &a.State,
			&a.StateReason, &changedAt, &a.StateChangedBy, &a.AllowedVehicleTypes, &a.VehiclesInArea); err != nil {
			return nil, err
		}
		_ = scanJSONB(boundary, &a.Boundary)
		if changedAt != nil {
			a.StateChangedAt = ISO(*changedAt)
			if a.State == "clearing" {
				p := int(time.Since(*changedAt).Seconds() / 60 * 100)
				if p > 100 {
					p = 100
				}
				a.ClearingProgress = p
			}
		}
		out = append(out, a)
	}
	if out == nil {
		out = []AreaView{}
	}
	return out, rows.Err()
}

var areaTransitions = map[string][]string{
	"normal":   {"locking", "disabled"},
	"locking":  {"locked", "normal"},
	"locked":   {"clearing"},
	"clearing": {"normal"},
	"disabled": {"normal"},
}

// SetAreaState 区域封锁/恢复（MAP-008）：状态化 + 快照热切换 + 审计。
func (s *Store) SetAreaState(ctx context.Context, mapID, areaID, state, reason, actor, ip, ua string) (*AreaView, error) {
	var before string
	var updatedAt time.Time
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT state FROM rcs.map_area WHERE map_id=$1 AND area_id=$2 FOR UPDATE`, mapID, areaID).Scan(&before); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		allowed := false
		for _, next := range areaTransitions[before] {
			if next == state {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: 区域状态不允许 %s → %s", ErrConflict, before, state)
		}
		if err := tx.QueryRow(ctx, `UPDATE rcs.map_area SET state=$3, state_reason=NULLIF($4,''), state_changed_at=now(), state_changed_by=$5
			WHERE map_id=$1 AND area_id=$2 RETURNING state_changed_at`, mapID, areaID, state, reason, actor).Scan(&updatedAt); err != nil {
			return err
		}
		if err := InsertAudit(ctx, tx, actor, "area.state", "area", areaID, map[string]any{"state": before},
			map[string]any{"state": state, "reason": reason}, reason, ip, ua); err != nil {
			return err
		}
		var vehiclesInArea int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM rcs.vehicle v WHERE v.map_id=$1
			AND COALESCE(v.position->>'areaId','')=$2 AND v.deleted_at IS NULL`, mapID, areaID).Scan(&vehiclesInArea); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "area.state", "version": 1,
			"occurredAt": NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"mapId": mapID, "areaId": areaID, "state": state, "vehiclesInArea": vehiclesInArea,
				"reason": reason, "by": actor}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:resource", mapID, ev)
	})
	if err != nil {
		return nil, err
	}
	_ = updatedAt
	areas, err := s.ListAreas(ctx, mapID)
	if err != nil {
		return nil, err
	}
	for i := range areas {
		if areas[i].AreaID == areaID {
			return &areas[i], nil
		}
	}
	return nil, ErrNotFound
}

// ConvergeAreaStates 区域状态自动收敛（ARE-004）：locking/clearing 且区内无车时转 locked。
func (s *Store) ConvergeAreaStates(ctx context.Context) (int, error) {
	rows, err := s.PG.Query(ctx, `SELECT a.map_id::text, a.area_id, a.state FROM rcs.map_area a
		WHERE a.state IN ('locking','clearing') AND NOT EXISTS (
			SELECT 1 FROM rcs.vehicle v WHERE v.map_id=a.map_id
			  AND COALESCE(v.position->>'areaId','')=a.area_id AND v.deleted_at IS NULL)`)
	if err != nil {
		return 0, err
	}
	type areaKey struct{ mapID, areaID, state string }
	var keys []areaKey
	for rows.Next() {
		var k areaKey
		if err := rows.Scan(&k.mapID, &k.areaID, &k.state); err != nil {
			rows.Close()
			return 0, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	done := 0
	for _, k := range keys {
		reason := "清场完成自动转封锁"
		if k.state == "locking" {
			reason = "区内无车，locking 自动生效"
		}
		err := s.Tx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE rcs.map_area SET state='locked', state_reason=$3,
				state_changed_at=now(), state_changed_by='rcs-worker'
				WHERE map_id=$1 AND area_id=$2 AND state=$4`, k.mapID, k.areaID, reason, k.state)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			if err := InsertAudit(ctx, tx, "rcs-worker", "area.state", "area", k.areaID,
				map[string]any{"state": k.state}, map[string]any{"state": "locked"}, reason, "", ""); err != nil {
				return err
			}
			ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "area.state", "version": 1,
				"occurredAt": NowISO(), "mapId": k.mapID, "shardKey": k.mapID,
				"payload": map[string]any{"mapId": k.mapID, "areaId": k.areaID, "state": "locked", "vehiclesInArea": 0,
					"reason": reason, "by": "rcs-worker"}}
			return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:resource", k.mapID, ev)
		})
		if err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

func (s *Store) AreaStateMap(ctx context.Context, mapID string) (map[string]string, error) {
	rows, err := s.PG.Query(ctx, `SELECT area_id, state FROM rcs.map_area WHERE map_id=$1`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}

func (s *Store) ElevatorStates(ctx context.Context, mapID string) (map[string]string, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, state FROM rcs.elevator WHERE map_id=$1`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return nil, err
		}
		out[id] = state
	}
	return out, rows.Err()
}
