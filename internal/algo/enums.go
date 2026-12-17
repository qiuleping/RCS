package algo

// 对外枚举常量。取值与需求附录 D 及契约各章严格一致，插件不得输出表外值。
const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
	PriorityNone   = "none"

	VehicleStatusManual     = "manual"
	VehicleStatusIdle       = "idle"
	VehicleStatusWork       = "work"
	VehicleStatusCharging   = "charging"
	VehicleStatusOffline    = "offline"
	VehicleStatusError      = "error"
	VehicleStatusTransition = "transition"

	TaskStatusWait     = "wait"
	TaskStatusDispatch = "dispatch"
	TaskStatusLoad     = "load"
	TaskStatusUnload   = "unload"
	TaskStatusFinished = "finished"
	TaskStatusManual   = "finished_manual"
	TaskStatusFailed   = "failed"
	TaskStatusCancel   = "cancel"

	LockTypeStation  = "station"
	LockTypeEdge     = "edge"
	LockTypeJunction = "junction"
	LockTypeArea     = "area"
	LockTypeElevator = "elevator"

	LockModeExclusive = "exclusive"
	LockModeShared    = "shared"

	DenialResourceBusy  = "resource_busy"
	DenialPriorityLower = "priority_lower"
	DenialDeadlockAvoid = "deadlock_avoid"
	DenialCapacityFull  = "capacity_full"
	DenialRetryAfter    = "retry_after"

	PlanReasonRoadClassPreferred = "road_class_preferred"
	PlanReasonDetourCongestion   = "detour_congestion"
	PlanReasonDetourOverLimit    = "detour_over_limit"
	PlanReasonElevatorLowWait    = "elevator_low_wait"
	PlanReasonSameStation        = "same_station"

	ElevatorStateIdle     = "idle"
	ElevatorStateRunning  = "running"
	ElevatorStateDoorOpen = "door_open"
	ElevatorStateFault    = "fault"
	ElevatorStateOffline  = "offline"
	ElevatorStateDisabled = "disabled"

	ChargerStateIdle     = "idle"
	ChargerStateOccupied = "occupied"
	ChargerStateCharging = "charging"
	ChargerStateFault    = "fault"
	ChargerStateOffline  = "offline"
	ChargerStateDisabled = "disabled"

	ChargeActionNow       = "charge_now"
	ChargeActionQueue     = "queue"
	ChargeActionWait      = "wait"
	ChargeActionKeep      = "keep_working"
	ChargeActionInterrupt = "interrupt"

	NoChargerQueue       = "queue"
	NoChargerStandby     = "standby"
	NoChargerKeepWorking = "keep_working"

	ChargeTypeFast = "fast"
	ChargeTypeSlow = "slow"
	ChargeTypeAny  = "any"

	WaypointStart = "start"
	WaypointPick  = "pick"
	WaypointDrop  = "drop"
	WaypointVia   = "via"
	WaypointGoal  = "goal"

	PlanTriggerDispatch     = "dispatch"
	PlanTriggerReplan       = "replan"
	PlanTriggerLock         = "lock"
	PlanTriggerVehicleFault = "vehicle_fault"
	PlanTriggerPriority     = "priority"
	PlanTriggerMapPublish   = "map_publish"
	PlanTriggerPrefetch     = "prefetch"

	DeadlockStrategyYield    = "yield"
	DeadlockStrategyReorder  = "reorder"
	DeadlockStrategyRollback = "rollback"
)

var validPriorities = map[string]bool{
	PriorityHigh: true, PriorityNormal: true, PriorityLow: true, PriorityNone: true,
}

var validChargeActions = map[string]bool{
	ChargeActionNow: true, ChargeActionQueue: true, ChargeActionWait: true,
	ChargeActionKeep: true, ChargeActionInterrupt: true,
}

var validLockTypes = map[string]bool{
	LockTypeStation: true, LockTypeEdge: true, LockTypeJunction: true,
	LockTypeArea: true, LockTypeElevator: true,
}

var validLockModes = map[string]bool{LockModeExclusive: true, LockModeShared: true}

var validDenialReasons = map[string]bool{
	DenialResourceBusy: true, DenialPriorityLower: true, DenialDeadlockAvoid: true,
	DenialCapacityFull: true, DenialRetryAfter: true,
}

var validPlanReasons = map[string]bool{
	PlanReasonRoadClassPreferred: true, PlanReasonDetourCongestion: true,
	PlanReasonDetourOverLimit: true, PlanReasonElevatorLowWait: true,
	PlanReasonSameStation: true,
}

// ValidPriority 判断优先级是否在 four-value 枚举内。
func ValidPriority(p string) bool { return validPriorities[p] }

// ValidDenialReason 判断拒绝原因是否在契约 5.3 的 5 值枚举内。
func ValidDenialReason(r string) bool { return validDenialReasons[r] }

// ValidPlanReason 判断路径理由 code 是否在契约 v1.3 的 5 值白名单内
// （v1.3 移除 no_path、补回 detour_over_limit，并保留 same_station）。
func ValidPlanReason(code string) bool { return validPlanReasons[code] }

// ValidChargeAction 判断充电动作是否在 5 值枚举内（CH-1）。
func ValidChargeAction(a string) bool { return validChargeActions[a] }

// ValidLockType 判断锁类型是否合法（TH-1 校验用）。
func ValidLockType(t string) bool { return validLockTypes[t] }

// ValidLockMode 判断锁模式是否合法。
func ValidLockMode(m string) bool { return validLockModes[m] }

// PriorityRank 优先级数值化：high=2、normal=1、low=0，其余为 0。
func PriorityRank(p string) int {
	switch p {
	case PriorityHigh:
		return 2
	case PriorityNormal:
		return 1
	default:
		return 0
	}
}
