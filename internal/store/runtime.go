package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// 电梯运行态与乘梯流程（FLR-001~007）
// ---------------------------------------------------------------------------

type ElevatorRuntime struct {
	ID            string
	MapID         string
	Code          string
	ServedFloors  []int
	Capacity      int
	CurrentFloor  int
	DoorState     string
	Direction     string
	State         string
	QueueLen      int
	HallStations  map[int]string
	InsideStations map[int]string
	TimeoutConfig map[string]int
}

func (s *Store) ListElevatorRuntime(ctx context.Context, mapID string) ([]ElevatorRuntime, error) {
	rows, err := s.PG.Query(ctx, `SELECT e.id::text, e.map_id::text, e.code, e.served_floors, e.capacity,
		COALESCE(e.current_floor,0), COALESCE(e.door_state,'closed'), COALESCE(e.direction,'idle'), e.state,
		(SELECT count(*) FROM rcs.elevator_trip t WHERE t.elevator_id=e.id AND t.status IN ('running','suspended')),
		COALESCE((SELECT jsonb_object_agg(st.floor_id::text, st.station_id) FROM rcs.map_station st
		          WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_hall'), '{}'::jsonb),
		COALESCE((SELECT jsonb_object_agg(st.floor_id::text, st.station_id) FROM rcs.map_station st
		          WHERE st.map_id=e.map_id AND st.elevator_id=e.id::text AND st.type='elevator_inside'), '{}'::jsonb),
		e.timeout_config
		FROM rcs.elevator e WHERE ($1='' OR e.map_id::text=$1) ORDER BY e.code`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ElevatorRuntime
	for rows.Next() {
		var e ElevatorRuntime
		var halls, insides, timeout []byte
		if err := rows.Scan(&e.ID, &e.MapID, &e.Code, &e.ServedFloors, &e.Capacity, &e.CurrentFloor, &e.DoorState,
			&e.Direction, &e.State, &e.QueueLen, &halls, &insides, &timeout); err != nil {
			return nil, err
		}
		e.HallStations = map[int]string{}
		e.InsideStations = map[int]string{}
		_ = scanIntMapJSON(halls, e.HallStations)
		_ = scanIntMapJSON(insides, e.InsideStations)
		e.TimeoutConfig = map[string]int{}
		_ = scanIntJSON(timeout, e.TimeoutConfig)
		out = append(out, e)
	}
	return out, rows.Err()
}

// UpdateElevatorLive 由梯控适配/模拟器写回电梯实时状态。
func (s *Store) UpdateElevatorLive(ctx context.Context, id, state, door, direction string, floor int) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.elevator SET
		state=COALESCE(NULLIF($2,''),state), door_state=COALESCE(NULLIF($3,''),door_state),
		direction=COALESCE(NULLIF($4,''),direction), current_floor=CASE WHEN $5>0 THEN $5 ELSE current_floor END,
		updated_at=now() WHERE id=$1`, id, state, door, direction, floor)
}

type ElevatorTripRow struct {
	ID         string
	ElevatorID string
	TaskID     string
	VehicleID  string
	Vehicle    string
	FromFloor  int
	ToFloor    int
	Phase      string
	Status     string
	PhaseTimes map[string]any
	FailReason string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateElevatorTrip 建立乘梯流程（阶段由调度核心推进，阶段时间戳落 phase_times）。
func (s *Store) CreateElevatorTrip(ctx context.Context, elevatorID, taskID, vehicleID string, from, to int, phase string) (*ElevatorTripRow, error) {
	var id string
	err := s.PG.QueryRow(ctx, `INSERT INTO rcs.elevator_trip (elevator_id,task_id,vehicle_id,from_floor,to_floor,phase,phase_times,status)
		VALUES ($1,NULLIF($2,'')::uuid,$3,$4,$5,$6,jsonb_build_object($6::text, now()),'running') RETURNING id::text`,
		elevatorID, taskID, vehicleID, from, to, phase).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GetElevatorTrip(ctx, id)
}

func (s *Store) GetElevatorTrip(ctx context.Context, id string) (*ElevatorTripRow, error) {
	t := &ElevatorTripRow{}
	var times []byte
	err := s.PG.QueryRow(ctx, `SELECT t.id::text, t.elevator_id::text, COALESCE(t.task_id::text,''), t.vehicle_id::text,
		COALESCE(v.code,''), t.from_floor, t.to_floor, t.phase, t.status, t.phase_times, COALESCE(t.fail_reason,''),
		t.created_at, t.updated_at
		FROM rcs.elevator_trip t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id WHERE t.id=$1`, id).
		Scan(&t.ID, &t.ElevatorID, &t.TaskID, &t.VehicleID, &t.Vehicle, &t.FromFloor, &t.ToFloor, &t.Phase, &t.Status,
			&times, &t.FailReason, &t.CreatedAt, &t.UpdatedAt)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = scanJSONB(times, &t.PhaseTimes)
	return t, nil
}

// AdvanceElevatorTrip 记录阶段完成时间并切换阶段；status 为空时保持 running。
func (s *Store) AdvanceElevatorTrip(ctx context.Context, id, phase string, appendPhase string, status, failReason string) (*ElevatorTripRow, error) {
	if appendPhase == "" {
		appendPhase = phase
	}
	if status == "" {
		status = "running"
	}
	var times []byte
	err := s.PG.QueryRow(ctx, `UPDATE rcs.elevator_trip SET phase=$2,
		phase_times=phase_times || jsonb_build_object($3::text, now()), status=$4,
		fail_reason=NULLIF($5,''), updated_at=now() WHERE id=$1
		RETURNING phase_times`, id, phase, appendPhase, status, failReason).Scan(&times)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetElevatorTrip(ctx, id)
}

// ListElevatorTrips 查询乘梯流程（进行中 + 历史）。
func (s *Store) ListElevatorTrips(ctx context.Context, elevatorID, status string, limit int) ([]ElevatorTripRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.PG.Query(ctx, `SELECT t.id::text, t.elevator_id::text, COALESCE(t.task_id::text,''), t.vehicle_id::text,
		COALESCE(v.code,''), t.from_floor, t.to_floor, t.phase, t.status, t.phase_times, COALESCE(t.fail_reason,''),
		t.created_at, t.updated_at
		FROM rcs.elevator_trip t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id
		WHERE t.elevator_id=$1 AND ($2='' OR t.status=$2) ORDER BY t.created_at DESC LIMIT $3`, elevatorID, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ElevatorTripRow
	for rows.Next() {
		var t ElevatorTripRow
		var times []byte
		if err := rows.Scan(&t.ID, &t.ElevatorID, &t.TaskID, &t.VehicleID, &t.Vehicle, &t.FromFloor, &t.ToFloor,
			&t.Phase, &t.Status, &times, &t.FailReason, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		_ = scanJSONB(times, &t.PhaseTimes)
		out = append(out, t)
	}
	if out == nil {
		out = []ElevatorTripRow{}
	}
	return out, rows.Err()
}

// ActiveElevatorTrips 返回运行中/挂起的乘梯流程（调度世界态重建与容量判定）。
func (s *Store) ActiveElevatorTrips(ctx context.Context, mapID string) ([]ElevatorTripRow, error) {
	rows, err := s.PG.Query(ctx, `SELECT t.id::text, t.elevator_id::text, COALESCE(t.task_id::text,''), t.vehicle_id::text,
		COALESCE(v.code,''), t.from_floor, t.to_floor, t.phase, t.status, t.phase_times, COALESCE(t.fail_reason,''),
		t.created_at, t.updated_at
		FROM rcs.elevator_trip t JOIN rcs.elevator e ON e.id=t.elevator_id
		LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id
		WHERE e.map_id=$1 AND t.status IN ('running','suspended') ORDER BY t.created_at`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ElevatorTripRow
	for rows.Next() {
		var t ElevatorTripRow
		var times []byte
		if err := rows.Scan(&t.ID, &t.ElevatorID, &t.TaskID, &t.VehicleID, &t.Vehicle, &t.FromFloor, &t.ToFloor,
			&t.Phase, &t.Status, &times, &t.FailReason, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		_ = scanJSONB(times, &t.PhaseTimes)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// 充电会话（CHG-001/002）
// ---------------------------------------------------------------------------

type ChargingSessionRow struct {
	ID         string
	VehicleID  string
	Vehicle    string
	ChargerID  string
	Charger    string
	TaskID     string
	Trigger    string
	StartSOC   int
	EndSOC     int
	EnergyKWh  float64
	Status     string
	StartedAt  time.Time
	EndedAt    *time.Time
	EndReason  string
}

// CreateChargingSession 建立充电会话；无桩可分配时为 queued（REQ-CHG-002 判据 2）。
func (s *Store) CreateChargingSession(ctx context.Context, vehicleID, chargerID, taskID, trigger string, targetSOC int, status string) (string, error) {
	var id string
	err := s.PG.QueryRow(ctx, `INSERT INTO rcs.charging_session (vehicle_id,charger_id,task_id,trigger,start_soc,status)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,(SELECT battery FROM rcs.vehicle WHERE id=$1),$5) RETURNING id::text`,
		vehicleID, chargerID, taskID, trigger, status).Scan(&id)
	return id, err
}

// StartChargingSession 排队中的会话转入充电并占桩（唯一约束保证同桩不双占）。
func (s *Store) StartChargingSession(ctx context.Context, sessionID, chargerID, vehicleID string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE rcs.charging_session SET status='charging', started_at=now() WHERE id=$1 AND status='queued'`, sessionID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO rcs.resource_occupancy (resource_id,task_id,holder_type,holder_id,state,lease_expires_at)
			VALUES ($1,NULL,'vehicle',$2,'occupied',now()+interval '30 minutes')
			ON CONFLICT (resource_id) WHERE released_at IS NULL DO NOTHING`, chargerID, vehicleID)
		return err
	})
}

// FinishChargingSession 结束会话，记录结束电量、充电量（kWh）与原因；计费/结算不在 v1.0 范围。
func (s *Store) FinishChargingSession(ctx context.Context, sessionID string, endSOC int, status, reason string, batteryKWh float64) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var startSOC int
		var chargerID string
		if err := tx.QueryRow(ctx, `SELECT COALESCE(start_soc,0), charger_id::text FROM rcs.charging_session WHERE id=$1`, sessionID).Scan(&startSOC, &chargerID); err != nil {
			return err
		}
		if batteryKWh <= 0 {
			batteryKWh = 12
		}
		energy := float64(endSOC-startSOC) / 100 * batteryKWh
		if energy < 0 {
			energy = 0
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.charging_session SET status=$2, end_soc=$3, energy_kwh=$4, ended_at=now(),
			end_reason=NULLIF($5,'') WHERE id=$1`, sessionID, status, endSOC, energy, reason); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE rcs.resource_occupancy SET released_at=now(), release_reason=$2
			WHERE resource_id=$1 AND released_at IS NULL`, chargerID, reason)
		return err
	})
}

// ActiveChargingSessions 返回排队/充电中的会话（世界态重建）。
func (s *Store) ActiveChargingSessions(ctx context.Context, mapID string) ([]ChargingSessionRow, error) {
	rows, err := s.PG.Query(ctx, `SELECT cs.id::text, cs.vehicle_id::text, COALESCE(v.code,''), cs.charger_id::text, COALESCE(r.code,''),
		COALESCE(cs.task_id::text,''), cs.trigger, COALESCE(cs.start_soc,0), COALESCE(cs.end_soc,0), COALESCE(cs.energy_kwh,0),
		cs.status, cs.started_at, cs.ended_at, COALESCE(cs.end_reason,'')
		FROM rcs.charging_session cs
		LEFT JOIN rcs.vehicle v ON v.id=cs.vehicle_id
		LEFT JOIN rcs.resource r ON r.id=cs.charger_id
		WHERE cs.status IN ('queued','charging') AND ($1='' OR v.map_id::text=$1) ORDER BY cs.started_at`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChargingSessionRow
	for rows.Next() {
		var c ChargingSessionRow
		if err := rows.Scan(&c.ID, &c.VehicleID, &c.Vehicle, &c.ChargerID, &c.Charger, &c.TaskID, &c.Trigger,
			&c.StartSOC, &c.EndSOC, &c.EnergyKWh, &c.Status, &c.StartedAt, &c.EndedAt, &c.EndReason); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListChargingSessions 查询充电记录（车辆/桩/起止时间/充电量，CHG-002 判据 3）。
func (s *Store) ListChargingSessions(ctx context.Context, mapID, vehicleID, status string, limit int) ([]ChargingSessionRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.PG.Query(ctx, `SELECT cs.id::text, cs.vehicle_id::text, COALESCE(v.code,''), cs.charger_id::text, COALESCE(r.code,''),
		COALESCE(cs.task_id::text,''), cs.trigger, COALESCE(cs.start_soc,0), COALESCE(cs.end_soc,0), COALESCE(cs.energy_kwh,0),
		cs.status, cs.started_at, cs.ended_at, COALESCE(cs.end_reason,'')
		FROM rcs.charging_session cs
		LEFT JOIN rcs.vehicle v ON v.id=cs.vehicle_id
		LEFT JOIN rcs.resource r ON r.id=cs.charger_id
		WHERE ($1='' OR v.map_id::text=$1) AND ($2='' OR cs.vehicle_id::text=$2) AND ($3='' OR cs.status=$3)
		ORDER BY cs.started_at DESC LIMIT $4`, mapID, vehicleID, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChargingSessionRow
	for rows.Next() {
		var c ChargingSessionRow
		if err := rows.Scan(&c.ID, &c.VehicleID, &c.Vehicle, &c.ChargerID, &c.Charger, &c.TaskID, &c.Trigger,
			&c.StartSOC, &c.EndSOC, &c.EnergyKWh, &c.Status, &c.StartedAt, &c.EndedAt, &c.EndReason); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []ChargingSessionRow{}
	}
	return out, rows.Err()
}

// ReleaseVehicleCharging 车辆离线/故障时中断其充电并释放桩（VEH-005、RES-007）。
func (s *Store) ReleaseVehicleCharging(ctx context.Context, vehicleID, reason string) {
	rows, _ := s.PG.Query(ctx, `SELECT id::text FROM rcs.charging_session WHERE vehicle_id=$1 AND status IN ('queued','charging')`, vehicleID)
	if rows == nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		_ = s.FinishChargingSession(ctx, id, 0, "interrupted", reason, 0)
	}
}

// ---------------------------------------------------------------------------
// 区域车辆 / 库位 / 车型 / 配置
// ---------------------------------------------------------------------------

type AreaVehicle struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	Status   string `json:"status"`
	Battery  int    `json:"battery"`
	FloorID  int    `json:"floorId"`
	Station  string `json:"stationId"`
	TaskID   string `json:"taskId"`
	Clearing bool   `json:"clearing"`
}

// ListAreaVehicles 返回区域内车辆与清场进度（ARE-004 判据 2）。
func (s *Store) ListAreaVehicles(ctx context.Context, mapID, areaID string) ([]AreaVehicle, map[string]any, error) {
	rows, err := s.PG.Query(ctx, `SELECT v.id::text, v.code, v.status, COALESCE(v.battery,0),
		COALESCE((v.position->>'floorId')::int,0), COALESCE(v.position->>'stationId',''),
		COALESCE((SELECT t.id::text FROM rcs.task t WHERE t.vehicle_id=v.id AND t.status IN ('dispatch','load','unload') LIMIT 1),'')
		FROM rcs.vehicle v WHERE v.map_id=$1 AND COALESCE(v.position->>'areaId','')=$2 AND v.deleted_at IS NULL
		ORDER BY v.code`, mapID, areaID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []AreaVehicle
	for rows.Next() {
		var v AreaVehicle
		if err := rows.Scan(&v.ID, &v.Code, &v.Status, &v.Battery, &v.FloorID, &v.Station, &v.TaskID); err != nil {
			return nil, nil, err
		}
		v.Clearing = v.TaskID != ""
		out = append(out, v)
	}
	if out == nil {
		out = []AreaVehicle{}
	}
	var capacity int
	var state string
	_ = s.PG.QueryRow(ctx, `SELECT capacity, state FROM rcs.map_area WHERE map_id=$1 AND area_id=$2`, mapID, areaID).Scan(&capacity, &state)
	progress := 0
	if state == "clearing" && len(out) == 0 {
		progress = 100
	}
	summary := map[string]any{"areaId": areaID, "mapId": mapID, "state": state, "capacity": capacity,
		"vehiclesInArea": len(out), "clearingProgress": progress, "vehicles": out}
	return out, summary, rows.Err()
}

// UpdateArea 修改区域容量与边界（ARE-001/002）。
func (s *Store) UpdateArea(ctx context.Context, mapID, areaID string, capacity *int, name, actor string) (*AreaView, error) {
	if capacity != nil {
		if *capacity < 0 {
			return nil, ErrConflict
		}
		if _, err := s.PG.Exec(ctx, `UPDATE rcs.map_area SET capacity=$3 WHERE map_id=$1 AND area_id=$2`, mapID, areaID, *capacity); err != nil {
			return nil, err
		}
	}
	if name != "" {
		if _, err := s.PG.Exec(ctx, `UPDATE rcs.map_area SET name=$3 WHERE map_id=$1 AND area_id=$2`, mapID, areaID, name); err != nil {
			return nil, err
		}
	}
	_ = InsertAudit(ctx, s.PG, actor, "area.update", "area", areaID, nil,
		map[string]any{"capacity": capacity, "name": name}, "", "", "")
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

type LocationRow struct {
	LocationID string `json:"locationId"`
	MapID      string `json:"mapId"`
	StationID  string `json:"stationId"`
	AreaID     string `json:"areaId"`
	FloorID    int    `json:"floorId"`
	Status     string `json:"status"`
	LockReason string `json:"lockReason"`
	Version    int64  `json:"version"`
	UpdatedAt  string `json:"updatedAt"`
}

// ListLocations 库位状态查询（RES-009）。
func (s *Store) ListLocations(ctx context.Context, mapID, status string) ([]LocationRow, error) {
	rows, err := s.PG.Query(ctx, `SELECT l.location_id, l.map_id::text, l.station_id, COALESCE(l.area_id,''), COALESCE(l.floor_id,0),
		l.status, COALESCE(l.lock_reason,''), l.version, l.updated_at
		FROM rcs.map_location l WHERE ($1='' OR l.map_id::text=$1) AND ($2='' OR l.status=$2)
		ORDER BY l.floor_id, l.location_id LIMIT 5000`, mapID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocationRow
	for rows.Next() {
		var l LocationRow
		var updated time.Time
		if err := rows.Scan(&l.LocationID, &l.MapID, &l.StationID, &l.AreaID, &l.FloorID, &l.Status, &l.LockReason, &l.Version, &updated); err != nil {
			return nil, err
		}
		l.UpdatedAt = ISO(updated)
		out = append(out, l)
	}
	if out == nil {
		out = []LocationRow{}
	}
	return out, rows.Err()
}

type VehicleTypeDetail struct {
	ID            string         `json:"id"`
	Code          string         `json:"code"`
	Name          string         `json:"name"`
	LengthMM      int            `json:"lengthMm"`
	WidthMM       int            `json:"widthMm"`
	HeightMM      int            `json:"heightMm"`
	PayloadKG     int            `json:"payloadKg"`
	MaxSpeed      float64        `json:"maxSpeed"`
	Accel         float64        `json:"accel"`
	MinTurnRadius int            `json:"minTurnRadiusMm"`
	LiftCapable   bool           `json:"liftCapable"`
	Actions       []string       `json:"actions"`
	StateMap      map[string]any `json:"stateMap"`
	ChargePolicy  map[string]any `json:"chargePolicy"`
	Enabled       bool           `json:"isEnabled"`
}

// ListVehicleTypeDetails 车型能力模型（VEH-001）。
func (s *Store) ListVehicleTypeDetails(ctx context.Context) ([]VehicleTypeDetail, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, code, name, COALESCE(length_mm,0), COALESCE(width_mm,0), COALESCE(height_mm,0),
		COALESCE(payload_kg,0), COALESCE(max_speed_mps,0)::float8, COALESCE(accel_mps2,0)::float8, COALESCE(min_turn_radius_mm,0),
		lift_capable, actions, state_map, charge_policy, is_enabled FROM rcs.vehicle_type ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VehicleTypeDetail
	for rows.Next() {
		var t VehicleTypeDetail
		var stateMap, chargePolicy []byte
		if err := rows.Scan(&t.ID, &t.Code, &t.Name, &t.LengthMM, &t.WidthMM, &t.HeightMM, &t.PayloadKG, &t.MaxSpeed,
			&t.Accel, &t.MinTurnRadius, &t.LiftCapable, &t.Actions, &stateMap, &chargePolicy, &t.Enabled); err != nil {
			return nil, err
		}
		_ = scanJSONB(stateMap, &t.StateMap)
		_ = scanJSONB(chargePolicy, &t.ChargePolicy)
		out = append(out, t)
	}
	if out == nil {
		out = []VehicleTypeDetail{}
	}
	return out, rows.Err()
}

// UpdateVehicleType 更新车型能力参数（新任务立即生效，VEH-001）。
func (s *Store) UpdateVehicleType(ctx context.Context, id string, patch map[string]any, actor string) (*VehicleTypeDetail, error) {
	sets := []string{}
	args := []any{id}
	i := 2
	for key, col := range map[string]string{
		"name": "name", "payloadKg": "payload_kg", "maxSpeed": "max_speed_mps", "accel": "accel_mps2",
		"liftCapable": "lift_capable", "actions": "actions", "stateMap": "state_map", "chargePolicy": "charge_policy",
		"isEnabled": "is_enabled", "lengthMm": "length_mm", "widthMm": "width_mm", "heightMm": "height_mm",
		"minTurnRadiusMm": "min_turn_radius_mm",
	} {
		if v, ok := patch[key]; ok {
			sets = append(sets, col+"=$"+itoa(i))
			args = append(args, v)
			i++
		}
	}
	if len(sets) == 0 {
		return nil, ErrConflict
	}
	sets = append(sets, "updated_at=now()")
	tag, err := s.PG.Exec(ctx, `UPDATE rcs.vehicle_type SET `+joinComma(sets)+` WHERE id=$1`, args...)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	_ = InsertAudit(ctx, s.PG, actor, "vehicle_type.update", "vehicle_type", id, nil, patch, "", "", "")
	list, err := s.ListVehicleTypeDetails(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

type ConfigItem struct {
	Scope     string `json:"scope"`
	Key       string `json:"key"`
	Value     any    `json:"value"`
	ValueType string `json:"valueType"`
	MinValue  *float64 `json:"minValue,omitempty"`
	MaxValue  *float64 `json:"maxValue,omitempty"`
	Version   int64  `json:"version"`
	UpdatedBy string `json:"updatedBy"`
	UpdatedAt string `json:"updatedAt"`
}

// LoadConfig 读取全部配置项（SYS-006，调度/worker 周期刷新实现 ≤30s 生效）。
func (s *Store) LoadConfig(ctx context.Context) (map[string]any, error) {
	rows, err := s.PG.Query(ctx, `SELECT key, value FROM rcs.config_item WHERE scope='global'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		var v any
		_ = scanJSONB(raw, &v)
		out[key] = v
	}
	return out, nil
}

// ListConfig 返回配置项（含范围与版本）。
func (s *Store) ListConfig(ctx context.Context) ([]ConfigItem, error) {
	rows, err := s.PG.Query(ctx, `SELECT scope,key,value,value_type,min_value,max_value,version,updated_by,updated_at
		FROM rcs.config_item ORDER BY scope,key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConfigItem
	for rows.Next() {
		var c ConfigItem
		var raw []byte
		var updated time.Time
		var minV, maxV *float64
		if err := rows.Scan(&c.Scope, &c.Key, &raw, &c.ValueType, &minV, &maxV, &c.Version, &c.UpdatedBy, &updated); err != nil {
			return nil, err
		}
		_ = scanJSONB(raw, &c.Value)
		c.MinValue, c.MaxValue = minV, maxV
		c.UpdatedAt = ISO(updated)
		out = append(out, c)
	}
	if out == nil {
		out = []ConfigItem{}
	}
	return out, rows.Err()
}

// UpdateConfig 写入配置并记录变更与生效时间（≤30s 生效由进程周期刷新保证）。
func (s *Store) UpdateConfig(ctx context.Context, scope, key string, value any, actor string) (*ConfigItem, time.Time, error) {
	var effectiveAt time.Time
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var old []byte
		var minV, maxV *float64
		if err := tx.QueryRow(ctx, `SELECT value, min_value, max_value FROM rcs.config_item WHERE scope=$1 AND key=$2 FOR UPDATE`,
			scope, key).Scan(&old, &minV, &maxV); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if n, ok := toFloat(value); ok {
			if minV != nil && n < *minV {
				return conflictf("配置 %s 小于最小值 %v", key, *minV)
			}
			if maxV != nil && n > *maxV {
				return conflictf("配置 %s 大于最大值 %v", key, *maxV)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.config_item SET value=$3, version=version+1, updated_by=$4, updated_at=now()
			WHERE scope=$1 AND key=$2`, scope, key, marshal(value), actor); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO rcs.config_change_log (scope,key,old_value,new_value,changed_by,effective_at)
			VALUES ($1,$2,$3,$4,$5,now()+interval '2 seconds') RETURNING effective_at`,
			scope, key, old, marshal(value), actor).Scan(&effectiveAt); err != nil {
			return err
		}
		return InsertAudit(ctx, tx, actor, "config.update", "config", key, nil,
			map[string]any{"scope": scope, "value": value}, "", "", "")
	})
	if err != nil {
		return nil, time.Time{}, err
	}
	list, err := s.ListConfig(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i := range list {
		if list[i].Scope == scope && list[i].Key == key {
			return &list[i], effectiveAt, nil
		}
	}
	return nil, effectiveAt, ErrNotFound
}

// ConfigChanges 配置变更历史（SYS-006 判据 2）。
func (s *Store) ConfigChanges(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.PG.Query(ctx, `SELECT scope,key,old_value,new_value,changed_by,changed_at,effective_at
		FROM rcs.config_change_log ORDER BY changed_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var scope, key, by string
		var old, newV []byte
		var at, eff time.Time
		if err := rows.Scan(&scope, &key, &old, &newV, &by, &at, &eff); err != nil {
			return nil, err
		}
		var o, n any
		_ = scanJSONB(old, &o)
		_ = scanJSONB(newV, &n)
		out = append(out, map[string]any{"scope": scope, "key": key, "oldValue": o, "newValue": n,
			"changedBy": by, "changedAt": ISO(at), "effectiveAt": ISO(eff)})
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out, rows.Err()
}

// SetTaskWaitReason 记录任务等待原因（等待区域容量/电梯等，对用户与外部可见）。
func (s *Store) SetTaskWaitReason(ctx context.Context, taskID, reason string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.task SET wait_reason=NULLIF($2,'') WHERE id=$1 AND status IN ('wait','dispatch','load','unload')`, taskID, reason)
}

// ClearTaskWaitReason 清除等待原因。
func (s *Store) ClearTaskWaitReason(ctx context.Context, taskID string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.task SET wait_reason=NULL WHERE id=$1 AND wait_reason IS NOT NULL`, taskID)
}

// CreateAlarmRule 新增告警规则（NET-003）。
func (s *Store) CreateAlarmRule(ctx context.Context, in map[string]any, actor string) (*AlarmRule, error) {
	code := strOf(in["code"])
	if code == "" {
		return nil, conflictf("code 必填")
	}
	var id string
	err := s.PG.QueryRow(ctx, `INSERT INTO rcs.alarm_rule (code,name,metric,operator,threshold,duration_sec,level,suppress_sec,escalate_sec,channels,is_enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id::text`,
		code, defaultStr(strOf(in["name"]), code), defaultStr(strOf(in["metric"]), code), defaultStr(strOf(in["operator"]), "gt"),
		numOf(in["threshold"]), intOf(in["durationSec"], 0), defaultStr(strOf(in["level"]), "warn"),
		intOf(in["suppressSec"], 300), intOf(in["escalateSec"], 600),
		strSlice(in["channels"]), boolOf(in["isEnabled"], true)).Scan(&id)
	if err != nil {
		return nil, err
	}
	_ = InsertAudit(ctx, s.PG, actor, "alarm.rule.create", "alarm_rule", id, nil, in, "", "", "")
	list, err := s.ListAlarmRules(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, ErrNotFound
}

// ExportAlarms 导出告警（最多 50000 行，时间范围由 API 校验 ≤90 天）。
func (s *Store) ExportAlarms(ctx context.Context, mapID string, from, to time.Time, levels, statuses []string, limit int) ([]Alarm, error) {
	if limit <= 0 || limit > 50000 {
		limit = 50000
	}
	sql := alarmSelect + ` WHERE ($1='' OR a.map_id::text=$1) AND ($2::timestamptz IS NULL OR a.last_at>=$2)
		AND ($3::timestamptz IS NULL OR a.last_at<=$3) AND ($4::text[] IS NULL OR a.level=ANY($4))
		AND ($5::text[] IS NULL OR a.status=ANY($5)) ORDER BY a.last_at DESC LIMIT $6`
	var fromArg, toArg, levelArg, statusArg any
	if !from.IsZero() {
		fromArg = from
	}
	if !to.IsZero() {
		toArg = to
	}
	if len(levels) > 0 {
		levelArg = levels
	}
	if len(statuses) > 0 {
		statusArg = statuses
	}
	rows, err := s.PG.Query(ctx, sql, mapID, fromArg, toArg, levelArg, statusArg, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alarm
	for rows.Next() {
		a, err := scanAlarm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// GetVehicleStateMapping 返回车型状态映射与最近内部状态（dic)。

type VehicleStateMapping struct {
	VehicleID      string         `json:"vehicleId"`
	Code           string         `json:"code"`
	TypeCode       string         `json:"typeCode"`
	Protocol       string         `json:"protocol"`
	InternalStatus string         `json:"internalStatus"`
	ExternalStatus string         `json:"externalStatus"`
	StateMap       map[string]any `json:"stateMap"`
	UpdatedAt      string         `json:"updatedAt"`
}

func (s *Store) GetVehicleStateMapping(ctx context.Context, vehicleID string) (*VehicleStateMapping, error) {
	var m VehicleStateMapping
	var stateMap []byte
	var updated time.Time
	err := s.PG.QueryRow(ctx, `SELECT v.id::text, v.code, v.type_code, v.protocol, COALESCE(v.internal_status,''), v.status,
		COALESCE(t.state_map,'{}'::jsonb), v.updated_at
		FROM rcs.vehicle v LEFT JOIN rcs.vehicle_type t ON t.code=v.type_code WHERE v.id=$1`, vehicleID).
		Scan(&m.VehicleID, &m.Code, &m.TypeCode, &m.Protocol, &m.InternalStatus, &m.ExternalStatus, &stateMap, &updated)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = scanJSONB(stateMap, &m.StateMap)
	m.UpdatedAt = ISO(updated)
	return &m, nil
}

func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intOf(v any, def int) int {
	if f, ok := toFloat(v); ok {
		return int(f)
	}
	return def
}

func numOf(v any) any {
	if f, ok := toFloat(v); ok {
		return f
	}
	return nil
}

func boolOf(v any, def bool) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func strSlice(v any) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return []string{}
}

func scanIntMapJSON(raw []byte, dst map[int]string) error {
	tmp := map[string]string{}
	if err := scanJSONB(raw, &tmp); err != nil {
		return err
	}
	for k, v := range tmp {
		if n, ok := parseInt(k); ok {
			dst[n] = v
		}
	}
	return nil
}

func scanIntJSON(raw []byte, dst map[string]int) error {
	tmp := map[string]int{}
	if err := scanJSONB(raw, &tmp); err != nil {
		return err
	}
	for k, v := range tmp {
		dst[k] = v
	}
	return nil
}

func parseInt(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func joinComma(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
