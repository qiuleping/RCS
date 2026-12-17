package vgw

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

// Gateway 车辆接入网关：订阅车辆命令流，模拟/接入 VDA5050 遥测并发布领域事件。
type Gateway struct {
	Store  *store.Store
	RDB    *redis.Client
	Cfg    config.Config
	Logger *slog.Logger

	// VDA 非空时启用 VDA5050/MQTT 实车接入（RCS_VGW_MODE=vda5050）。
	VDA *VDAAdapter

	mu   sync.Mutex
	maps map[string]*mapSim
	tick int
}

type simVehicle struct {
	ID         string
	Code       string
	TypeCode   string
	Status     string
	Battery    int
	Pos        store.Position
	MaxSpeed   float64
	TaskID     string
	Seq        int
	Order      []string
	Route      []string
	RouteIdx   int
	Target     string
	Arrived    bool
	InElevator bool
	NextWander time.Time
	ChargeTo   int
}

type mapSim struct {
	Graph    *space.Graph
	Vehicles map[string]*simVehicle
}

func New(s *store.Store, r *redis.Client, cfg config.Config, logger *slog.Logger) *Gateway {
	g := &Gateway{Store: s, RDB: r, Cfg: cfg, Logger: logger, maps: map[string]*mapSim{}}
	if cfg.VGWMode == "vda5050" {
		g.VDA = NewVDAAdapter(s, r, cfg, logger)
	}
	return g
}

func (g *Gateway) Run(ctx context.Context) error {
	if g.VDA != nil {
		if err := g.loadMapIDs(ctx); err != nil {
			return err
		}
		go func() {
			if err := g.VDA.Run(ctx); err != nil && ctx.Err() == nil {
				g.Logger.Error("VDA5050 接入退出", "err", err)
			}
		}()
	} else if err := g.load(ctx); err != nil {
		return err
	}
	g.mu.Lock()
	ids := make([]string, 0, len(g.maps))
	for id := range g.maps {
		ids = append(ids, id)
	}
	g.mu.Unlock()
	for _, id := range ids {
		go g.consume(ctx, id)
	}
	if g.VDA != nil {
		<-ctx.Done()
		return nil
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			g.step(ctx)
		}
	}
}

func (g *Gateway) load(ctx context.Context) error {
	maps, err := g.Store.ListMaps(ctx)
	if err != nil {
		return err
	}
	types, _ := g.Store.ListVehicleTypes(ctx)
	speeds := map[string]float64{}
	for _, t := range types {
		speeds[t.Code] = t.MaxSpeed
	}
	for _, m := range maps {
		if m.Status != "published" {
			continue
		}
		graph, _, err := g.Store.PublishedGraph(ctx, m.ID)
		if err != nil || graph == nil || len(graph.Stations) == 0 {
			continue
		}
		vehicles, err := g.Store.ListVehicles(ctx, m.ID, nil, "", "", 0)
		if err != nil {
			return err
		}
		sim := &mapSim{Graph: graph, Vehicles: map[string]*simVehicle{}}
		for _, v := range vehicles {
			sv := &simVehicle{ID: v.ID, Code: v.Code, TypeCode: v.TypeCode, Status: v.Status, Battery: v.Battery,
				Pos: v.Position, MaxSpeed: speeds[v.TypeCode]}
			if sv.MaxSpeed <= 0 {
				sv.MaxSpeed = 1.5
			}
			if sv.Battery == 0 {
				sv.Battery = 60
			}
			if sv.Pos.StationID == "" {
				stations := graph.Stations
				if len(stations) > 0 {
					st := stations[int(v.Version)%len(stations)]
					sv.Pos = store.Position{X: st.X, Y: st.Y, FloorID: st.FloorID, StationID: st.StationID, AreaID: st.AreaID}
				}
			}
			sv.NextWander = time.Now().Add(time.Duration(v.Version%10) * time.Second)
			sim.Vehicles[v.ID] = sv
		}
		g.mu.Lock()
		g.maps[m.ID] = sim
		g.mu.Unlock()
		g.Logger.Info("车辆接入网关已加载", "mapId", m.ID, "code", m.Code, "vehicles", len(vehicles))
	}
	return nil
}

// loadMapIDs 仅登记命令流所需的地图，不加载地图图结构（真实接入模式）。
func (g *Gateway) loadMapIDs(ctx context.Context) error {
	maps, err := g.Store.ListMaps(ctx)
	if err != nil {
		return err
	}
	g.mu.Lock()
	for _, m := range maps {
		if m.Status == "published" {
			g.maps[m.ID] = &mapSim{Vehicles: map[string]*simVehicle{}}
		}
	}
	g.mu.Unlock()
	return nil
}

func (g *Gateway) step(ctx context.Context) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tick++
	persist := g.tick%4 == 0 // 约 2s 刷新一次 PG 最新态与心跳
	var states []store.VehicleState
	for mapID, sim := range g.maps {
		pipe := g.RDB.Pipeline()
		n := 0
		now := time.Now()
		for _, v := range sim.Vehicles {
			// 离线车辆不产生遥测；故障/手动车辆保持心跳但不动。
			if v.Status == "offline" {
				continue
			}
			movable := v.Status != "error" && v.Status != "manual"
			moved := false
			if movable && v.Status == "charging" {
				if v.Battery < 100 {
					if v.ChargeTo > 0 && v.Battery >= v.ChargeTo {
						v.Status = "idle"
					} else {
						v.Battery++
					}
				}
			} else if movable && v.Target != "" && !v.InElevator {
				st, ok := sim.Graph.Station(v.Target)
				if ok {
					dx, dy := st.X-v.Pos.X, st.Y-v.Pos.Y
					dist := mathHypot(dx, dy)
					stepLen := v.MaxSpeed * g.Cfg.VGWSimSpeed * 0.5
					if dist <= stepLen+0.05 {
						v.Pos.X, v.Pos.Y = st.X, st.Y
						v.Pos.FloorID = st.FloorID
						v.Pos.StationID = st.StationID
						v.Pos.AreaID = st.AreaID
						v.Pos.Yaw = st.Yaw
						v.Pos.At = &now
						v.Arrived = true
						if v.TaskID != "" {
							g.publishEvent(ctx, pipe, mapID, "vehicle.node_reached", map[string]any{
								"vehicleId": v.ID, "vehicleCode": v.Code, "taskId": v.TaskID, "seq": v.Seq,
								"station": st.StationID, "layer": st.FloorID, "nodeIndex": v.RouteIdx})
						}
						v.Target = ""
						v.RouteIdx++
						if v.RouteIdx < len(v.Route) {
							next := v.Route[v.RouteIdx]
							if nextSt, ok := sim.Graph.Station(next); ok && nextSt.FloorID != st.FloorID {
								// 需要换层：车辆在电梯厅等待调度乘梯，不自行跨层
								v.InElevator = true
							} else {
								v.Target = next
							}
						} else {
							v.Route = nil
							v.Order = nil
							if v.TaskID != "" {
								g.publishEvent(ctx, pipe, mapID, "vehicle.arrived", map[string]any{
									"vehicleId": v.ID, "vehicleCode": v.Code, "taskId": v.TaskID, "seq": v.Seq,
									"station": st.StationID, "layer": st.FloorID})
							}
						}
					} else {
						v.Pos.X += dx / dist * stepLen
						v.Pos.Y += dy / dist * stepLen
						if st2, ok := sim.Graph.Station(nearestStation(sim.Graph, v.Pos)); ok {
							v.Pos.FloorID = st2.FloorID
							v.Pos.AreaID = st2.AreaID
						}
					}
					moved = true
				}
			} else if movable && (v.Status == "work" || v.Status == "transition") && now.After(v.NextWander) {
				v.NextWander = now.Add(3*time.Second + time.Duration(randomInt(4))*time.Second)
				edges := sim.Graph.Adjacent(v.Pos.StationID)
				if len(edges) > 0 {
					e := edges[randomInt(len(edges))]
					v.Target = e.ToStation
				}
			}
			// 电池漂移
			if v.Status != "charging" && now.Unix()%10 == 0 && v.Battery > 5 {
				// 每 10s 掉 1%，避免过快
			}
			if moved || now.Unix()%2 == 0 {
				v.Pos.At = &now
				g.publishEvent(ctx, pipe, mapID, "vehicle.telemetry", map[string]any{
					"vehicleId": v.ID, "vehicleCode": v.Code, "status": v.Status, "battery": v.Battery, "position": v.Pos})
				n++
			}
			if persist {
				states = append(states, store.VehicleState{ID: v.ID, Status: v.Status, Battery: v.Battery, Pos: v.Pos})
			}
			if n >= 350 {
				_, _ = pipe.Exec(ctx)
				pipe = g.RDB.Pipeline()
				n = 0
			}
		}
		_, _ = pipe.Exec(ctx)
	}
	if persist {
		if err := g.Store.BulkUpdateVehicleStates(ctx, states); err != nil {
			g.Logger.Warn("车辆最新态落库失败", "err", err)
		}
	}
}

func (g *Gateway) publishEvent(ctx context.Context, pipe redis.Pipeliner, mapID, typ string, payload map[string]any) {
	ev := map[string]any{"eventId": "evt-" + time.Now().Format("150405.000000") + "-" + randomSuffix(),
		"type": typ, "version": 1, "occurredAt": store.NowISO(), "mapId": mapID, "shardKey": mapID, "payload": payload}
	raw, _ := jsonMarshal(ev)
	pipe.XAdd(ctx, &redis.XAddArgs{Stream: streamKey(g.Cfg.Env, "ev:vehicle", mapID), MaxLen: 50000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": typ}})
}
