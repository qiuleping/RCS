package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Position struct {
	X         float64    `json:"x"`
	Y         float64    `json:"y"`
	Yaw       float64    `json:"yaw"`
	FloorID   int        `json:"floorId"`
	StationID string     `json:"stationId"`
	AreaID    string     `json:"areaId"`
	EdgeID    string     `json:"edgeId,omitempty"`
	At        *time.Time `json:"at,omitempty"`
}

type Vehicle struct {
	ID              string         `json:"id"`
	Code            string         `json:"code"`
	TypeCode        string         `json:"typeCode"`
	TypeName        string         `json:"typeName"`
	MapID           string         `json:"mapId"`
	MapCode         string         `json:"mapCode"`
	SceneID         string         `json:"sceneId"`
	HomeAreaID      string         `json:"homeAreaId"`
	Token           string         `json:"token"`
	Status          string         `json:"status"`
	InternalStatus  string         `json:"internalStatus"`
	Battery         int            `json:"battery"`
	Position        Position       `json:"position"`
	LastHeartbeatAt *time.Time     `json:"lastHeartbeatAt"`
	Lifecycle       string         `json:"lifecycle"`
	Protocol        string         `json:"protocol"`
	ProtocolMeta    map[string]any `json:"protocolMeta"`
	Version         int64          `json:"version"`
	TaskID          *string        `json:"taskId"`
	UpdatedAt       time.Time      `json:"updatedAt"`
}

const vehicleSelect = `
	SELECT v.id::text, v.code, vt.code, vt.name, v.map_id::text, m.code, COALESCE(v.scene_id::text,''),
	       COALESCE(v.home_area_id,''), COALESCE(v.token,''), v.status, COALESCE(v.internal_status,''),
	       COALESCE(v.battery,0), v.position, v.last_heartbeat_at, v.lifecycle, v.protocol, v.protocol_meta,
	       v.version, (SELECT t.id::text FROM rcs.task t WHERE t.vehicle_id=v.id AND t.status IN ('dispatch','load','unload')
	                   ORDER BY t.created_at DESC LIMIT 1), v.updated_at
	FROM rcs.vehicle v
	JOIN rcs.vehicle_type vt ON vt.id = v.type_id
	JOIN rcs.map m ON m.id = v.map_id`

func scanVehicle(row pgx.Row) (*Vehicle, error) {
	var v Vehicle
	var pos []byte
	var meta []byte
	if err := row.Scan(&v.ID, &v.Code, &v.TypeCode, &v.TypeName, &v.MapID, &v.MapCode, &v.SceneID,
		&v.HomeAreaID, &v.Token, &v.Status, &v.InternalStatus, &v.Battery, &pos, &v.LastHeartbeatAt,
		&v.Lifecycle, &v.Protocol, &meta, &v.Version, &v.TaskID, &v.UpdatedAt); err != nil {
		return nil, err
	}
	_ = scanJSONB(pos, &v.Position)
	_ = scanJSONB(meta, &v.ProtocolMeta)
	return &v, nil
}

func (s *Store) ListVehicles(ctx context.Context, mapID string, statuses []string, typeCode, areaID string, floorID int) ([]Vehicle, error) {
	sql := vehicleSelect + ` WHERE v.deleted_at IS NULL AND ($1 = '' OR v.map_id::text = $1)`
	args := []any{mapID}
	if len(statuses) > 0 {
		sql += ` AND v.status = ANY($2)`
		args = append(args, statuses)
	} else {
		sql += ` AND ($2::text[] IS NULL)`
		args = append(args, nil)
	}
	sql += ` AND ($3 = '' OR vt.code = $3) AND ($4 = '' OR v.home_area_id = $4)`
	args = append(args, typeCode, areaID)
	if floorID > 0 {
		sql += ` AND COALESCE((v.position->>'floorId')::int,0) = $5`
		args = append(args, floorID)
	}
	sql += ` ORDER BY v.code`
	rows, err := s.PG.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Vehicle
	for rows.Next() {
		v, err := scanVehicle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// VehiclePageFilter 车辆列表分页筛选（P-01：避免单次返回全量车队）。
type VehiclePageFilter struct {
	MapID    string
	Statuses []string
	TypeCode string
	AreaID   string
	FloorID  int
	Cursor   string
	Limit    int
}

const (
	defaultVehiclePageLimit = 200
	maxVehiclePageLimit     = 200 // 与 /tasks 统一：单页最大 200（P3-01）
)

// ListVehiclesPage keyset 分页（按 code 升序），额外返回总数与下一页游标。
func (s *Store) ListVehiclesPage(ctx context.Context, f VehiclePageFilter) ([]Vehicle, int, bool, string, error) {
	if f.Limit <= 0 {
		f.Limit = defaultVehiclePageLimit
	}
	if f.Limit > maxVehiclePageLimit {
		f.Limit = maxVehiclePageLimit
	}
	where := ` WHERE v.deleted_at IS NULL AND ($1 = '' OR v.map_id::text = $1)`
	args := []any{f.MapID}
	if len(f.Statuses) > 0 {
		where += ` AND v.status = ANY($2)`
		args = append(args, f.Statuses)
	} else {
		where += ` AND ($2::text[] IS NULL)`
		args = append(args, nil)
	}
	where += ` AND ($3 = '' OR vt.code = $3) AND ($4 = '' OR v.home_area_id = $4)`
	args = append(args, f.TypeCode, f.AreaID)
	if f.FloorID > 0 {
		where += fmt.Sprintf(` AND COALESCE((v.position->>'floorId')::int,0) = $%d`, len(args)+1)
		args = append(args, f.FloorID)
	}
	var total int
	if err := s.PG.QueryRow(ctx, `SELECT count(*) FROM rcs.vehicle v
		JOIN rcs.vehicle_type vt ON vt.id = v.type_id JOIN rcs.map m ON m.id = v.map_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, false, "", err
	}
	sql := vehicleSelect + where
	if f.Cursor != "" {
		sql += fmt.Sprintf(` AND v.code > $%d`, len(args)+1)
		args = append(args, f.Cursor)
	}
	sql += fmt.Sprintf(` ORDER BY v.code LIMIT $%d`, len(args)+1)
	args = append(args, f.Limit+1)
	rows, err := s.PG.Query(ctx, sql, args...)
	if err != nil {
		return nil, 0, false, "", err
	}
	defer rows.Close()
	out := make([]Vehicle, 0, f.Limit+1)
	for rows.Next() {
		v, err := scanVehicle(rows)
		if err != nil {
			return nil, 0, false, "", err
		}
		out = append(out, *v)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, "", err
	}
	hasMore := len(out) > f.Limit
	if hasMore {
		out = out[:f.Limit]
	}
	next := ""
	if hasMore && len(out) > 0 {
		next = out[len(out)-1].Code
	}
	return out, total, hasMore, next, nil
}

func (s *Store) GetVehicle(ctx context.Context, id string) (*Vehicle, error) {
	v, err := scanVehicle(s.PG.QueryRow(ctx, vehicleSelect+` WHERE v.id=$1 AND v.deleted_at IS NULL`, id))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	return v, err
}

func (s *Store) GetVehicleByCode(ctx context.Context, code string) (*Vehicle, error) {
	v, err := scanVehicle(s.PG.QueryRow(ctx, vehicleSelect+` WHERE v.code=$1 AND v.deleted_at IS NULL`, code))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	return v, err
}

// VehicleState 是遥测落库的批量项（vgw 周期刷新最新态与心跳）。
type VehicleState struct {
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	Battery int      `json:"battery"`
	Pos     Position `json:"pos"`
}

// BulkUpdateVehicleStates 批量刷新车辆最新位置/状态/心跳，单条 SQL 减少写放大。
// 心跳即在线证据：状态直接跟随网关上报，允许 offline→idle 自动恢复（避免离线成为单向门）。
func (s *Store) BulkUpdateVehicleStates(ctx context.Context, states []VehicleState) error {
	if len(states) == 0 {
		return nil
	}
	raw := marshal(states)
	_, err := s.PG.Exec(ctx, `UPDATE rcs.vehicle v SET position=s.pos, battery=s.battery,
		status = s.status,
		last_heartbeat_at=now(), updated_at=now(), version=v.version+1
		FROM jsonb_to_recordset($1::jsonb) AS s(id uuid, status text, battery int, pos jsonb)
		WHERE v.id=s.id AND v.deleted_at IS NULL`, raw)
	return err
}

// UpdatePosition 高频位置更新（vgw 遥测 -> PG 最新态；轨迹另存）。
func (s *Store) UpdatePosition(ctx context.Context, vehicleID string, pos Position, battery int, status string) error {
	pos.At = timePtr(time.Now())
	_, err := s.PG.Exec(ctx, `UPDATE rcs.vehicle SET position=$2, battery=$3,
		status=$4,
		last_heartbeat_at=now(), updated_at=now(), version=version+1 WHERE id=$1`,
		vehicleID, marshal(pos), battery, status)
	return err
}

// SetVehicleStatus 状态变化时写状态历史（VEH-006/008）。
func (s *Store) SetVehicleStatus(ctx context.Context, vehicleID, status, internal string, battery int, pos *Position) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT status FROM rcs.vehicle WHERE id=$1 FOR UPDATE`, vehicleID).Scan(&old); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE rcs.vehicle SET status=$2, internal_status=NULLIF($3,''), battery=COALESCE($4,battery),
			position=COALESCE($5,position), last_heartbeat_at=now(), updated_at=now(), version=version+1 WHERE id=$1`,
			vehicleID, status, internal, nullableInt(battery), nullablePosition(pos))
		if err != nil {
			return err
		}
		if old != status {
			_, err = tx.Exec(ctx, `INSERT INTO rcs.vehicle_state_history (vehicle_id,status,battery,position) VALUES ($1,$2,$3,$4)`,
				vehicleID, status, nullableInt(battery), nullablePosition(pos))
		}
		return err
	})
}

func (s *Store) InsertVehicleCommand(ctx context.Context, tx pgx.Tx, vehicleID, taskID, command, operator, reason string, payload any) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO rcs.vehicle_command (vehicle_id,task_id,command,payload,state,operator,reason)
		VALUES ($1,NULLIF($2,'')::uuid,$3,$4,'issued',$5,NULLIF($6,'')) RETURNING id::text`,
		vehicleID, taskID, command, marshal(payload), operator, reason).Scan(&id)
	return id, err
}

// SetVehicleCommandState 指令三态落库（issued→acked/failed，VEH-007 判据 1）。
func (s *Store) SetVehicleCommandState(ctx context.Context, commandID, state, errMsg string) error {
	if commandID == "" {
		return nil
	}
	_, err := s.PG.Exec(ctx, `UPDATE rcs.vehicle_command SET state=$2, error=NULLIF($3,''), finished_at=now()
		WHERE id=$1`, commandID, state, errMsg)
	return err
}

func nullableInt(v int) any {
	if v <= 0 {
		return nil
	}
	return v
}

func nullablePosition(p *Position) any {
	if p == nil {
		return nil
	}
	return marshal(p)
}

func timePtr(t time.Time) *time.Time { return &t }

// Candidate 是派单候选（宿主已做硬约束过滤，algorithm-contracts 3.1）。
type Candidate struct {
	VehicleID   string
	Code        string
	TypeCode    string
	Status      string
	Battery     int
	Position    Position
	Token       string
	QueueLen    int
	IdleSince   time.Time
	LiftCapable bool
	Actions     []string
}

func (s *Store) DispatchCandidates(ctx context.Context, mapID, machineType, token string, requiredActions []string, limit int) ([]Candidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.PG.Query(ctx, `
		SELECT v.id::text, v.code, vt.code, v.status, COALESCE(v.battery,0), v.position, COALESCE(v.token,''),
		       (SELECT count(*) FROM rcs.task t WHERE t.vehicle_id=v.id AND t.status IN ('wait','dispatch','load','unload')),
		       COALESCE(v.updated_at, now()), vt.lift_capable, vt.actions
		FROM rcs.vehicle v JOIN rcs.vehicle_type vt ON vt.id=v.type_id
		WHERE v.map_id=$1 AND v.deleted_at IS NULL AND v.status IN ('idle','work','charging','transition')
		  AND ($2 = '' OR vt.code = $2) AND ($3 = '' OR v.token = $3)
		ORDER BY v.code LIMIT $4`, mapID, machineType, token, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var pos []byte
		var actions []string
		if err := rows.Scan(&c.VehicleID, &c.Code, &c.TypeCode, &c.Status, &c.Battery, &pos, &c.Token,
			&c.QueueLen, &c.IdleSince, &c.LiftCapable, &actions); err != nil {
			return nil, err
		}
		_ = scanJSONB(pos, &c.Position)
		c.Actions = actions
		out = append(out, c)
	}
	return out, rows.Err()
}
