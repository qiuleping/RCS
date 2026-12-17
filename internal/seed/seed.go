package seed

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/qiuleping/RCS/internal/space"
)

//go:embed demo.json
var demoJSON []byte

type Demo struct {
	Maps         []DemoMap              `json:"maps"`
	Scenes       []DemoScene            `json:"scenes"`
	VehicleTypes []DemoVehicleType      `json:"vehicleTypes"`
	Graphs       map[string]space.Graph `json:"graphs"`
	Vehicles     []DemoVehicle          `json:"vehicles"`
	Tasks        []DemoTask             `json:"tasks"`
	Alarms       []DemoAlarm            `json:"alarms"`
	Rules        []DemoRule             `json:"rules"`
}

type DemoMap struct {
	ID           string   `json:"id"`
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	SceneIDs     []string `json:"sceneIds"`
	Floors       int      `json:"floors"`
	Base         int      `json:"base"`
	VehicleCount int      `json:"vehicleCount"`
}

type DemoScene struct {
	ID         string   `json:"id"`
	Code       string   `json:"code"`
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	MapIDs     []string `json:"mapIds"`
	AreaIDs    []string `json:"areaIds"`
	ExtClients []string `json:"extClients"`
}

type DemoVehicleType struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Actions     []string `json:"actions"`
	MaxSpeedMPS float64  `json:"maxSpeedMps"`
	PayloadKG   int      `json:"payloadKg"`
}

type DemoVehicle struct {
	ID             string         `json:"id"`
	Code           string         `json:"code"`
	TypeCode       string         `json:"typeCode"`
	MapID          string         `json:"mapId"`
	SceneID        string         `json:"sceneId"`
	HomeAreaID     string         `json:"homeAreaId"`
	Token          string         `json:"token"`
	Status         string         `json:"status"`
	InternalStatus string         `json:"internalStatus"`
	Battery        int            `json:"battery"`
	Position       map[string]any `json:"position"`
	LastHeartbeat  string         `json:"lastHeartbeatAt"`
	Lifecycle      string         `json:"lifecycle"`
	Protocol       string         `json:"protocol"`
	ProtocolMeta   map[string]any `json:"protocolMeta"`
	Version        int64          `json:"version"`
}

type DemoAction struct {
	Seq        int            `json:"seq"`
	Type       string         `json:"type"`
	Station    string         `json:"station"`
	Layer      int            `json:"layer"`
	Status     string         `json:"status"`
	Params     map[string]any `json:"params"`
	StartedAt  string         `json:"startedAt"`
	FinishedAt string         `json:"finishedAt"`
}

type DemoEvent struct {
	Seq      int     `json:"seq"`
	From     *string `json:"from"`
	To       string  `json:"to"`
	Source   string  `json:"source"`
	Operator string  `json:"operator"`
	At       string  `json:"at"`
	Reason   string  `json:"reason"`
}

type DemoTask struct {
	ID                   string         `json:"id"`
	ClientID             string         `json:"clientId"`
	ExtTaskID            string         `json:"extTaskId"`
	SceneID              string         `json:"sceneId"`
	MapID                string         `json:"mapId"`
	Type                 string         `json:"type"`
	Priority             string         `json:"priority"`
	Status               string         `json:"status"`
	StatusSeq            int            `json:"statusSeq"`
	VehicleCode          string         `json:"vehicleCode"`
	RequestedVehicleCode string         `json:"requestedVehicleCode"`
	MachineType          string         `json:"machineType"`
	Token                string         `json:"token"`
	CarrierNos           []string       `json:"carrierNos"`
	Origin               string         `json:"origin"`
	WaitReason           string         `json:"waitReason"`
	FailReason           string         `json:"failReason"`
	CurrentStation       string         `json:"currentStation"`
	CurrentLayer         int            `json:"currentLayer"`
	CreatedAt            string         `json:"createdAt"`
	DispatchedAt         string         `json:"dispatchedAt"`
	StartedAt            string         `json:"startedAt"`
	FinishedAt           string         `json:"finishedAt"`
	Version              int64          `json:"version"`
	Actions              []DemoAction   `json:"actions"`
	Timeline             []DemoEvent    `json:"timeline"`
	ExtPayload           map[string]any `json:"extPayload"`
}

type DemoAlarm struct {
	ID          string         `json:"id"`
	RuleID      string         `json:"ruleId"`
	Level       string         `json:"level"`
	ObjectType  string         `json:"objectType"`
	ObjectID    string         `json:"objectId"`
	TaskID      string         `json:"taskId"`
	Title       string         `json:"title"`
	Detail      string         `json:"detail"`
	Status      string         `json:"status"`
	FirstAt     string         `json:"firstAt"`
	LastAt      string         `json:"lastAt"`
	Count       int            `json:"count"`
	AckedBy     string         `json:"ackedBy"`
	AckedAt     string         `json:"ackedAt"`
	ClosedBy    string         `json:"closedBy"`
	ClosedAt    string         `json:"closedAt"`
	CloseReason string         `json:"closeReason"`
	MapID       string         `json:"mapId"`
	Logs        []DemoAlarmLog `json:"logs"`
	Notify      []DemoNotify   `json:"notify"`
}

type DemoAlarmLog struct {
	Action   string         `json:"action"`
	Operator string         `json:"operator"`
	At       string         `json:"at"`
	Detail   map[string]any `json:"detail"`
}

type DemoNotify struct {
	Channel   string `json:"channel"`
	Type      string `json:"type"`
	State     string `json:"state"`
	Attempts  int    `json:"attempts"`
	LastError string `json:"lastError"`
	SentAt    string `json:"sentAt"`
}

type DemoRule struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Metric      string   `json:"metric"`
	Operator    string   `json:"operator"`
	Threshold   float64  `json:"threshold"`
	DurationSec int      `json:"durationSec"`
	Level       string   `json:"level"`
	SuppressSec int      `json:"suppressSec"`
	EscalateSec *int     `json:"escalateSec"`
	Channels    []string `json:"channels"`
	IsEnabled   bool     `json:"isEnabled"`
}

type Runner struct {
	PG     *pgxpool.Pool
	Logger *slog.Logger
	Env    string
}

func New(pg *pgxpool.Pool, logger *slog.Logger, env string) *Runner {
	return &Runner{PG: pg, Logger: logger, Env: env}
}

func (r *Runner) Run(ctx context.Context) error {
	var demo Demo
	if err := json.Unmarshal(demoJSON, &demo); err != nil {
		return fmt.Errorf("解析演示数据失败: %w", err)
	}
	force := os.Getenv("RCS_SEED_FORCE") == "1"
	var count int
	if err := r.PG.QueryRow(ctx, `SELECT count(*) FROM rcs.map`).Scan(&count); err != nil {
		return err
	}
	if count > 0 && !force {
		r.Logger.Info("数据库已有地图，跳过种子（如需重置：RCS_SEED_FORCE=1 go run ./cmd/rcs-seed）", "maps", count)
		return nil
	}
	tx, err := r.PG.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if force {
		if _, err := tx.Exec(ctx, `TRUNCATE rcs.map, rcs.map_version, rcs.map_floor, rcs.map_area, rcs.map_station, rcs.map_edge,
			rcs.map_location, rcs.map_point_mapping, rcs.scene, rcs.vehicle_type, rcs.vehicle, rcs.task, rcs.alarm,
			rcs.resource, rcs.elevator, rcs.charging_session, rcs.resource_occupancy CASCADE`); err != nil {
			return err
		}
	}
	ids := &idMaps{
		Scene: map[string]string{}, Type: map[string]string{}, Vehicle: map[string]string{},
		Task: map[string]string{}, Rule: map[string]string{}, Elevator: map[string]string{},
	}
	for _, t := range demo.VehicleTypes {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO rcs.vehicle_type (code,name,payload_kg,max_speed_mps,lift_capable,actions)
			VALUES ($1,$2,$3,$4,false,$5)
			ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name, payload_kg=EXCLUDED.payload_kg,
				max_speed_mps=EXCLUDED.max_speed_mps, actions=EXCLUDED.actions RETURNING id::text`,
			t.Code, t.Name, t.PayloadKG, t.MaxSpeedMPS, t.Actions).Scan(&id); err != nil {
			return fmt.Errorf("插入车型 %s: %w", t.Code, err)
		}
		ids.Type[t.Code] = id
	}
	for _, s := range demo.Scenes {
		mapUUIDs := make([]string, 0, len(s.MapIDs))
		for _, m := range s.MapIDs {
			mapUUIDs = append(mapUUIDs, mapUUID(m))
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO rcs.scene (code,name,status,map_ids,area_ids,vehicle_type_ids,ext_client_ids)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name
			RETURNING id::text`, s.Code, s.Name, s.Status, mapUUIDs, s.AreaIDs, allTypeIDs(ids), s.ExtClients).Scan(&id); err != nil {
			return fmt.Errorf("插入场景 %s: %w", s.Code, err)
		}
		ids.Scene[s.ID] = id
	}
	for _, m := range demo.Maps {
		if err := r.insertMap(ctx, tx, &demo, m, ids); err != nil {
			return fmt.Errorf("插入地图 %s: %w", m.Code, err)
		}
	}
	primary := primaryMapID(&demo)
	mapCodes := map[string]string{}
	for _, m := range demo.Maps {
		mapCodes[m.ID] = m.Code
	}
	// 原型中不同地图复用 AGV-001 这类现场编码，而 data-model 要求 vehicle.code 全局唯一，
	// 因此非主地图的车辆编码加上地图前缀（如 LINE-A-AGV-001）。
	vcode := func(mapID, code string) string {
		if mapID == primary || code == "" {
			return code
		}
		return mapCodes[mapID] + "-" + code
	}
	ids.vcode = vcode
	// (client_id, ext_task_id) 全局唯一：非主地图的任务外部编码加地图前缀，避免种子静默丢行（D-13）。
	tcode := func(mapID, ext string) string {
		if mapID == primary || ext == "" {
			return ext
		}
		return mapCodes[mapID] + "-" + ext
	}
	ids.tcode = tcode
	for _, v := range demo.Vehicles {
		mapID := mapUUID(v.MapID)
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO rcs.vehicle (code,type_id,map_id,scene_id,home_area_id,token,status,internal_status,
			battery,position,last_heartbeat_at,lifecycle,protocol,protocol_meta,version)
			VALUES ($1,$2,$3,NULLIF($4,'')::uuid,NULLIF($5,''),NULLIF($6,''),$7,NULLIF($8,''),$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (code) DO UPDATE SET map_id=EXCLUDED.map_id, status=EXCLUDED.status, position=EXCLUDED.position,
				battery=EXCLUDED.battery, last_heartbeat_at=EXCLUDED.last_heartbeat_at, lifecycle=EXCLUDED.lifecycle RETURNING id::text`,
			vcode(v.MapID, v.Code), ids.Type[v.TypeCode], mapID, ids.Scene[v.SceneID], v.HomeAreaID, v.Token, v.Status, v.InternalStatus,
			v.Battery, jsonBytes(v.Position), time.Now(), seedLifecycle(v),
			defStr(v.Protocol, "private-http"), jsonBytes(v.ProtocolMeta), v.Version).Scan(&id)
		if err != nil {
			return fmt.Errorf("插入车辆 %s: %w", v.Code, err)
		}
		ids.Vehicle[v.MapID+"|"+v.Code] = id
	}
	for _, rule := range demo.Rules {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO rcs.alarm_rule (code,name,metric,operator,threshold,duration_sec,level,suppress_sec,escalate_sec,channels,is_enabled)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
			ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name, metric=EXCLUDED.metric, operator=EXCLUDED.operator,
				threshold=EXCLUDED.threshold, duration_sec=EXCLUDED.duration_sec, level=EXCLUDED.level,
				suppress_sec=EXCLUDED.suppress_sec, escalate_sec=EXCLUDED.escalate_sec, channels=EXCLUDED.channels,
				is_enabled=EXCLUDED.is_enabled RETURNING id::text`,
			rule.Code, rule.Name, rule.Metric, rule.Operator, rule.Threshold, rule.DurationSec, rule.Level,
			rule.SuppressSec, rule.EscalateSec, rule.Channels, rule.IsEnabled).Scan(&id); err != nil {
			return fmt.Errorf("插入告警规则 %s: %w", rule.Code, err)
		}
		ids.Rule[rule.Code] = id
	}
	for _, t := range demo.Tasks {
		if err := r.insertTask(ctx, tx, t, ids); err != nil {
			return fmt.Errorf("插入任务 %s: %w", t.ExtTaskID, err)
		}
	}
	for _, a := range demo.Alarms {
		if err := r.insertAlarm(ctx, tx, a, ids); err != nil {
			return fmt.Errorf("插入告警 %s: %w", a.ID, err)
		}
	}
	if err := r.insertMappings(ctx, tx, &demo); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	r.Logger.Info("演示种子写入完成", "maps", len(demo.Maps), "vehicles", len(demo.Vehicles),
		"tasks", len(demo.Tasks), "alarms", len(demo.Alarms))
	return nil
}

type idMaps struct {
	Scene, Type, Vehicle, Task, Rule, Elevator map[string]string
	// vcode 将原型中跨地图复用的车辆编码转换为全局唯一编码。
	vcode func(mapID, code string) string
	// tcode 将原型中跨地图复用的外部任务编码转换为全局唯一编码。
	tcode func(mapID, extTaskID string) string
}

func allTypeIDs(ids *idMaps) []string {
	out := make([]string, 0, len(ids.Type))
	for _, id := range ids.Type {
		out = append(out, id)
	}
	return out
}

func mapUUID(src string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("rcs:map:"+src)).String()
}

// primaryMapID 返回演示数据中车辆最多的地图（原型主场景），其车辆编码保持不变。
func primaryMapID(demo *Demo) string {
	count := map[string]int{}
	for _, v := range demo.Vehicles {
		count[v.MapID]++
	}
	primary, best := "", 0
	for id, n := range count {
		if n > best {
			primary, best = id, n
		}
	}
	return primary
}

func (r *Runner) insertMap(ctx context.Context, tx pgx.Tx, demo *Demo, m DemoMap, ids *idMaps) error {
	mapID := mapUUID(m.ID)
	srcGraph := demo.Graphs[m.ID]
	g := srcGraph
	g.MapID = mapID
	g.MapCode = m.Code
	g.Version = 1
	g.DraftVersion = 1
	// 电梯源 ID → UUID
	for i := range g.Elevators {
		src := g.Elevators[i].ID
		eid := uuid.NewSHA1(uuid.NameSpaceOID, []byte("rcs:elevator:"+m.Code+":"+src)).String()
		ids.Elevator[src] = eid
		g.Elevators[i].ID = eid
	}
	for i := range g.Stations {
		if g.Stations[i].ElevatorID != "" {
			if eid, ok := ids.Elevator[g.Stations[i].ElevatorID]; ok {
				g.Stations[i].ElevatorID = eid
			}
		}
	}
	stats := g.ComputeStats()
	snapshot, _ := json.Marshal(g)
	sum := sha256.Sum256(snapshot)
	var versionID string
	if err := tx.QueryRow(ctx, `INSERT INTO rcs.map (id,code,name,status,station_count,edge_count,area_count,location_count,vehicle_count,draft_version,created_by)
		VALUES ($1,$2,$3,'published',$4,$5,$6,$7,$8,1,'seed')
		ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name, status='published', station_count=EXCLUDED.station_count,
			edge_count=EXCLUDED.edge_count, area_count=EXCLUDED.area_count, location_count=EXCLUDED.location_count,
			vehicle_count=EXCLUDED.vehicle_count RETURNING id::text`,
		mapID, m.Code, m.Name, stats.StationCount, stats.EdgeCount, stats.AreaCount, stats.LocationCount, m.VehicleCount).Scan(&mapID); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO rcs.map_version (map_id,version_no,snapshot,snapshot_sha256,floor_count,station_count,
		edge_count,area_count,location_count,change_summary,published_by)
		VALUES ($1,1,$2,$3,$4,$5,$6,$7,$8,'初始化版本','seed') RETURNING id::text`,
		mapID, snapshot, hex.EncodeToString(sum[:]), stats.FloorCount, stats.StationCount, stats.EdgeCount, stats.AreaCount, stats.LocationCount).Scan(&versionID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE rcs.map SET current_version_id=$2 WHERE id=$1`, mapID, versionID); err != nil {
		return err
	}
	for _, f := range g.Floors {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_floor (map_id,floor_id,name,origin_x,origin_y,z_index)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (map_id,floor_id) DO NOTHING`,
			mapID, f.FloorID, f.Name, f.OriginX, f.OriginY, f.ZIndex); err != nil {
			return err
		}
	}
	for _, a := range g.Areas {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_area (map_id,area_id,floor_id,name,parent_area_id,boundary,capacity,state,state_reason,
			state_changed_at,state_changed_by,allowed_vehicle_types) VALUES ($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,NULLIF($9,''),$10,NULLIF($11,''),$12)
			ON CONFLICT (map_id,area_id) DO UPDATE SET state=EXCLUDED.state, state_reason=EXCLUDED.state_reason, capacity=EXCLUDED.capacity`,
			mapID, a.AreaID, a.FloorID, a.Name, a.ParentAreaID, jsonBytes(a.Boundary), a.Capacity, defStr(a.State, "normal"),
			a.StateReason, parseTimePtr(a.StateChangedAt), a.StateChangedBy, a.AllowedVehicleTypes); err != nil {
			return err
		}
	}
	for _, st := range g.Stations {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_station (map_id,station_id,floor_id,area_id,type,x,y,yaw,elevator_id,location_id,attrs)
			VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,$7,$8,NULLIF($9,''),NULLIF($10,''),$11)
			ON CONFLICT (map_id,station_id) DO UPDATE SET x=EXCLUDED.x, y=EXCLUDED.y, type=EXCLUDED.type`,
			mapID, st.StationID, st.FloorID, st.AreaID, st.Type, st.X, st.Y, st.Yaw, st.ElevatorID, st.LocationID, jsonBytes(st.Attrs)); err != nil {
			return err
		}
	}
	for _, e := range g.Edges {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_edge (map_id,edge_id,from_station,to_station,direction,length_m,max_speed,road_class,cost_weight,
			allowed_vehicle_types,speed_by_type,attrs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
			ON CONFLICT (map_id,edge_id) DO NOTHING`,
			mapID, e.EdgeID, e.FromStation, e.ToStation, e.Direction, e.LengthM, nullFloat(e.MaxSpeed), e.RoadClass,
			e.CostWeight, e.AllowedVehicleTypes, jsonBytes(e.SpeedByType), jsonBytes(e.Attrs)); err != nil {
			return err
		}
	}
	for _, l := range g.Locations {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_location (map_id,location_id,station_id,area_id,floor_id,status,lock_reason,version,updated_at)
			VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,NULLIF($7,''),$8,$9)
			ON CONFLICT (map_id,location_id) DO UPDATE SET status=EXCLUDED.status`,
			mapID, l.LocationID, l.StationID, l.AreaID, l.FloorID, defStr(l.Status, "free"), l.LockReason, l.Version, parseTimePtr(l.UpdatedAt)); err != nil {
			return err
		}
	}
	for _, e := range g.Elevators {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.elevator (id,map_id,code,served_floors,capacity,current_floor,door_state,direction,state,timeout_config)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (map_id,code) DO UPDATE SET state=EXCLUDED.state, current_floor=EXCLUDED.current_floor`,
			e.ID, mapID, e.Code, e.ServedFloors, e.Capacity, e.CurrentFloor, e.DoorState, e.Direction, e.State, jsonBytes(e.TimeoutConfig)); err != nil {
			return err
		}
	}
	// 充电桩资源
	for _, st := range g.Stations {
		if st.Type != "charger" {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.resource (map_id,type,code,floor_id,area_id,station_id,state,capacity,comm_state,attrs)
			VALUES ($1,'charger',$2,$3,NULLIF($4,''),$5,'idle',1,'online','{}'::jsonb)
			ON CONFLICT (map_id,type,code) DO NOTHING`, mapID, "CHG-"+st.StationID, st.FloorID, st.AreaID, st.StationID); err != nil {
			return err
		}
	}
	// 电梯通信态唯一来源：每台电梯建 resource 行（C-11 / data-model 3.5 第 7 步）。
	for _, e := range g.Elevators {
		comm := "online"
		if e.State == "offline" || e.State == "fault" {
			comm = e.State
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.resource (map_id,type,code,floor_id,area_id,station_id,state,capacity,comm_state,attrs)
			VALUES ($1,'elevator',$2,$3,NULL,NULL,$4,$5,$6,'{}'::jsonb)
			ON CONFLICT (map_id,type,code) DO UPDATE SET state=EXCLUDED.state, comm_state=EXCLUDED.comm_state,
				floor_id=EXCLUDED.floor_id, capacity=EXCLUDED.capacity, updated_at=now()`,
			mapID, e.Code, e.CurrentFloor, defStr(e.State, "idle"), e.Capacity, comm); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) insertTask(ctx context.Context, tx pgx.Tx, t DemoTask, ids *idMaps) error {
	var taskID string
	err := tx.QueryRow(ctx, `INSERT INTO rcs.task (client_id,ext_task_id,scene_id,map_id,type,priority,status,status_seq,
		vehicle_id,requested_vehicle_code,machine_type,token,carrier_nos,origin,wait_reason,fail_reason,current_station,current_layer,
		created_at,dispatched_at,started_at,finished_at,version,ext_payload)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,$5,$6,$7,$8,NULLIF($9,'')::uuid,NULLIF($10,''),NULLIF($11,''),NULLIF($12,''),$13,$14,
		NULLIF($15,''),NULLIF($16,''),NULLIF($17,''),$18,$19,$20,$21,$22,$23,$24)
		ON CONFLICT (client_id,ext_task_id) DO NOTHING RETURNING id::text`,
		t.ClientID, ids.tcode(t.MapID, t.ExtTaskID), ids.Scene[t.SceneID], mapUUID(t.MapID), t.Type, t.Priority, t.Status, t.StatusSeq,
		ids.Vehicle[t.MapID+"|"+t.VehicleCode], ids.vcode(t.MapID, t.RequestedVehicleCode), t.MachineType, t.Token, t.CarrierNos, defStr(t.Origin, "external"),
		t.WaitReason, t.FailReason, t.CurrentStation, t.CurrentLayer, parseTime(t.CreatedAt), parseTimePtr(t.DispatchedAt),
		parseTimePtr(t.StartedAt), parseTimePtr(t.FinishedAt), t.Version, jsonBytes(t.ExtPayload)).Scan(&taskID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	ids.Task[t.ID] = taskID
	for _, a := range t.Actions {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_action (task_id,seq,type,station_id,layer,status,params,started_at,finished_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			taskID, a.Seq, a.Type, a.Station, a.Layer, defStr(a.Status, "pending"), jsonBytes(a.Params),
			parseTimePtr(a.StartedAt), parseTimePtr(a.FinishedAt)); err != nil {
			return err
		}
	}
	for _, e := range t.Timeline {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_event (task_id,seq,from_status,to_status,source,operator,reason,occurred_at)
			VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''),$8) ON CONFLICT DO NOTHING`,
			taskID, e.Seq, e.From, e.To, e.Source, e.Operator, e.Reason, parseTime(e.At)); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) insertAlarm(ctx context.Context, tx pgx.Tx, a DemoAlarm, ids *idMaps) error {
	ruleID := ""
	if id, ok := ids.Rule[ruleCodeByID(a.RuleID)]; ok {
		ruleID = id
	}
	var taskID any
	if tid, ok := ids.Task[a.TaskID]; ok {
		taskID = tid
	}
	objectID := a.ObjectID
	if a.ObjectType == "vehicle" {
		objectID = ids.vcode(a.MapID, objectID)
	}
	var alarmID string
	err := tx.QueryRow(ctx, `INSERT INTO rcs.alarm (rule_id,map_id,level,object_type,object_id,task_id,title,detail,status,
		first_at,last_at,count,acked_by,acked_at,closed_by,closed_at,close_reason)
		VALUES (NULLIF($1,'')::uuid,NULLIF($2,'')::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,NULLIF($13,''),$14,NULLIF($15,''),$16,NULLIF($17,''))
		RETURNING id::text`,
		ruleID, mapUUID(a.MapID), a.Level, a.ObjectType, objectID, taskID, a.Title, jsonBytes(a.Detail), defStr(a.Status, "active"),
		parseTime(a.FirstAt), parseTime(a.LastAt), defInt(a.Count, 1), a.AckedBy, parseTimePtr(a.AckedAt), a.ClosedBy,
		parseTimePtr(a.ClosedAt), a.CloseReason).Scan(&alarmID)
	if err != nil {
		return err
	}
	for _, l := range a.Logs {
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.alarm_event (alarm_id,action,operator,detail,occurred_at)
			VALUES ($1,$2,NULLIF($3,''),$4,$5)`, alarmID, l.Action, l.Operator, jsonBytes(l.Detail), parseTime(l.At)); err != nil {
			return err
		}
	}
	for _, n := range a.Notify {
		var channelID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM rcs.notify_channel WHERE name=$1`, n.Channel).Scan(&channelID); err != nil {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.notify_record (alarm_id,channel_id,state,attempts,last_error,created_at,sent_at)
			VALUES ($1,$2,$3,$4,NULLIF($5,''),now(),$6)`, alarmID, channelID, defStr(n.State, "sent"), n.Attempts,
			n.LastError, parseTimePtr(n.SentAt)); err != nil {
			return err
		}
	}
	return nil
}

// ruleCodeByID 原型 rule-006 → 规则 code（按静态种子顺序映射到 code 常量）。
func ruleCodeByID(id string) string {
	switch id {
	case "rule-001":
		return "device_offline"
	case "rule-002":
		return "heartbeat_latency"
	case "rule-003":
		return "battery_force"
	case "rule-004":
		return "resource_occupied_long"
	case "rule-005":
		return "task_failed"
	case "rule-006":
		return "area_capacity_full"
	case "rule-007":
		return "elevator_fault"
	case "rule-008":
		return "ext_callback_fail"
	}
	return ""
}

func (r *Runner) insertMappings(ctx context.Context, tx pgx.Tx, demo *Demo) error {
	for _, m := range demo.Maps {
		g := demo.Graphs[m.ID]
		mapID := mapUUID(m.ID)
		for _, st := range g.Stations {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_point_mapping (map_id,client_id,ext_code,target_type,target_id)
				VALUES ($1,'',$2,'station',$3) ON CONFLICT (map_id,client_id,ext_code) DO NOTHING`,
				mapID, m.Code+"-"+st.StationID, st.StationID); err != nil {
				return err
			}
		}
		for _, l := range g.Locations {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.map_point_mapping (map_id,client_id,ext_code,target_type,target_id)
				VALUES ($1,'',$2,'location',$3) ON CONFLICT (map_id,client_id,ext_code) DO NOTHING`,
				mapID, m.Code+"-"+l.LocationID, l.LocationID); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonBytes(v any) []byte {
	if v == nil {
		return []byte("null")
	}
	b, _ := json.Marshal(v)
	if len(b) == 0 {
		return []byte("null")
	}
	return b
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Now()
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t
	}
	return time.Now()
}

func parseTimePtr(v string) any {
	if v == "" {
		return nil
	}
	return parseTime(v)
}

func defStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// seedLifecycle 计划离线车辆（种子中 status=offline）标记为 maintenance，
// 与“心跳丢失”区分：网关预热只恢复 lifecycle=active 的车辆（P3-02）。
func seedLifecycle(v DemoVehicle) string {
	lc := defStr(v.Lifecycle, "active")
	if v.Status == "offline" && lc == "active" {
		return "maintenance"
	}
	return lc
}

func defInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

func nullFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}
