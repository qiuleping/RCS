package algo

import "time"

// SnapshotMeta 周期快照元信息（只读）。
type SnapshotMeta struct {
	MapID      string    `json:"mapId"`
	MapVersion int       `json:"mapVersion"`
	CycleID    string    `json:"cycleId"`
	Now        time.Time `json:"now"`
	Seed       int64     `json:"seed"`
}

// StationRef 站点引用。Type 取值见契约 2.3。
type StationRef struct {
	MapID     string  `json:"mapId"`
	StationID string  `json:"stationId"`
	FloorID   int     `json:"floorId"`
	AreaID    string  `json:"areaId"`
	Type      string  `json:"type"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Yaw       float64 `json:"yaw"`
}

// VehicleProfile 车型能力（静态）。
type VehicleProfile struct {
	VehicleID       string   `json:"vehicleId"`
	TypeCode        string   `json:"typeCode"`
	LengthMM        int      `json:"lengthMm"`
	WidthMM         int      `json:"widthMm"`
	HeightMM        int      `json:"heightMm"`
	PayloadKG       int      `json:"payloadKg"`
	MaxSpeedMPS     float64  `json:"maxSpeedMps"`
	AccelMPS2       float64  `json:"accelMps2"`
	MinTurnRadiusMM int      `json:"minTurnRadiusMm"`
	LiftCapable     bool     `json:"liftCapable"`
	Actions         []string `json:"actions"`
}

// VehicleSnapshot 车辆快照。Status 为 7 种对外状态。
type VehicleSnapshot struct {
	VehicleID     string     `json:"vehicleId"`
	Code          string     `json:"code"`
	TypeCode      string     `json:"typeCode"`
	Status        string     `json:"status"`
	Battery       int        `json:"battery"`
	Position      StationRef `json:"position"`
	Pose          [3]float64 `json:"pose"`
	CurrentTaskID string     `json:"currentTaskId"`
	QueueLen      int        `json:"queueLen"`
	IdleSince     time.Time  `json:"idleSince"`
	Token         string     `json:"token"`
	Online        bool       `json:"online"`
	AreaID        string     `json:"areaId"`
	FloorID       int        `json:"floorId"`
}

// TaskSnapshot 任务快照（只读）。
type TaskSnapshot struct {
	TaskID       string           `json:"taskId"`
	ExtTaskID    string           `json:"extTaskId"`
	ClientID     string           `json:"clientId"`
	Priority     string           `json:"priority"`
	Status       string           `json:"status"`
	MapID        string           `json:"mapId"`
	FirstStation StationRef       `json:"firstStation"`
	LastStation  StationRef       `json:"lastStation"`
	Waypoints    []StationRef     `json:"waypoints"`
	Actions      []ActionSnapshot `json:"actions"`
	MachineType  string           `json:"machineType"`
	VehicleCode  string           `json:"vehicleCode"`
	Token        string           `json:"token"`
	CarrierNos   []string         `json:"carrierNos"`
	CreatedAt    time.Time        `json:"createdAt"`
	WaitedMs     int64            `json:"waitedMs"`
	SceneID      string           `json:"sceneId"`
}

// ActionSnapshot 任务动作快照。
type ActionSnapshot struct {
	Seq     int        `json:"seq"`
	Type    string     `json:"type"`
	Station StationRef `json:"station"`
	Layer   int        `json:"layer"`
	Status  string     `json:"status"`
}
