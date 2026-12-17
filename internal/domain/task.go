package domain

import "fmt"

// transitions 任务状态机（api-contract 8.1 / architecture 7.4）。
// 终态不可再变更；仅 wait 可取消；人工强制完成只允许 dispatch/load/unload。
var transitions = map[string][]string{
	TaskWait:     {TaskDispatch, TaskCancel},
	TaskDispatch: {TaskLoad, TaskUnload, TaskFailed, TaskFinishedManual},
	TaskLoad:     {TaskUnload, TaskFailed, TaskFinishedManual},
	TaskUnload:   {TaskFinished, TaskFailed, TaskFinishedManual},
}

// CanTransition 返回状态流转是否合法。
func CanTransition(from, to string) bool {
	if IsTerminal(from) {
		return false
	}
	if from == to {
		return false
	}
	for _, t := range transitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// CheckTransition 非法流转返回可读原因。
func CheckTransition(from, to string) error {
	if CanTransition(from, to) {
		return nil
	}
	if IsTerminal(from) {
		return fmt.Errorf("任务已处于终态 %s，不可再变更为 %s", from, to)
	}
	return fmt.Errorf("不允许的状态流转: %s → %s", from, to)
}

// CanCancel 仅 wait 可取消。
func CanCancel(status string) bool { return status == TaskWait }

// CanManualFinish 人工强制完成只允许 dispatch/load/unload。
func CanManualFinish(status string) bool {
	return status == TaskDispatch || status == TaskLoad || status == TaskUnload
}

// CanReprioritize 仅 wait 可调整优先级。
func CanReprioritize(status string) bool { return status == TaskWait }
