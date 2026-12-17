package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/qiuleping/RCS/internal/space"
)

type MapSummary struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
	CurrentVersionNo int       `json:"currentVersionNo"`
	Floors           int       `json:"floors"`
	StationCount     int       `json:"stationCount"`
	EdgeCount        int       `json:"edgeCount"`
	AreaCount        int       `json:"areaCount"`
	LocationCount    int       `json:"locationCount"`
	VehicleCount     int       `json:"vehicleCount"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type VersionSummary struct {
	VersionNo      *int       `json:"versionNo"`
	PublishedBy    string     `json:"publishedBy"`
	PublishedAt    *time.Time `json:"publishedAt"`
	ChangeSummary  string     `json:"changeSummary"`
	Validation     any        `json:"validation"`
	StationCount   int        `json:"stationCount"`
	SnapshotSha256 string     `json:"snapshotSha256"`
	Current        bool       `json:"current"`
	Draft          bool       `json:"draft,omitempty"`
}

type AffectedVehicle struct {
	VehicleID string `json:"vehicleId"`
	Code      string `json:"code"`
	Reason    string `json:"reason"`
}

type AffectedTask struct {
	TaskID    string `json:"taskId"`
	ExtTaskID string `json:"extTaskId"`
	Action    string `json:"action"` // replan / fail
	Reason    string `json:"reason"`
}

type PublishAffected struct {
	Vehicles []AffectedVehicle `json:"vehicles"`
	Tasks    []AffectedTask    `json:"tasks"`
}

type PublishResult struct {
	VersionNo        int             `json:"versionNo"`
	DraftVersion     int64           `json:"draftVersion"`
	PublishedAt      string          `json:"publishedAt"`
	AffectedVehicles int             `json:"affectedVehicles"`
	AffectedTasks    int             `json:"affectedTasks"`
	Affected         PublishAffected `json:"affected"`
	Validation       map[string]int  `json:"validation"`
}

func (s *Store) ListMaps(ctx context.Context) ([]MapSummary, error) {
	rows, err := s.PG.Query(ctx, `
		SELECT m.id::text, m.code, m.name, m.status, COALESCE(mv.version_no, 0),
		       (SELECT count(*) FROM rcs.map_floor f WHERE f.map_id = m.id),
		       m.station_count, m.edge_count, m.area_count, m.location_count,
		       (SELECT count(*) FROM rcs.vehicle v WHERE v.map_id = m.id AND v.deleted_at IS NULL),
		       m.updated_at
		FROM rcs.map m LEFT JOIN rcs.map_version mv ON mv.id = m.current_version_id
		WHERE m.deleted_at IS NULL ORDER BY m.code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MapSummary
	for rows.Next() {
		var m MapSummary
		if err := rows.Scan(&m.ID, &m.Code, &m.Name, &m.Status, &m.CurrentVersionNo, &m.Floors,
			&m.StationCount, &m.EdgeCount, &m.AreaCount, &m.LocationCount, &m.VehicleCount, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetMap(ctx context.Context, id string) (*MapSummary, error) {
	var m MapSummary
	err := s.PG.QueryRow(ctx, `
		SELECT m.id::text, m.code, m.name, m.status, COALESCE(mv.version_no, 0),
		       (SELECT count(*) FROM rcs.map_floor f WHERE f.map_id = m.id),
		       m.station_count, m.edge_count, m.area_count, m.location_count,
		       (SELECT count(*) FROM rcs.vehicle v WHERE v.map_id = m.id AND v.deleted_at IS NULL),
		       m.updated_at
		FROM rcs.map m LEFT JOIN rcs.map_version mv ON mv.id = m.current_version_id
		WHERE m.id = $1 AND m.deleted_at IS NULL`, id).
		Scan(&m.ID, &m.Code, &m.Name, &m.Status, &m.CurrentVersionNo, &m.Floors,
			&m.StationCount, &m.EdgeCount, &m.AreaCount, &m.LocationCount, &m.VehicleCount, &m.UpdatedAt)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	return &m, err
}

func (s *Store) GetMapByCode(ctx context.Context, code string) (*MapSummary, error) {
	var id string
	err := s.PG.QueryRow(ctx, `SELECT id::text FROM rcs.map WHERE code = $1 AND deleted_at IS NULL`, code).Scan(&id)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetMap(ctx, id)
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// DraftGraph 从规范化草稿表构建可编辑图（runtime 只读发布快照）。
func (s *Store) DraftGraph(ctx context.Context, mapID string) (*space.Graph, int64, error) {
	return loadGraph(ctx, s.PG, mapID)
}

func (s *Store) PublishedGraph(ctx context.Context, mapID string) (*space.Graph, int, error) {
	var versionNo int
	var snapshot []byte
	err := s.PG.QueryRow(ctx, `
		SELECT mv.version_no, mv.snapshot
		FROM rcs.map m JOIN rcs.map_version mv ON mv.id = m.current_version_id
		WHERE m.id = $1`, mapID).Scan(&versionNo, &snapshot)
	if pgErrNotFound(err) {
		g, _, derr := s.DraftGraph(ctx, mapID)
		return g, 0, derr
	}
	if err != nil {
		return nil, 0, err
	}
	var code string
	_ = s.PG.QueryRow(ctx, `SELECT code FROM rcs.map WHERE id=$1`, mapID).Scan(&code)
	g, err := space.ParseSnapshot(snapshot, mapID, code, versionNo)
	return g, versionNo, err
}

func loadGraph(ctx context.Context, q queryer, mapID string) (*space.Graph, int64, error) {
	g := &space.Graph{MapID: mapID}
	var draftVersion int64
	var code string
	if err := q.QueryRow(ctx, `SELECT code, draft_version FROM rcs.map WHERE id=$1 AND deleted_at IS NULL`, mapID).Scan(&code, &draftVersion); err != nil {
		if pgErrNotFound(err) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	g.MapCode = code

	rows, err := q.Query(ctx, `SELECT floor_id,name,z_index,origin_x::float8,origin_y::float8 FROM rcs.map_floor WHERE map_id=$1 ORDER BY floor_id`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var f space.Floor
		if err := rows.Scan(&f.FloorID, &f.Name, &f.ZIndex, &f.OriginX, &f.OriginY); err != nil {
			rows.Close()
			return nil, 0, err
		}
		g.Floors = append(g.Floors, f)
	}
	rows.Close()

	rows, err = q.Query(ctx, `SELECT area_id,floor_id,name,COALESCE(parent_area_id,''),boundary,capacity,state,
		COALESCE(state_reason,''),state_changed_at,COALESCE(state_changed_by,''),allowed_vehicle_types
		FROM rcs.map_area WHERE map_id=$1 ORDER BY floor_id,area_id`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var a space.Area
		var boundary []byte
		var changedAt *time.Time
		if err := rows.Scan(&a.AreaID, &a.FloorID, &a.Name, &a.ParentAreaID, &boundary, &a.Capacity, &a.State,
			&a.StateReason, &changedAt, &a.StateChangedBy, &a.AllowedVehicleTypes); err != nil {
			rows.Close()
			return nil, 0, err
		}
		_ = scanJSONB(boundary, &a.Boundary)
		if changedAt != nil {
			a.StateChangedAt = ISO(*changedAt)
		}
		g.Areas = append(g.Areas, a)
	}
	rows.Close()

	rows, err = q.Query(ctx, `SELECT station_id,floor_id,COALESCE(area_id,''),type,x::float8,y::float8,COALESCE(yaw,0)::float8,
		COALESCE(elevator_id,''),COALESCE(location_id,''),attrs FROM rcs.map_station WHERE map_id=$1 ORDER BY floor_id,station_id`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var st space.Station
		var attrs []byte
		if err := rows.Scan(&st.StationID, &st.FloorID, &st.AreaID, &st.Type, &st.X, &st.Y, &st.Yaw,
			&st.ElevatorID, &st.LocationID, &attrs); err != nil {
			rows.Close()
			return nil, 0, err
		}
		_ = scanJSONB(attrs, &st.Attrs)
		g.Stations = append(g.Stations, st)
	}
	rows.Close()

	rows, err = q.Query(ctx, `SELECT edge_id,from_station,to_station,direction,length_m::float8,COALESCE(max_speed,0)::float8,
		road_class,cost_weight::float8,allowed_vehicle_types,speed_by_type,attrs FROM rcs.map_edge WHERE map_id=$1 ORDER BY edge_id`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var e space.Edge
		var speedBy []byte
		var attrs []byte
		if err := rows.Scan(&e.EdgeID, &e.FromStation, &e.ToStation, &e.Direction, &e.LengthM, &e.MaxSpeed,
			&e.RoadClass, &e.CostWeight, &e.AllowedVehicleTypes, &speedBy, &attrs); err != nil {
			rows.Close()
			return nil, 0, err
		}
		_ = scanJSONB(speedBy, &e.SpeedByType)
		_ = scanJSONB(attrs, &e.Attrs)
		g.Edges = append(g.Edges, e)
	}
	rows.Close()

	rows, err = q.Query(ctx, `SELECT location_id,station_id,COALESCE(area_id,''),COALESCE(floor_id,0),status,
		COALESCE(lock_reason,''),version,updated_at FROM rcs.map_location WHERE map_id=$1 ORDER BY location_id`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var l space.Location
		var updated time.Time
		if err := rows.Scan(&l.LocationID, &l.StationID, &l.AreaID, &l.FloorID, &l.Status, &l.LockReason, &l.Version, &updated); err != nil {
			rows.Close()
			return nil, 0, err
		}
		l.UpdatedAt = ISO(updated)
		g.Locations = append(g.Locations, l)
	}
	rows.Close()

	rows, err = q.Query(ctx, `SELECT e.id::text,e.code,e.served_floors,e.capacity,COALESCE(e.current_floor,0),
		COALESCE(e.door_state,'closed'),COALESCE(e.direction,'idle'),e.state,
		COALESCE(r.comm_state, CASE WHEN e.state IN ('offline','fault') THEN e.state ELSE 'online' END),e.timeout_config
		FROM rcs.elevator e
		LEFT JOIN rcs.resource r ON r.map_id=e.map_id AND r.type='elevator' AND r.code=e.code
		WHERE e.map_id=$1 ORDER BY e.code`, mapID)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var e space.Elevator
		var timeout []byte
		if err := rows.Scan(&e.ID, &e.Code, &e.ServedFloors, &e.Capacity, &e.CurrentFloor, &e.DoorState,
			&e.Direction, &e.State, &e.CommState, &timeout); err != nil {
			rows.Close()
			return nil, 0, err
		}
		_ = scanJSONB(timeout, &e.TimeoutConfig)
		e.HallStations = map[string]string{}
		e.InsideStations = map[string]string{}
		e.Phase = phaseOf(e.State)
		g.Elevators = append(g.Elevators, e)
	}
	rows.Close()
	for i := range g.Elevators {
		ev := &g.Elevators[i]
		for _, st := range g.Stations {
			if st.ElevatorID != ev.ID {
				continue
			}
			key := strconv.Itoa(st.FloorID)
			switch st.Type {
			case "elevator_hall":
				ev.HallStations[key] = st.StationID
				if ev.HallStation == "" {
					ev.HallStation = st.StationID
				}
			case "elevator_inside":
				ev.InsideStations[key] = st.StationID
				if ev.InsideStation == "" {
					ev.InsideStation = st.StationID
				}
			}
		}
	}
	return space.Build(g), draftVersion, nil
}

func phaseOf(state string) string {
	switch state {
	case "running":
		return "door_close"
	case "door_open":
		return "door_open"
	case "fault":
		return "call"
	default:
		// idle 等非乘梯状态不属于七阶段，返回空值避免误报 call（D-14）。
		return ""
	}
}

// SaveDraft 以乐观锁整体替换草稿（PUT /maps/{id}/graph）。
func (s *Store) SaveDraft(ctx context.Context, mapID string, expected int64, g *space.Graph) (int64, error) {
	var newVersion int64
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var current int64
		if err := tx.QueryRow(ctx, `SELECT draft_version FROM rcs.map WHERE id=$1 FOR UPDATE`, mapID).Scan(&current); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if current != expected {
			return &VersionConflictError{Current: current}
		}
		for _, table := range []string{"map_edge", "map_location", "map_station", "map_area", "map_floor"} {
			if _, err := tx.Exec(ctx, `DELETE FROM rcs.`+table+` WHERE map_id=$1`, mapID); err != nil {
				return err
			}
		}
		for _, f := range g.Floors {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_floor (map_id,floor_id,name,origin_x,origin_y,z_index)
				VALUES ($1,$2,$3,$4,$5,$6)`, mapID, f.FloorID, f.Name, f.OriginX, f.OriginY, f.ZIndex); err != nil {
				return err
			}
		}
		for _, a := range g.Areas {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_area (map_id,area_id,floor_id,name,parent_area_id,boundary,capacity,state,state_reason,state_changed_at,state_changed_by,allowed_vehicle_types)
				VALUES ($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,NULLIF($9,''),$10,NULLIF($11,''),$12)`,
				mapID, a.AreaID, a.FloorID, a.Name, a.ParentAreaID, marshal(a.Boundary), a.Capacity, defaultStr(a.State, "normal"),
				a.StateReason, nilTime(a.StateChangedAt), a.StateChangedBy, a.AllowedVehicleTypes); err != nil {
				return err
			}
		}
		for _, st := range g.Stations {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_station (map_id,station_id,floor_id,area_id,type,x,y,yaw,elevator_id,location_id,attrs)
				VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,$7,$8,NULLIF($9,''),NULLIF($10,''),$11)`,
				mapID, st.StationID, st.FloorID, st.AreaID, st.Type, st.X, st.Y, st.Yaw, st.ElevatorID, st.LocationID, marshal(st.Attrs)); err != nil {
				return err
			}
		}
		for _, e := range g.Edges {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_edge (map_id,edge_id,from_station,to_station,direction,length_m,max_speed,road_class,cost_weight,allowed_vehicle_types,speed_by_type,attrs)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
				mapID, e.EdgeID, e.FromStation, e.ToStation, e.Direction, e.LengthM, nullableFloat(e.MaxSpeed), e.RoadClass,
				e.CostWeight, e.AllowedVehicleTypes, marshal(e.SpeedByType), marshal(e.Attrs)); err != nil {
				return err
			}
		}
		for _, l := range g.Locations {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_location (map_id,location_id,station_id,area_id,floor_id,status,lock_reason,version,updated_at)
				VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,NULLIF($7,''),$8,now())`,
				mapID, l.LocationID, l.StationID, l.AreaID, l.FloorID, defaultStr(l.Status, "free"), l.LockReason, l.Version); err != nil {
				return err
			}
		}
		stats := g.ComputeStats()
		if err := tx.QueryRow(ctx, `UPDATE rcs.map SET station_count=$2, edge_count=$3, area_count=$4, location_count=$5,
			draft_version=draft_version+1, updated_at=now() WHERE id=$1 RETURNING draft_version`,
			mapID, stats.StationCount, stats.EdgeCount, stats.AreaCount, stats.LocationCount).Scan(&newVersion); err != nil {
			return err
		}
		return nil
	})
	return newVersion, err
}

func defaultStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func nullableFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

func nilTime(iso string) any {
	if iso == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return nil
	}
	return t
}

// Versions 返回版本列表；草稿作为首行（versionNo=null）。
func (s *Store) Versions(ctx context.Context, mapID string) ([]VersionSummary, error) {
	g, draftVersion, err := s.DraftGraph(ctx, mapID)
	if err != nil {
		return nil, err
	}
	out := []VersionSummary{{
		VersionNo: nil, PublishedBy: "—", ChangeSummary: fmt.Sprintf("草稿 v%d（未发布）", draftVersion),
		Validation: map[string]int{"blocking": 0, "warnings": 0}, StationCount: len(g.Stations), Current: false, Draft: true,
	}}
	rows, err := s.PG.Query(ctx, `SELECT version_no,published_by,published_at,COALESCE(change_summary,''),validation,
		station_count,snapshot_sha256, (id = (SELECT current_version_id FROM rcs.map WHERE id=$1))
		FROM rcs.map_version WHERE map_id=$1 ORDER BY version_no DESC`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v VersionSummary
		var versionNo int
		var publishedAt time.Time
		var validation []byte
		if err := rows.Scan(&versionNo, &v.PublishedBy, &publishedAt, &v.ChangeSummary, &validation, &v.StationCount, &v.SnapshotSha256, &v.Current); err != nil {
			return nil, err
		}
		v.VersionNo = &versionNo
		v.PublishedAt = &publishedAt
		_ = scanJSONB(validation, &v.Validation)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Publish 生成不可变快照并热切换（MAP-003/009）。
func (s *Store) Publish(ctx context.Context, mapID, note string, force bool, actor, ip, ua string) (*PublishResult, error) {
	var result *PublishResult
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		// 锁地图行，保证版本号唯一
		if _, err := tx.Exec(ctx, `SELECT id FROM rcs.map WHERE id=$1 FOR UPDATE`, mapID); err != nil {
			return err
		}
		g, draftVersion, err := loadGraph(ctx, tx, mapID)
		if err != nil {
			return err
		}
		validation := ValidateGraph(g)
		if len(validation.Blocking) > 0 {
			return &PublishValidationError{Blocking: validation.Blocking, Warnings: validation.Warnings}
		}
		if len(validation.Warnings) > 0 && !force {
			return &PublishValidationError{Warnings: validation.Warnings}
		}
		var nextNo int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version_no),0)+1 FROM rcs.map_version WHERE map_id=$1`, mapID).Scan(&nextNo); err != nil {
			return err
		}
		raw, err := json.Marshal(g)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		stats := g.ComputeStats()
		var versionID string
		if err := tx.QueryRow(ctx, `INSERT INTO rcs.map_version
			(map_id,version_no,snapshot,snapshot_sha256,floor_count,station_count,edge_count,area_count,location_count,validation,change_summary,published_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id::text`,
			mapID, nextNo, raw, hex.EncodeToString(sum[:]), stats.FloorCount, stats.StationCount, stats.EdgeCount,
			stats.AreaCount, stats.LocationCount, marshal(map[string]any{"blocking": validation.Blocking, "warnings": validation.Warnings}),
			defaultStr(note, "未填写变更摘要"), actor).Scan(&versionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.map SET current_version_id=$2, status='published', station_count=$3, edge_count=$4,
			area_count=$5, location_count=$6, updated_at=now() WHERE id=$1`,
			mapID, versionID, stats.StationCount, stats.EdgeCount, stats.AreaCount, stats.LocationCount); err != nil {
			return err
		}
		affected := PublishAffected{Vehicles: []AffectedVehicle{}, Tasks: []AffectedTask{}}
		vrows, verr := tx.Query(ctx, `SELECT id::text, code FROM rcs.vehicle
			WHERE map_id=$1 AND status IN ('work','transition') AND deleted_at IS NULL ORDER BY code`, mapID)
		if verr != nil {
			return verr
		}
		for vrows.Next() {
			var v AffectedVehicle
			if err := vrows.Scan(&v.VehicleID, &v.Code); err != nil {
				vrows.Close()
				return err
			}
			v.Reason = "地图发布后需重新规划或待命"
			affected.Vehicles = append(affected.Vehicles, v)
		}
		vrows.Close()

		stationSet := make(map[string]bool, len(g.Stations))
		for _, st := range g.Stations {
			stationSet[st.StationID] = true
		}
		trows, terr := tx.Query(ctx, `SELECT t.id::text, t.ext_task_id, COALESCE(t.current_station,''),
			COALESCE((SELECT a.station_id FROM rcs.task_action a WHERE a.task_id=t.id ORDER BY a.seq DESC LIMIT 1),'')
			FROM rcs.task t WHERE t.map_id=$1 AND t.status IN ('dispatch','load','unload') ORDER BY t.created_at`, mapID)
		if terr != nil {
			return terr
		}
		for trows.Next() {
			var task AffectedTask
			var current, last string
			if err := trows.Scan(&task.TaskID, &task.ExtTaskID, &current, &last); err != nil {
				trows.Close()
				return err
			}
			if (current != "" && !stationSet[current]) || (last != "" && !stationSet[last]) {
				task.Action = "fail"
				task.Reason = "目标站点不存在"
			} else {
				task.Action = "replan"
				task.Reason = "地图发布，需重新规划当前路径"
			}
			affected.Tasks = append(affected.Tasks, task)
		}
		trows.Close()

		affectedVehicles, affectedTasks := len(affected.Vehicles), len(affected.Tasks)
		now := time.Now()
		if err := InsertAudit(ctx, tx, actor, "map.publish", "map", mapID, nil,
			map[string]any{"versionNo": nextNo, "stationCount": stats.StationCount, "draftVersion": draftVersion}, note, ip, ua); err != nil {
			return err
		}
		payload := map[string]any{
			"eventId": "evt-" + strconv.FormatInt(now.UnixNano(), 36), "type": "map.published", "version": 1,
			"occurredAt": ISO(now), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"mapId": mapID, "versionNo": nextNo, "affectedVehicles": affectedVehicles, "affectedTasks": affectedTasks},
		}
		if err := InsertOutbox(ctx, tx, payload["eventId"].(string), "ev:map", mapID, payload); err != nil {
			return err
		}
		result = &PublishResult{VersionNo: nextNo, DraftVersion: draftVersion, PublishedAt: ISO(now), AffectedVehicles: affectedVehicles,
			AffectedTasks: affectedTasks, Affected: affected,
			Validation: map[string]int{"blocking": len(validation.Blocking), "warnings": len(validation.Warnings)}}
		return nil
	})
	return result, err
}

// Rollback 回滚到指定版本（切 current_version_id，发布记录保留）。
func (s *Store) Rollback(ctx context.Context, mapID string, versionNo int, actor, ip, ua string) (map[string]any, error) {
	var affected int
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var versionID string
		var stats [4]int
		if err := tx.QueryRow(ctx, `SELECT id::text, station_count, edge_count, area_count, location_count FROM rcs.map_version WHERE map_id=$1 AND version_no=$2`,
			mapID, versionNo).Scan(&versionID, &stats[0], &stats[1], &stats[2], &stats[3]); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.map SET current_version_id=$2, status='published', station_count=$3, edge_count=$4, area_count=$5, location_count=$6, updated_at=now() WHERE id=$1`,
			mapID, versionID, stats[0], stats[1], stats[2], stats[3]); err != nil {
			return err
		}
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM rcs.vehicle WHERE map_id=$1 AND status IN ('work','transition')`, mapID).Scan(&affected)
		if err := InsertAudit(ctx, tx, actor, "map.rollback", "map", mapID, nil, map[string]any{"versionNo": versionNo}, "回滚到历史版本", ip, ua); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + strconv.FormatInt(time.Now().UnixNano(), 36), "type": "map.published", "version": 1,
			"occurredAt": ISO(time.Now()), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"mapId": mapID, "versionNo": versionNo, "affectedVehicles": affected, "rolledBack": true}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:map", mapID, ev)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"mapId": mapID, "versionNo": versionNo, "rolledBackAt": NowISO(), "affectedVehicles": affected}, nil
}
