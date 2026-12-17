package algo

import "time"

// ChargingInput 充电策略插件输入（契约 6.2）。
type ChargingInput struct {
	Meta       SnapshotMeta     `json:"meta"`
	Vehicle    ChargingVehicle  `json:"vehicle"`
	Thresholds ChargeThresholds `json:"thresholds"`
	Chargers   []ChargerView    `json:"chargers"`
	Policy     ChargePolicy     `json:"policy"`
	Context    ChargeContext    `json:"context"`
	Params     map[string]any   `json:"params"`
}

// ChargingVehicle 充电决策车辆视图。
type ChargingVehicle struct {
	VehicleID     string        `json:"vehicleId"`
	TypeCode      string        `json:"typeCode"`
	Status        string        `json:"status"`
	Battery       int           `json:"battery"`
	CurrentTask   *TaskSnapshot `json:"currentTask"`
	IdleSince     time.Time     `json:"idleSince"`
	Position      StationRef    `json:"position"`
	Charging      bool          `json:"charging"`
	ChargerID     string        `json:"chargerId"`
	Interruptible bool          `json:"interruptible"`
}

// ChargeThresholds 三段阈值（宿主按车型解析后传入）。
type ChargeThresholds struct {
	Force       int `json:"force"`
	Opportunity int `json:"opportunity"`
	Safe        int `json:"safe"`
	Target      int `json:"target"`
}

// ChargerView 充电桩候选。
type ChargerView struct {
	ResourceID        string     `json:"resourceId"`
	Code              string     `json:"code"`
	State             string     `json:"state"`      // idle/occupied/charging/fault/offline/disabled
	ChargeType        string     `json:"chargeType"` // fast/slow
	FloorID           int        `json:"floorId"`
	Station           StationRef `json:"station"`
	QueueLen          int        `json:"queueLen"`
	EtaFromVehicleSec float64    `json:"etaFromVehicleSec"`
	PowerKW           float64    `json:"powerKw"`
}

// ChargePolicy 充电策略配置。
type ChargePolicy struct {
	NoChargerBehavior  string `json:"noChargerBehavior"` // queue/standby/keep_working
	OpportunityEnabled bool   `json:"opportunityEnabled"`
	AllowInterrupt     bool   `json:"allowInterrupt"`
	MaxQueueLen        int    `json:"maxQueueLen"`
	PreferType         string `json:"preferType"` // fast/slow/any
	ReserveBattery     int    `json:"reserveBattery"`
}

// ChargeContext 充电决策的全局上下文。
type ChargeContext struct {
	PendingTasksForVehicle int       `json:"pendingTasksForVehicle"`
	PendingTasksInArea     int       `json:"pendingTasksInArea"`
	GlobalIdleVehicles     int       `json:"globalIdleVehicles"`
	Now                    time.Time `json:"now"`
}

// ParamBatteryDrainPerSec 到桩途中的电量消耗速率（%/s）。
// 契约 CH-6 只要求“到桩后电量不低于 ReserveBattery”，未定义估算方式，
// 实现以该参数做线性估算（默认 0.01 %/s ≈ 0.6 %/min），属契约缺口的显式补充。
const ParamBatteryDrainPerSec = "batteryDrainPerSec"

// ChargingOutput 充电决策输出（契约 6.3）。
type ChargingOutput struct {
	Action        string         `json:"action"` // charge_now/queue/wait/keep_working/interrupt
	ChargerID     string         `json:"chargerId"`
	TargetSOC     int            `json:"targetSoc"`
	Interruptible bool           `json:"interruptible"`
	Priority      int            `json:"priority"`
	Reason        string         `json:"reason"`
	ValidUntil    time.Time      `json:"validUntil,omitempty"`
	Meta          map[string]any `json:"meta"`
}
