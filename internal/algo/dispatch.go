package algo

import "time"

// DispatchInput 派单插件输入（契约 3.2）。宿主传入不可变快照，插件不得修改。
type DispatchInput struct {
	Meta       SnapshotMeta      `json:"meta"`
	Task       TaskSnapshot      `json:"task"`
	Candidates []VehicleSnapshot `json:"candidates"`
	Map        DispatchMapView   `json:"map"`
	Load       LoadView          `json:"load"`
	History    DispatchHistory   `json:"history"`
	Params     map[string]any    `json:"params"`
}

// DispatchMapView 派单所需的只读地图视图。
type DispatchMapView struct {
	Areas       []AreaLoadView    `json:"areas"`
	StationArea map[string]string `json:"stationArea"`
	// TravelTimeFn 仅做静态距离/限速估算，由宿主注入；不得在插件内缓存闭包。
	TravelTimeFn func(from, to StationRef) (seconds float64, ok bool) `json:"-"`
}

// AreaLoadView 区域负载。
type AreaLoadView struct {
	AreaID   string `json:"areaId"`
	Vehicles int    `json:"vehicles"`
	Capacity int    `json:"capacity"` // 0=不限
	State    string `json:"state"`
}

// LoadView 负载视图。
type LoadView struct {
	ActiveTasksByVehicle map[string]int `json:"activeTasksByVehicle"`
	PendingTasksByArea   map[string]int `json:"pendingTasksByArea"`
	PendingByType        map[string]int `json:"pendingByType"`
}

// DispatchHistory 派单历史，用于公平性与防抖。
type DispatchHistory struct {
	LastAssignedAt  map[string]time.Time `json:"lastAssignedAt"`
	AssignedCount1h map[string]int       `json:"assignedCount1h"`
}

// DispatchOutput 派单输出（契约 3.3）。
type DispatchOutput struct {
	VehicleID  string           `json:"vehicleId"` // 空 = 本周期不分配
	Ranked     []CandidateScore `json:"ranked"`
	Reason     string           `json:"reason"`
	Meta       map[string]any   `json:"meta"`
	ValidUntil time.Time        `json:"validUntil,omitempty"`
}

// CandidateScore 候选排序项。
type CandidateScore struct {
	VehicleID string             `json:"vehicleId"`
	Score     float64            `json:"score"`
	ETA       float64            `json:"eta"`
	Breakdown map[string]float64 `json:"breakdown"`
}
