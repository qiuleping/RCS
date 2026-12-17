package domain

// 契约口径枚举（api-contract.md 8.2）。界面与接口只输出这里的值。

const (
	TaskWait          = "wait"
	TaskDispatch      = "dispatch"
	TaskLoad          = "load"
	TaskUnload        = "unload"
	TaskFinished      = "finished"
	TaskFinishedManual = "finished_manual"
	TaskFailed        = "failed"
	TaskCancel        = "cancel"
)

var TaskStatuses = []string{TaskWait, TaskDispatch, TaskLoad, TaskUnload, TaskFinished, TaskFinishedManual, TaskFailed, TaskCancel}
var TaskTypes = []string{"wait", "standby", "load", "unload", "charge", "scan", "weight", "modify_token", "wait_count_down"}
var Priorities = []string{"high", "normal", "low", "none"}
var AGVStatuses = []string{"manual", "idle", "work", "charging", "offline", "error", "transition"}
var AreaStates = []string{"normal", "locking", "locked", "clearing", "disabled"}
var AlarmLevels = []string{"info", "warn", "error", "critical"}
var AlarmStatuses = []string{"active", "acked", "closed", "suppressed"}
var ElevatorPhases = []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"}

func IsTerminal(status string) bool {
	switch status {
	case TaskFinished, TaskFinishedManual, TaskFailed, TaskCancel:
		return true
	}
	return false
}

func Contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// PriorityRank 数值越小优先级越高，用于队列排序。
func PriorityRank(p string) int {
	switch p {
	case "high":
		return 0
	case "normal":
		return 1
	case "low":
		return 2
	default:
		return 3
	}
}

// AGVSeverity 多状态并存时取最严重者（api-contract 8.2）。
func AGVSeverity(status string) int {
	switch status {
	case "offline":
		return 6
	case "error":
		return 5
	case "manual":
		return 4
	case "charging":
		return 3
	case "work":
		return 2
	case "transition":
		return 1
	default:
		return 0
	}
}
