package vgw

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/platform/config"
	"github.com/qiuleping/RCS/internal/platform/mqtt"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// VDA5050 实车接入：订阅 order/state/connection 主题，归一化为系统遥测，并下发订单与即时动作。
// 主题形如 {prefix}/{manufacturer}/{serial}/{channel}，channel ∈ order/instantActions/state/connection/factsheet。

const (
	vdaChannelOrder          = "order"
	vdaChannelInstantActions = "instantActions"
	vdaChannelState          = "state"
	vdaChannelConnection     = "connection"
	vdaChannelFactsheet      = "factsheet"
	// vdaStateTimeout 为状态上报中断判定阈值（VDA5050 建议 1Hz，连续 10s 无状态视为断连风险）。
	vdaStateTimeout = 10 * time.Second
)

type vdaHeader struct {
	HeaderID     int    `json:"headerId"`
	Timestamp    string `json:"timestamp"`
	Version      string `json:"version"`
	Manufacturer string `json:"manufacturer"`
	SerialNumber string `json:"serialNumber"`
}

type vdaBatteryState struct {
	BatteryCharge     float64 `json:"batteryCharge"`
	BatteryVoltage    float64 `json:"batteryVoltage"`
	Charging          bool    `json:"charging"`
	Reach             *int    `json:"reach"`
	ChargingThreshold *int    `json:"chargingThreshold"`
}

type vdaPosition struct {
	X                   float64 `json:"x"`
	Y                   float64 `json:"y"`
	Theta               float64 `json:"theta"`
	MapID               string  `json:"mapId"`
	PositionInitialized bool    `json:"positionInitialized"`
	LocalizationScore   float64 `json:"localizationScore"`
}

type vdaError struct {
	ErrorType        string   `json:"errorType"`
	ErrorLevel       string   `json:"errorLevel"`
	ErrorReferences  []string `json:"errorReferences"`
	ErrorDescription string   `json:"errorDescription"`
}

type vdaNodeState struct {
	NodeID          string `json:"nodeId"`
	SequenceID      int    `json:"sequenceId"`
	Released        bool   `json:"released"`
	NodePosition    *vdaPosition `json:"nodePosition"`
}

type vdaActionState struct {
	ActionID     string `json:"actionId"`
	ActionType   string `json:"actionType"`
	ActionStatus string `json:"actionStatus"` // WAITING/RUNNING/PAUSED/FINISHED/FAILED
	ResultDescription string `json:"resultDescription"`
}

type vdaState struct {
	vdaHeader
	OrderID            string          `json:"orderId"`
	OrderUpdateID      int             `json:"orderUpdateId"`
	ZoneSetID          string          `json:"zoneSetId"`
	LastNodeID         string          `json:"lastNodeId"`
	LastNodeSequenceID int             `json:"lastNodeSequenceId"`
	Driving            bool            `json:"driving"`
	Paused             *bool           `json:"paused"`
	NewBaseRequest     bool            `json:"newBaseRequest"`
	OperatingMode      string          `json:"operatingMode"`
	BatteryState       vdaBatteryState `json:"batteryState"`
	AgvPosition        *vdaPosition    `json:"agvPosition"`
	Errors             []vdaError      `json:"errors"`
	NodeStates         []vdaNodeState  `json:"nodeStates"`
	ActionStates       []vdaActionState `json:"actionStates"`
	SafetyState        struct {
		EStop          string `json:"eStop"`
		FieldViolation bool   `json:"fieldViolation"`
	} `json:"safetyState"`
}

type vdaGlobalConnection struct {
	vdaHeader
	ConnectionState string `json:"connectionState"`
}

type vdaAction struct {
	ActionType       string                    `json:"actionType"`
	ActionID         string                    `json:"actionId"`
	BlockingType     string                    `json:"blockingType"`
	ActionParameters []vdaActionParameter      `json:"actionParameters,omitempty"`
}

type vdaActionParameter struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

type vdaNode struct {
	NodeID          string      `json:"nodeId"`
	SequenceID      int         `json:"sequenceId"`
	Released        bool        `json:"released"`
	NodePosition    *vdaPosition `json:"nodePosition,omitempty"`
	Actions         []vdaAction `json:"actions"`
}

type vdaEdge struct {
	EdgeID        string  `json:"edgeId"`
	SequenceID    int     `json:"sequenceId"`
	Released      bool    `json:"released"`
	StartNodeID   string  `json:"startNodeId"`
	EndNodeID     string  `json:"endNodeId"`
	MaxSpeed      float64 `json:"maxSpeed,omitempty"`
	Length        float64 `json:"length,omitempty"`
}

type vdaOrder struct {
	vdaHeader
	OrderID       string    `json:"orderId"`
	OrderUpdateID int       `json:"orderUpdateId"`
	Nodes         []vdaNode `json:"nodes"`
	Edges         []vdaEdge `json:"edges"`
}

type vdaInstantActions struct {
	vdaHeader
	InstantActions []vdaAction `json:"instantActions"`
}

type vdaVehicle struct {
	ID           string
	Code         string
	MapID        string
	TypeCode     string
	Manufacturer string
	Serial       string
	Protocol     string
}

type vdaRuntime struct {
	Serial         string
	Vehicle        *vdaVehicle
	LastStateAt    time.Time
	LastPersist    time.Time
	HeaderID       int
	Status         string
	Battery        int
	Pos            store.Position
	OrderID        string
	LastNodeSeq    int
	OrderNodes     int
	LastOrderState string
	Online         bool
	Charging       bool
	ConnectionID   string
}

// VDAAdapter 负责 VDA5050 通道。
type VDAAdapter struct {
	Store  *store.Store
	RDB    *redis.Client
	Cfg    config.Config
	Logger *slog.Logger
	Client *mqtt.Client

	mu       sync.RWMutex
	vehicles map[string]*vdaVehicle // serial -> vehicle
	runtimes map[string]*vdaRuntime // serial -> runtime
}

// NewVDAAdapter 构造适配器。
func NewVDAAdapter(s *store.Store, r *redis.Client, cfg config.Config, logger *slog.Logger) *VDAAdapter {
	a := &VDAAdapter{Store: s, RDB: r, Cfg: cfg, Logger: logger,
		vehicles: map[string]*vdaVehicle{}, runtimes: map[string]*vdaRuntime{}}
	if cfg.MQTTURL != "" {
		a.Client = mqtt.New(mqtt.Options{
			URL: cfg.MQTTURL, ClientID: cfg.MQTTClientID, Username: cfg.MQTTUsername, Password: cfg.MQTTPassword,
			KeepAlive: 30 * time.Second, TLSInsecure: cfg.MQTTInsecure, Logger: logger,
			OnConnect:    a.onConnect,
			OnDisconnect: func(err error) { logger.Warn("VDA5050 MQTT 断开", "err", err) },
			OnMessage:    a.onMessage,
		})
	}
	return a
}

// Run 启动接入：加载车辆映射 + MQTT 连接 + 状态超时巡检。
func (a *VDAAdapter) Run(ctx context.Context) error {
	if a.Client == nil {
		return fmt.Errorf("VDA5050 模式需要配置 RCS_MQTT_URL")
	}
	if err := a.loadVehicles(ctx); err != nil {
		return err
	}
	refresh := time.NewTicker(30 * time.Second)
	defer refresh.Stop()
	watchdog := time.NewTicker(5 * time.Second)
	defer watchdog.Stop()
	errCh := make(chan error, 1)
	go func() { errCh <- a.Client.Run(ctx) }()
	for {
		select {
		case <-ctx.Done():
			a.Client.Close()
			return nil
		case err := <-errCh:
			return err
		case <-refresh.C:
			if err := a.loadVehicles(ctx); err != nil {
				a.Logger.Warn("刷新车辆映射失败", "err", err)
			}
		case <-watchdog.C:
			a.checkTimeouts(ctx)
		}
	}
}

func (a *VDAAdapter) loadVehicles(ctx context.Context) error {
	vehicles, err := a.Store.ListVehicles(ctx, "", nil, "", "", 0)
	if err != nil {
		return err
	}
	next := make(map[string]*vdaVehicle, len(vehicles))
	for i := range vehicles {
		v := &vehicles[i]
		serial := v.Code
		manufacturer := a.Cfg.VDAManufacturer
		if v.ProtocolMeta != nil {
			if s, ok := v.ProtocolMeta["serialNumber"].(string); ok && s != "" {
				serial = s
			}
			if m, ok := v.ProtocolMeta["manufacturer"].(string); ok && m != "" {
				manufacturer = m
			}
		}
		next[serial] = &vdaVehicle{ID: v.ID, Code: v.Code, MapID: v.MapID, TypeCode: v.TypeCode,
			Manufacturer: manufacturer, Serial: serial, Protocol: v.Protocol}
	}
	a.mu.Lock()
	a.vehicles = next
	a.mu.Unlock()
	return nil
}

func (a *VDAAdapter) onConnect() {
	prefix := strings.TrimSuffix(a.Cfg.MQTTTopic, "/")
	topics := []string{
		prefix + "/+/+/" + vdaChannelState,
		prefix + "/+/+/" + vdaChannelConnection,
		prefix + "/+/+/" + vdaChannelFactsheet,
	}
	for _, t := range topics {
		if err := a.Client.Subscribe(t, 1); err != nil {
			a.Logger.Warn("VDA5050 订阅失败", "topic", t, "err", err)
		}
	}
	a.Logger.Info("VDA5050 已订阅车辆主题", "topics", topics)
}

func (a *VDAAdapter) onMessage(topic string, payload []byte) {
	parts := strings.Split(strings.Trim(topic, "/"), "/")
	if len(parts) < 4 {
		return
	}
	channel := parts[len(parts)-1]
	serial := parts[len(parts)-2]
	a.mu.RLock()
	v := a.vehicles[serial]
	a.mu.RUnlock()
	if v == nil {
		return
	}
	switch channel {
	case vdaChannelState:
		a.handleState(v, payload)
	case vdaChannelConnection:
		a.handleConnection(v, payload)
	case vdaChannelFactsheet:
		a.Logger.Info("VDA5050 factsheet 已接收", "vehicle", v.Code)
	}
}

func (a *VDAAdapter) runtimeFor(v *vdaVehicle) *vdaRuntime {
	a.mu.Lock()
	defer a.mu.Unlock()
	rt := a.runtimes[v.Serial]
	if rt == nil {
		rt = &vdaRuntime{Serial: v.Serial, Vehicle: v}
		a.runtimes[v.Serial] = rt
	}
	rt.Vehicle = v
	return rt
}

func (a *VDAAdapter) handleState(v *vdaVehicle, payload []byte) {
	var st vdaState
	if err := json.Unmarshal(payload, &st); err != nil {
		a.Logger.Warn("VDA5050 state 解析失败", "vehicle", v.Code, "err", err)
		return
	}
	rt := a.runtimeFor(v)
	now := time.Now()
	status, internal := mapVDAStatus(&st)
	battery := int(st.BatteryState.BatteryCharge + 0.5)
	pos := store.Position{FloorID: rt.Pos.FloorID, StationID: rt.Pos.StationID, AreaID: rt.Pos.AreaID}
	if st.AgvPosition != nil {
		pos.X, pos.Y, pos.Yaw = st.AgvPosition.X, st.AgvPosition.Y, st.AgvPosition.Theta
		pos.At = &now
	}
	a.mu.Lock()
	prevStatus := rt.Status
	prevOrder := rt.OrderID
	prevNode := rt.LastNodeSeq
	rt.LastStateAt = now
	rt.Status = status
	rt.Battery = battery
	rt.Pos = pos
	rt.OrderID = st.OrderID
	rt.LastNodeSeq = st.LastNodeSequenceID
	rt.Online = true
	rt.Charging = st.BatteryState.Charging
	a.mu.Unlock()

	// 心跳落库（每辆车最多 1s 一次，避免 500 车高频写放大）
	if now.Sub(rt.LastPersist) >= time.Second {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := a.Store.ApplyVehicleTelemetry(ctx, v.ID, status, internal, battery, pos, now); err != nil {
			a.Logger.Warn("VDA5050 状态落库失败", "vehicle", v.Code, "err", err)
		}
		cancel()
		a.mu.Lock()
		rt.LastPersist = now
		a.mu.Unlock()
	}

	a.publishEvent(v, "vehicle.telemetry", map[string]any{
		"vehicleId": v.ID, "vehicleCode": v.Code, "status": status, "battery": battery, "position": pos,
		"orderId": st.OrderID, "lastNodeSequenceId": st.LastNodeSequenceID,
	})
	if prevStatus != status {
		a.publishEvent(v, "vehicle.status", map[string]any{"vehicleId": v.ID, "vehicleCode": v.Code,
			"status": status, "internalStatus": internal})
	}
	if len(st.Errors) > 0 {
		a.publishEvent(v, "vehicle.fault", map[string]any{"vehicleId": v.ID, "vehicleCode": v.Code,
			"errors": st.Errors, "errorLevel": worstErrorLevel(st.Errors)})
	}
	// 订单确认与节点推进（VEH-002：无"已下发未收到"静默失败）
	if st.OrderID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		nodeCount := rt.OrderNodes
		state := "accepted"
		if st.LastNodeSequenceID > 0 {
			state = "running"
		}
		if nodeCount > 0 && st.LastNodeSequenceID >= nodeCount-1 && !st.Driving {
			state = "finished"
		}
		if prevOrder != st.OrderID || prevNode != st.LastNodeSequenceID || rt.LastOrderState != state {
			a.Store.UpdateVehicleOrderState(ctx, st.OrderID, state, "")
			a.publishEvent(v, "order.ack", map[string]any{"vehicleId": v.ID, "orderId": st.OrderID,
				"orderUpdateId": st.OrderUpdateID, "state": state, "lastNodeSequenceId": st.LastNodeSequenceID,
				"lastNodeId": st.LastNodeID})
			a.mu.Lock()
			rt.LastOrderState = state
			a.mu.Unlock()
		}
		if prevNode != st.LastNodeSequenceID && st.LastNodeID != "" {
			a.publishEvent(v, "vehicle.node_reached", map[string]any{"vehicleId": v.ID, "vehicleCode": v.Code,
				"taskId": "", "nodeId": st.LastNodeID, "seq": st.LastNodeSequenceID, "orderId": st.OrderID})
		}
	}
	// 即时动作结果回写 vehicle_command（已生效/失败）
	for _, as := range st.ActionStates {
		if strings.HasPrefix(as.ActionID, "cmd-") && (as.ActionStatus == "FINISHED" || as.ActionStatus == "FAILED") {
			state := "acked"
			if as.ActionStatus == "FAILED" {
				state = "failed"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			a.Store.UpdateVehicleCommandState(ctx, strings.TrimPrefix(as.ActionID, "cmd-"), state, as.ResultDescription)
			cancel()
			a.publishEvent(v, "vehicle.command", map[string]any{"commandId": strings.TrimPrefix(as.ActionID, "cmd-"),
				"vehicleId": v.ID, "command": as.ActionType, "state": state, "error": as.ResultDescription})
		}
	}
}

func worstErrorLevel(errs []vdaError) string {
	level := "warning"
	for _, e := range errs {
		switch e.ErrorLevel {
		case "FATAL", "fatal":
			return "fatal"
		case "SERIOUS", "serious":
			level = "serious"
		}
	}
	return level
}

// mapVDAStatus 将车端私有状态稳定映射到 7 种对外状态（VEH-006）。
func mapVDAStatus(st *vdaState) (string, string) {
	internal := fmt.Sprintf("driving=%t;order=%s;node=%d;op=%s", st.Driving, st.OrderID, st.LastNodeSequenceID, st.OperatingMode)
	switch {
	case len(st.Errors) > 0 || st.SafetyState.EStop == "AUTOACK" || st.SafetyState.EStop == "MANUAL":
		return "error", internal
	case st.OperatingMode == "MANUAL":
		return "manual", internal
	case st.BatteryState.Charging:
		return "charging", internal
	case st.Driving:
		return "work", internal
	case st.OrderID != "":
		return "transition", internal
	default:
		return "idle", internal
	}
}

func (a *VDAAdapter) handleConnection(v *vdaVehicle, payload []byte) {
	var c vdaGlobalConnection
	if err := json.Unmarshal(payload, &c); err != nil {
		return
	}
	rt := a.runtimeFor(v)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	switch c.ConnectionState {
	case "ONLINE":
		connectionID := fmt.Sprintf("%s-%d", v.Serial, time.Now().UnixNano())
		a.Store.OpenVehicleSession(ctx, v.ID, connectionID, "mqtt", "vda5050")
		a.mu.Lock()
		rt.Online = true
		oldConn := rt.ConnectionID
		rt.ConnectionID = connectionID
		a.mu.Unlock()
		if oldConn != "" {
			a.Store.CloseVehicleSession(ctx, v.ID, oldConn, "reconnect")
		}
		a.publishEvent(v, "vehicle.status", map[string]any{"vehicleId": v.ID, "vehicleCode": v.Code, "status": "idle",
			"connectionState": "ONLINE"})
		a.resumeOrders(ctx, v)
	case "OFFLINE", "CONNECTIONBROKEN":
		_ = a.Store.MarkVehicleOffline(ctx, v.ID)
		a.mu.Lock()
		conn := rt.ConnectionID
		rt.Online = false
		a.mu.Unlock()
		if conn != "" {
			a.Store.CloseVehicleSession(ctx, v.ID, conn, c.ConnectionState)
		}
		a.publishEvent(v, "vehicle.status", map[string]any{"vehicleId": v.ID, "vehicleCode": v.Code, "status": "offline",
			"connectionState": c.ConnectionState})
	}
}

// resumeOrders 重连后恢复未完成订单（VDA5050 orderUpdateId 递增）。
func (a *VDAAdapter) resumeOrders(ctx context.Context, v *vdaVehicle) {
	orders, err := a.Store.PendingOrders(ctx, v.ID)
	if err != nil {
		a.Logger.Warn("读取待续传订单失败", "vehicle", v.Code, "err", err)
		return
	}
	for _, o := range orders {
		var payload map[string]any
		if err := json.Unmarshal(o.Payload, &payload); err != nil {
			continue
		}
		payload["orderUpdateId"] = o.UpdateID + 1
		body := a.buildOrder(v, payload, o.OrderID)
		body.OrderUpdateID = o.UpdateID + 1
		raw, _ := json.Marshal(body)
		if err := a.Client.Publish(a.topic(v, vdaChannelOrder), raw, 1); err != nil {
			a.Logger.Warn("续传订单失败", "vehicle", v.Code, "orderId", o.OrderID, "err", err)
			continue
		}
		a.Store.UpdateVehicleOrderState(ctx, o.OrderID, "issued", "")
		a.Logger.Info("重连后已续传订单", "vehicle", v.Code, "orderId", o.OrderID, "orderUpdateId", body.OrderUpdateID)
	}
}

func (a *VDAAdapter) checkTimeouts(ctx context.Context) {
	now := time.Now()
	a.mu.Lock()
	type stale struct{ v *vdaVehicle; conn string }
	var list []stale
	for _, rt := range a.runtimes {
		if rt.Online && !rt.LastStateAt.IsZero() && now.Sub(rt.LastStateAt) > vdaStateTimeout {
			list = append(list, stale{rt.Vehicle, rt.ConnectionID})
			rt.Online = false
		}
	}
	a.mu.Unlock()
	for _, s := range list {
		_ = a.Store.MarkVehicleOffline(ctx, s.v.ID)
		if s.conn != "" {
			a.Store.CloseVehicleSession(ctx, s.v.ID, s.conn, "state timeout")
		}
		a.publishEvent(s.v, "vehicle.status", map[string]any{"vehicleId": s.v.ID, "vehicleCode": s.v.Code,
			"status": "offline", "reason": "状态上报超时"})
		a.Logger.Warn("VDA5050 状态超时，车辆置离线", "vehicle", s.v.Code)
	}
}

// PublishOrder 由命令流调用：构造并下发 VDA5050 订单。
func (a *VDAAdapter) publishOrderCommand(ctx context.Context, mapID string, payload map[string]any) {
	vid := str(payload, "vehicleId")
	orderID := str(payload, "orderId")
	if orderID == "" {
		orderID = uuid.NewString()
	}
	a.mu.RLock()
	var v *vdaVehicle
	for _, cand := range a.vehicles {
		if cand.ID == vid {
			v = cand
			break
		}
	}
	a.mu.RUnlock()
	if v == nil {
		a.Logger.Warn("订单车辆不在 VDA5050 映射中", "vehicleId", vid)
		return
	}
	body := a.buildOrder(v, payload, orderID)
	raw, err := json.Marshal(body)
	if err != nil {
		return
	}
	if err := a.Client.Publish(a.topic(v, vdaChannelOrder), raw, 1); err != nil {
		a.Logger.Warn("VDA5050 订单下发失败", "vehicle", v.Code, "orderId", orderID, "err", err)
		a.Store.UpdateVehicleOrderState(ctx, orderID, "failed", err.Error())
		return
	}
	a.Store.InsertVehicleOrder(ctx, orderID, v.ID, str(payload, "taskId"), body.OrderUpdateID, raw)
	rt := a.runtimeFor(v)
	a.mu.Lock()
	rt.HeaderID++
	rt.OrderID = orderID
	rt.OrderNodes = len(body.Nodes)
	a.mu.Unlock()
	a.publishEvent(v, "order.ack", map[string]any{"vehicleId": v.ID, "orderId": orderID, "state": "issued",
		"orderUpdateId": body.OrderUpdateID})
}

func (a *VDAAdapter) buildOrder(v *vdaVehicle, payload map[string]any, orderID string) *vdaOrder {
	rt := a.runtimeFor(v)
	a.mu.Lock()
	rt.HeaderID++
	headerID := rt.HeaderID
	a.mu.Unlock()
	body := &vdaOrder{vdaHeader: a.header(v, headerID), OrderID: orderID,
		OrderUpdateID: intNum(payload["orderUpdateId"])}
	// 优先使用调度下发的分段节点；兼容仅有 stations 的旧消息。
	type nodeInput struct {
		NodeID      string  `json:"nodeId"`
		StationID   string  `json:"stationId"`
		SequenceID  int     `json:"sequenceId"`
		FloorID     int     `json:"floorId"`
		X           float64 `json:"x"`
		Y           float64 `json:"y"`
		Yaw         float64 `json:"yaw"`
		ActionType  string  `json:"actionType"`
	}
	var nodes []nodeInput
	if raw, ok := payload["nodes"]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &nodes)
	}
	if len(nodes) == 0 {
		if raw, ok := payload["stations"]; ok {
			b, _ := json.Marshal(raw)
			var stations []string
			_ = json.Unmarshal(b, &stations)
			for i, st := range stations {
				nodes = append(nodes, nodeInput{NodeID: st, StationID: st, SequenceID: i + 1})
			}
		} else {
			target := str(payload, "targetStation")
			if target != "" {
				nodes = []nodeInput{{NodeID: target, StationID: target, SequenceID: 1}}
			}
		}
	}
	actionType := str(payload, "actionType")
	for i, n := range nodes {
		if n.NodeID == "" {
			n.NodeID = n.StationID
		}
		if n.SequenceID == 0 {
			n.SequenceID = i + 1
		}
		node := vdaNode{NodeID: n.NodeID, SequenceID: n.SequenceID, Released: true,
			NodePosition: &vdaPosition{X: n.X, Y: n.Y, Theta: n.Yaw, MapID: v.MapID, PositionInitialized: true}}
		if i == len(nodes)-1 && actionType != "" {
			node.Actions = []vdaAction{{ActionType: vdaActionType(actionType), ActionID: fmt.Sprintf("act-%s-%d", orderID, i+1),
				BlockingType: "HARD", ActionParameters: []vdaActionParameter{{Key: "stationId", Value: n.StationID}}}}
		}
		body.Nodes = append(body.Nodes, node)
	}
	if raw, ok := payload["edges"]; ok {
		b, _ := json.Marshal(raw)
		var edges []string
		_ = json.Unmarshal(b, &edges)
		for i, eid := range edges {
			if i+1 >= len(body.Nodes) {
				break
			}
			body.Edges = append(body.Edges, vdaEdge{EdgeID: eid, SequenceID: i + 1, Released: true,
				StartNodeID: body.Nodes[i].NodeID, EndNodeID: body.Nodes[i+1].NodeID})
		}
	}
	return body
}

func vdaActionType(taskType string) string {
	switch taskType {
	case "load":
		return "pick"
	case "unload":
		return "drop"
	default:
		return taskType
	}
}

func (a *VDAAdapter) header(v *vdaVehicle, headerID int) vdaHeader {
	return vdaHeader{HeaderID: headerID, Timestamp: store.NowISO(), Version: a.Cfg.VDAVersion,
		Manufacturer: v.Manufacturer, SerialNumber: v.Serial}
}

func (a *VDAAdapter) topic(v *vdaVehicle, channel string) string {
	return fmt.Sprintf("%s/%s/%s/%s", strings.TrimSuffix(a.Cfg.MQTTTopic, "/"), v.Manufacturer, v.Serial, channel)
}

func (a *VDAAdapter) publishEvent(v *vdaVehicle, typ string, payload map[string]any) {
	ev := map[string]any{"eventId": "evt-" + uuid.NewString(), "type": typ, "version": 1,
		"occurredAt": store.NowISO(), "mapId": v.MapID, "shardKey": v.MapID, "traceId": uuid.NewString()[:16],
		"payload": payload}
	raw, _ := json.Marshal(ev)
	_ = a.RDB.XAdd(context.Background(), &redis.XAddArgs{Stream: rdb.StreamKey(a.Cfg.Env, "ev:vehicle", v.MapID),
		MaxLen: 50000, Approx: true, Values: map[string]any{"event": string(raw), "type": typ}}).Err()
}

// publishInstantAction 下发即时动作（暂停/恢复/取消/充电）。
func (a *VDAAdapter) publishInstantAction(ctx context.Context, v *vdaVehicle, actionType, actionID string, params []vdaActionParameter) {
	rt := a.runtimeFor(v)
	a.mu.Lock()
	rt.HeaderID++
	headerID := rt.HeaderID
	a.mu.Unlock()
	body := vdaInstantActions{vdaHeader: a.header(v, headerID),
		InstantActions: []vdaAction{{ActionType: actionType, ActionID: actionID, BlockingType: "NONE", ActionParameters: params}}}
	raw, _ := json.Marshal(body)
	if err := a.Client.Publish(a.topic(v, vdaChannelInstantActions), raw, 1); err != nil {
		a.Logger.Warn("VDA5050 即时动作下发失败", "vehicle", v.Code, "action", actionType, "err", err)
		return
	}
	a.publishEvent(v, "vehicle.command", map[string]any{"commandId": strings.TrimPrefix(actionID, "cmd-"),
		"vehicleId": v.ID, "command": actionType, "state": "issued"})
}

func (a *VDAAdapter) vehicleByID(id string) *vdaVehicle {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, v := range a.vehicles {
		if v.ID == id {
			return v
		}
	}
	return nil
}

// routeVDACommand 将调度命令翻译为 VDA5050 订单/即时动作（VEH-002/VEH-007）。
func (a *VDAAdapter) routeVDACommand(ctx context.Context, mapID string, env cmdEnvelope) {
	vid := str(env.Payload, "vehicleId")
	v := a.vehicleByID(vid)
	if v == nil {
		return
	}
	commandID := str(env.Payload, "commandId")
	switch env.Type {
	case "vehicle.order":
		a.publishOrderCommand(ctx, mapID, env.Payload)
	case "vehicle.charge":
		target := intNum(env.Payload["targetSoc"])
		a.publishInstantAction(ctx, v, "startCharging", "cmd-"+commandID,
			[]vdaActionParameter{{Key: "targetSOC", Value: target}})
	case "vehicle.control":
		action := ""
		switch str(env.Payload, "command") {
		case "pause":
			action = "startPause"
		case "resume", "auto":
			action = "stopPause"
		case "cancel_task":
			action = "cancelOrder"
		case "to_charge":
			action = "startCharging"
		case "to_standby":
			action = "startPause"
		case "manual":
			action = "startPause"
		}
		if action == "" {
			return
		}
		a.publishInstantAction(ctx, v, action, "cmd-"+commandID, nil)
	}
}
