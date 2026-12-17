package algo

import "time"

// PlanInput 路径规划插件输入（契约 4.2）。
type PlanInput struct {
	Meta      SnapshotMeta     `json:"meta"`
	RequestID string           `json:"requestId"`
	Reason    string           `json:"reason"`
	Vehicle   VehicleProfile   `json:"vehicle"`
	Waypoints []Waypoint       `json:"waypoints"`
	Graph     GraphView        `json:"-"`
	Dynamic   DynamicView      `json:"dynamic"`
	Elevators []ElevatorOption `json:"elevators"`
	Weights   PlanWeights      `json:"weights"`
	Budget    time.Duration    `json:"budget"`
	Params    map[string]any   `json:"params"`
}

// Waypoint 途经点。Kind 取 start/pick/drop/via/goal。
type Waypoint struct {
	Station StationRef `json:"station"`
	Kind    string     `json:"kind"`
}

// GraphView 只读地图访问器，避免把整图复制给插件。
// 地图标识与版本取自 PlanInput.Meta，接口只暴露契约要求的三个访问器。
type GraphView interface {
	Station(id string) (StationRef, bool)
	EdgesFrom(stationID string) []EdgeView
	Connectors() []ConnectorView
}

// EdgeView 只读边视图。
type EdgeView struct {
	EdgeID       string             `json:"edgeId"`
	From         string             `json:"from"`
	To           string             `json:"to"`
	Direction    string             `json:"direction"` // oneway/bidirectional
	LengthM      float64            `json:"lengthM"`
	MaxSpeedMPS  float64            `json:"maxSpeedMps"`
	RoadClass    string             `json:"roadClass"` // main/branch
	CostWeight   float64            `json:"costWeight"`
	AllowedTypes []string           `json:"allowedTypes"` // 空=全部
	SpeedByType  map[string]float64 `json:"speedByType"`
}

// ConnectorView 垂直通道连接关系（v1.0 仅 elevator）。
type ConnectorView struct {
	Type         string         `json:"type"`
	ID           string         `json:"id"`
	Halls        map[int]string `json:"halls"`  // floor -> hall stationID
	Inside       map[int]string `json:"inside"` // floor -> inside stationID
	ServedFloors []int          `json:"servedFloors"`
}

// DynamicView 动态代价与禁行（只读）。
type DynamicView struct {
	ClosedEdges    map[string]string   `json:"closedEdges"`
	ClosedStations map[string]string   `json:"closedStations"`
	Congestion     map[string]float64  `json:"congestion"`
	LockedBy       map[string]string   `json:"lockedBy"`
	AreaState      map[string]string   `json:"areaState"`
	ForbiddenTypes map[string][]string `json:"forbiddenTypes"`
}

// ElevatorOption 电梯候选（宿主估计等待与乘梯时间）。
type ElevatorOption struct {
	ElevatorID   string  `json:"elevatorId"`
	ServedFloors []int   `json:"servedFloors"`
	State        string  `json:"state"` // idle/running/door_open/fault/offline/disabled
	CurrentFloor int     `json:"currentFloor"`
	Direction    string  `json:"direction"`
	Capacity     int     `json:"capacity"`
	QueueLen     int     `json:"queueLen"`
	EstWaitSec   float64 `json:"estWaitSec"`
	EstRideSec   float64 `json:"estRideSec"`
}

// PlanWeights 代价权重（契约 4.2）。
type PlanWeights struct {
	Length       float64 `json:"length"`
	Time         float64 `json:"time"`
	RoadClass    float64 `json:"roadClass"`
	Congestion   float64 `json:"congestion"`
	Turn         float64 `json:"turn"`
	ElevatorWait float64 `json:"elevatorWait"`
	Reverse      float64 `json:"reverse"`
}

// PlanOutput 路径规划输出（契约 4.3）。
type PlanOutput struct {
	Segments        []PlanSegment    `json:"segments"`
	TotalCost       float64          `json:"totalCost"`
	LengthM         float64          `json:"lengthM"`
	EtaSec          float64          `json:"etaSec"`
	ElevatorChoices []ElevatorChoice `json:"elevatorChoices"`
	Reasons         []DecisionReason `json:"reasons"`
	Meta            map[string]any   `json:"meta"`
}

// PlanSegment 同层路径段。Edges 长度必须等于 len(Stations)-1。
type PlanSegment struct {
	FloorID  int      `json:"floorId"`
	Stations []string `json:"stations"`
	Edges    []string `json:"edges"`
	EnterVia string   `json:"enterVia"` // elevator_hall / elevator_inside / ""
	ExitVia  string   `json:"exitVia"`
	Cost     float64  `json:"cost"`
	EtaSec   float64  `json:"etaSec"`
	LengthM  float64  `json:"lengthM"`
}

// ElevatorChoice 电梯选择结果。
type ElevatorChoice struct {
	ElevatorID    string  `json:"elevatorId"`
	FromFloor     int     `json:"fromFloor"`
	ToFloor       int     `json:"toFloor"`
	HallStation   string  `json:"hallStation"`
	InsideStation string  `json:"insideStation"`
	EstWaitSec    float64 `json:"estWaitSec"`
	EstRideSec    float64 `json:"estRideSec"`
	Reason        string  `json:"reason"`
}

// DecisionReason 路线可解释条目。
type DecisionReason struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Detail  map[string]any `json:"detail,omitempty"`
}
