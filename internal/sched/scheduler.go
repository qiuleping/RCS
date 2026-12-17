package sched

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

type runtimeVehicle struct {
	Code       string
	TypeCode   string
	Status     string
	Battery    int
	Token      string
	Pos        store.Position
	TaskID     string
	IdleSince  time.Time
	LastSeen   time.Time
	ArrivedSeq int
	ArrivedAt  time.Time
	OrderAt    time.Time
	OrderSeq   int
	MaxSpeed   float64
	LiftCapable bool
	Actions    []string
}

type runtimeTask struct {
	Task       store.Task
	Actions    []store.TaskAction
	Seq        int
	OrderAt    time.Time
	Ordered    bool
	ArrivedAt  time.Time
	VehicleID  string
	LastEvent  time.Time
	Plan       *algo.PlanOutput
	PlanFails  int
	PlanRetry  time.Time
	PlanReason string
	OrderSeq   int
	OrderUpdate int
}

type lockOwner struct {
	VehicleID string
	TaskID    string
	Lease     time.Time
}

type chargeState struct {
	SessionID     string
	ChargerID     string
	VehicleID     string
	Trigger       string
	Until         time.Time
	Target        int
	BatteryKWh    float64
	Interruptible bool
	Queued        bool
	StartedAt     time.Time
	RequestedAt   time.Time
}

type mapRuntime struct {
	Graph      *space.Graph
	Version    int
	Vehicles   map[string]*runtimeVehicle
	Tasks      map[string]*runtimeTask
	Locks      map[string]lockOwner
	Chargers   []store.Resource
	Charging   map[string]*chargeState
	Elevators  []store.ElevatorRuntime
	Trips      map[string]*tripState
	TripByVehicle map[string]*tripState
	ElevatorQueue []*tripState
	ChargeQueue []*chargeState
	LastDispatch time.Time
	LastTraffic  time.Time
	LastCharge   time.Time
	LastFlush    time.Time
	LastArea     time.Time
	LastTrip     time.Time
	LastConfig   time.Time
	AreaState    map[string]string
	ElevatorState map[string]string
}

type Scheduler struct {
	Store  *store.Store
	RDB    *redis.Client
	Cfg    config.Config
	Logger *slog.Logger
	Host   *algo.Host
	Leader string

	mu   sync.Mutex
	maps map[string]*mapRuntime

	// tripMu 保护乘梯流程状态（与 s.mu 分离，避免持锁做 DB/流操作）。
	tripMu sync.Mutex

	cfgMu      sync.RWMutex
	runtimeCfg map[string]any

	// 插件名（来自 algo_plugin 配置）
	PluginDispatch, PluginPlan, PluginTraffic, PluginCharging string

	lastSeq int64
}

func New(s *store.Store, r *redis.Client, cfg config.Config, logger *slog.Logger, host *algo.Host) *Scheduler {
	hostname, _ := os.Hostname()
	return &Scheduler{Store: s, RDB: r, Cfg: cfg, Logger: logger, Host: host,
		Leader: fmt.Sprintf("%s-%d", hostname, os.Getpid()), maps: map[string]*mapRuntime{},
		PluginDispatch: "dispatch-nearest", PluginPlan: "plan-hierarchical-astar", PluginTraffic: "traffic-priority-fifo", PluginCharging: "charge-threshold"}
}

func (s *Scheduler) Run(ctx context.Context) error {
	shard := s.Cfg.Shard
	for {
		ok, err := s.Store.AcquireShard(ctx, shard, s.Leader, 10*time.Second)
		if err == nil && ok {
			break
		}
		s.Logger.Info("等待调度主控租约", "shard", shard, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	defer s.Store.ReleaseShard(context.Background(), shard, s.Leader)

	if err := s.loadMaps(ctx); err != nil {
		return err
	}
	go s.consumeTelemetry(ctx)

	heartbeat := time.NewTicker(2 * time.Second)
	defer heartbeat.Stop()
	cycle := time.NewTicker(s.Cfg.Cycle)
	defer cycle.Stop()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-heartbeat.C:
			n := 0
			s.mu.Lock()
			for _, rt := range s.maps {
				n += len(rt.Vehicles)
			}
			s.mu.Unlock()
			s.Store.HeartbeatShard(ctx, shard, s.Leader, n, 10*time.Second)
		case <-cycle.C:
			s.tick(ctx)
		case <-ticker.C:
			s.tickSlow(ctx)
		}
	}
}

func (s *Scheduler) loadMaps(ctx context.Context) error {
	maps, err := s.Store.ListMaps(ctx)
	if err != nil {
		return err
	}
	for _, m := range maps {
		if m.Status != "published" {
			continue
		}
		g, ver, err := s.Store.PublishedGraph(ctx, m.ID)
		if err != nil || g == nil || len(g.Stations) == 0 {
			s.Logger.Warn("跳过地图：快照不可用", "mapId", m.ID, "err", err)
			continue
		}
		rt := &mapRuntime{Graph: g, Version: ver, Vehicles: map[string]*runtimeVehicle{}, Tasks: map[string]*runtimeTask{},
			Locks: map[string]lockOwner{}, Charging: map[string]*chargeState{}, AreaState: map[string]string{}, ElevatorState: map[string]string{},
			Trips: map[string]*tripState{}, TripByVehicle: map[string]*tripState{}}
		vehicles, err := s.Store.ListVehicles(ctx, m.ID, nil, "", "", 0)
		if err != nil {
			return err
		}
		types, _ := s.Store.ListVehicleTypes(ctx)
		speed := map[string]float64{}
		for _, t := range types {
			speed[t.Code] = t.MaxSpeed
		}
		for _, v := range vehicles {
			rv := &runtimeVehicle{Code: v.Code, TypeCode: v.TypeCode, Status: v.Status, Battery: v.Battery, Token: v.Token,
				Pos: v.Position, IdleSince: v.UpdatedAt, MaxSpeed: speed[v.TypeCode], Actions: nil, LiftCapable: false}
			if rv.MaxSpeed <= 0 {
				rv.MaxSpeed = 1.5
			}
			if rv.Status == "idle" {
				rv.IdleSince = time.Now().Add(-time.Duration(v.Version%300) * time.Second)
			}
			rt.Vehicles[v.ID] = rv
		}
		active, err := s.Store.ActiveTasks(ctx, m.ID)
		if err != nil {
			return err
		}
		for i, at := range active {
			if i >= 20 {
				break
			}
			d, err := s.Store.GetTask(ctx, at.TaskID)
			if err != nil {
				continue
			}
			rt.Tasks[d.ID] = &runtimeTask{Task: d.Task, Actions: d.Actions, VehicleID: d.VehicleID}
			if rv, ok := rt.Vehicles[d.VehicleID]; ok {
				rv.TaskID = d.ID
				rv.Status = "work"
				rv.OrderSeq = 0
			}
		}
		rt.Chargers, _ = s.Store.ListResources(ctx, m.ID, "charger", "")
		rt.Elevators, _ = s.Store.ListElevatorRuntime(ctx, m.ID)
		rt.AreaState, _ = s.Store.AreaStateMap(ctx, m.ID)
		rt.ElevatorState, _ = s.Store.ElevatorStates(ctx, m.ID)
		s.restoreTrips(ctx, rt)
		s.restoreCharging(ctx, rt)
		s.mu.Lock()
		s.maps[m.ID] = rt
		s.mu.Unlock()
		s.Logger.Info("地图运行时已加载", "mapId", m.ID, "mapCode", m.Code, "version", ver,
			"vehicles", len(vehicles), "activeTasks", len(rt.Tasks), "chargers", len(rt.Chargers))
	}
	if len(s.maps) == 0 {
		s.Logger.Warn("无已发布地图，调度空转；请先执行 make migrate && make seed 或发布地图")
	}
	return nil
}

func (s *Scheduler) tick(ctx context.Context) {
	s.mu.Lock()
	maps := make([]*mapRuntime, 0, len(s.maps))
	for _, rt := range s.maps {
		maps = append(maps, rt)
	}
	s.mu.Unlock()
	now := time.Now()
	for _, rt := range maps {
		s.advanceTasks(ctx, rt, now)
		if now.Sub(rt.LastDispatch) >= 250*time.Millisecond {
			rt.LastDispatch = now
			s.dispatch(ctx, rt, now)
		}
		if now.Sub(rt.LastTraffic) >= 500*time.Millisecond {
			rt.LastTraffic = now
			s.traffic(ctx, rt, now)
		}
	}
}

func (s *Scheduler) tickSlow(ctx context.Context) {
	now := time.Now()
	s.mu.Lock()
	maps := make([]*mapRuntime, 0, len(s.maps))
	for _, rt := range s.maps {
		maps = append(maps, rt)
	}
	s.mu.Unlock()
	for _, rt := range maps {
		if now.Sub(rt.LastArea) >= 2*time.Second {
			rt.LastArea = now
			if state, err := s.Store.AreaStateMap(ctx, rt.Graph.MapID); err == nil {
				rt.AreaState = state
			}
			if state, err := s.Store.ElevatorStates(ctx, rt.Graph.MapID); err == nil {
				rt.ElevatorState = state
			}
			if elevators, err := s.Store.ListElevatorRuntime(ctx, rt.Graph.MapID); err == nil {
				rt.Elevators = elevators
			}
		}
		if now.Sub(rt.LastTrip) >= 500*time.Millisecond {
			rt.LastTrip = now
			s.elevatorTick(ctx, rt, now)
		}
		if now.Sub(rt.LastConfig) >= 10*time.Second {
			rt.LastConfig = now
			s.reloadConfig(ctx)
		}
		if now.Sub(rt.LastCharge) >= 5*time.Second {
			rt.LastCharge = now
			s.charging(ctx, rt, now)
		}
		if now.Sub(rt.LastFlush) >= 2*time.Second {
			rt.LastFlush = now
			s.flushPositions(ctx, rt)
		}
	}
}

func (s *Scheduler) flushPositions(ctx context.Context, rt *mapRuntime) {
	s.mu.Lock()
	type row struct {
		id, status string
		pos        store.Position
		battery    int
	}
	rows := make([]row, 0, len(rt.Vehicles))
	for id, v := range rt.Vehicles {
		if v.LastSeen.IsZero() || time.Since(v.LastSeen) > 10*time.Second {
			continue
		}
		rows = append(rows, row{id, v.Status, v.Pos, v.Battery})
	}
	s.mu.Unlock()
	for _, r := range rows {
		p := r.pos
		p.At = timePtr(time.Now())
		if err := s.Store.UpdatePosition(ctx, r.id, p, r.battery, r.status); err != nil {
			s.Logger.Warn("写回车辆位置失败", "vehicleId", r.id, "err", err)
		}
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func (s *Scheduler) publishOrder(ctx context.Context, rt *mapRuntime, vehicleID, taskID string, seq int, target string) {
	rv := rt.Vehicles[vehicleID]
	if rv == nil {
		return
	}
	stations, edges := s.pathTo(rt, rv, target)
	orderID := uuid.NewString()
	payload := map[string]any{
		"eventId": "evt-" + orderID, "type": "vehicle.order", "version": 1,
		"occurredAt": store.NowISO(), "mapId": rt.Graph.MapID, "shardKey": rt.Graph.MapID,
		"payload": map[string]any{"orderId": orderID, "vehicleId": vehicleID, "vehicleCode": rv.Code,
			"taskId": taskID, "seq": seq, "targetStation": target, "stations": stations, "edges": edges,
			"layer": stationFloor(rt.Graph, target), "issuedAt": store.NowISO()},
	}
	raw, _ := jsonMarshal(payload)
	key := rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", rt.Graph.MapID)
	if err := s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: key, MaxLen: 10000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.order"}}).Err(); err != nil {
		s.Logger.Warn("下发车辆订单失败", "vehicleId", vehicleID, "err", err)
		return
	}
	rv.OrderAt = time.Now()
	rv.OrderSeq = seq
	rv.TaskID = taskID
	if rv.Status != "work" {
		rv.Status = "work"
	}
	_, _ = s.Store.PG.Exec(ctx, `INSERT INTO rcs.vehicle_order (order_id,vehicle_id,task_id,payload,state)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,'issued') ON CONFLICT (order_id) DO NOTHING`, orderID, vehicleID, taskID, string(raw))
}

func (s *Scheduler) pathTo(rt *mapRuntime, rv *runtimeVehicle, target string) ([]string, []string) {
	from := rv.Pos.StationID
	if from == "" || from == target {
		return []string{target}, nil
	}
	if _, ok := rt.Graph.Station(from); !ok {
		return []string{target}, nil
	}
	res, err := rt.Graph.ShortestPath(from, target, space.PathOptions{VehicleType: rv.TypeCode,
		AreaState: rt.AreaState, DefaultSpeed: rv.MaxSpeed})
	if err != nil || len(res.Stations) == 0 {
		return []string{target}, nil
	}
	return res.Stations, res.Edges
}

func stationFloor(g *space.Graph, id string) int {
	if st, ok := g.Station(id); ok {
		return st.FloorID
	}
	return 0
}

// publishStatus 通知 vgw 运行时状态变化（任务结束/人工暂停恢复等）。
func (s *Scheduler) publishStatus(mapID, vehicleID, status string) {
	ev := map[string]any{"eventId": "evt-" + uuid.NewString(), "type": "vehicle.status", "version": 1,
		"occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID,
		"payload": map[string]any{"vehicleId": vehicleID, "status": status}}
	raw, _ := jsonMarshal(ev)
	_ = s.RDB.XAdd(context.Background(), &redis.XAddArgs{Stream: rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", mapID),
		MaxLen: 10000, Approx: true, Values: map[string]any{"event": string(raw), "type": "vehicle.status"}}).Err()
}
