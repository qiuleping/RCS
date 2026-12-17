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
	AreaID            string      `json:"areaId"`
	FloorID           int         `json:"floorId"`
	Name              string      `json:"name"`
	ParentAreaID      string      `json:"parentAreaId"`
	Boundary          [][]float64 `json:"boundary"`
	Capacity          int         `json:"capacity"`
	State             string      `json:"state"`
	StateReason       string      `json:"stateReason"`
	StateChangedAt    string      `json:"stateChangedAt"`
	StateChangedBy    string      `json:"stateChangedBy"`
	AllowedVehicleTypes []string  `json:"allowedVehicleTypes"`
	VehiclesInArea    int         `json:"vehiclesInArea"`
	ClearingProgress  int         `json:"clearingProgress"`
	MapID             string      `json:"mapId"`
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
			"payload": map[string]any{"resourceId": id, "type": r.Type, "code": r.Code, "state": "idle"}}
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
	COALESCE((SELECT r.comm_state FROM rcs.resource r WHERE r.map_id=e.map_id AND r.type='elevator' AND r.code=e.code LIMIT 1),
		CASE WHEN e.state='offline' THEN 'offline' WHEN e.state='fault' THEN 'fault' ELSE 'online' END), e.timeout_config,
	COALESCE((SELECT st.station_id FROM rcs.map_station st WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_hall' ORDER BY st.floor_id LIMIT 1),''),
	COALESCE((SELECT st.station_id FROM rcs.map_station st WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_inside' ORDER BY st.floor_id LIMIT 1),'')
	FROM rcs.elevator e`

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

// ManualElevator 人工介入：改状态/楼层/门（ELEV-006）。
func (s *Store) ManualElevator(ctx context.Context, id, state, door, direction, phase string, floor int, actor, ip, ua string) (*ElevatorView, error) {
	before, err := s.GetElevator(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE rcs.elevator SET
			state = COALESCE(NULLIF($2,''), state),
			door_state = COALESCE(NULLIF($3,''), door_state),
			direction = COALESCE(NULLIF($4,''), direction),
			current_floor = CASE WHEN $5 > 0 THEN $5 ELSE current_floor END,
			updated_at=now() WHERE id=$1`, id, state, door, direction, floor); err != nil {
			return err
		}
		if phase != "" {
			// 人工阶段仅写审计与事件，phase 由 state 派生，不污染 timeout_config
			_ = phase
		}
		if err := InsertAudit(ctx, tx, actor, "elevator.manual", "elevator", id,
			map[string]any{"state": before.State, "floor": before.CurrentFloor},
			map[string]any{"state": state, "door": door, "direction": direction, "phase": phase, "floor": floor}, "", ip, ua); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "elevator.state", "version": 1,
			"occurredAt": NowISO(), "mapId": before.MapID, "shardKey": before.MapID,
			"payload": map[string]any{"elevatorId": id, "state": state, "doorState": door, "direction": direction, "currentFloor": floor, "phase": phase}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:resource", before.MapID, ev)
	}); err != nil {
		return nil, err
	}
	return s.GetElevator(ctx, id)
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
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "area.state", "version": 1,
			"occurredAt": NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"mapId": mapID, "areaId": areaID, "state": state, "reason": reason, "by": actor}}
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
