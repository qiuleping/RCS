package domain

import "testing"

func TestCanTransition(t *testing.T) {
	valid := [][2]string{
		{TaskWait, TaskDispatch}, {TaskWait, TaskCancel},
		{TaskDispatch, TaskLoad}, {TaskDispatch, TaskUnload}, {TaskDispatch, TaskFailed}, {TaskDispatch, TaskFinishedManual},
		{TaskLoad, TaskUnload}, {TaskLoad, TaskFailed}, {TaskLoad, TaskFinishedManual},
		{TaskUnload, TaskFinished}, {TaskUnload, TaskFailed}, {TaskUnload, TaskFinishedManual},
	}
	for _, p := range valid {
		if !CanTransition(p[0], p[1]) {
			t.Errorf("期望允许 %s → %s", p[0], p[1])
		}
		if err := CheckTransition(p[0], p[1]); err != nil {
			t.Errorf("CheckTransition(%s,%s) 不应报错: %v", p[0], p[1], err)
		}
	}

	invalid := [][2]string{
		{TaskWait, TaskLoad}, {TaskWait, TaskFinished}, {TaskDispatch, TaskWait},
		{TaskLoad, TaskDispatch}, {TaskUnload, TaskLoad},
		{TaskFinished, TaskWait}, {TaskFailed, TaskDispatch}, {TaskCancel, TaskDispatch},
		{TaskWait, TaskWait},
	}
	for _, p := range invalid {
		if CanTransition(p[0], p[1]) {
			t.Errorf("期望拒绝 %s → %s", p[0], p[1])
		}
		if err := CheckTransition(p[0], p[1]); err == nil {
			t.Errorf("CheckTransition(%s,%s) 应报错", p[0], p[1])
		}
	}
}

func TestTaskGuards(t *testing.T) {
	if !CanCancel(TaskWait) || CanCancel(TaskDispatch) || CanCancel(TaskFinished) {
		t.Error("仅 wait 可取消")
	}
	for _, s := range []string{TaskDispatch, TaskLoad, TaskUnload} {
		if !CanManualFinish(s) {
			t.Errorf("%s 应允许人工完成", s)
		}
	}
	for _, s := range []string{TaskWait, TaskFinished, TaskFailed, TaskCancel} {
		if CanManualFinish(s) {
			t.Errorf("%s 不应允许人工完成", s)
		}
	}
	if !CanReprioritize(TaskWait) || CanReprioritize(TaskLoad) {
		t.Error("仅 wait 可调优先级")
	}
}

func TestTerminal(t *testing.T) {
	for _, s := range []string{TaskFinished, TaskFinishedManual, TaskFailed, TaskCancel} {
		if !IsTerminal(s) {
			t.Errorf("%s 应为终态", s)
		}
	}
	for _, s := range []string{TaskWait, TaskDispatch, TaskLoad, TaskUnload} {
		if IsTerminal(s) {
			t.Errorf("%s 不应为终态", s)
		}
	}
}

func TestPriorityAndSeverity(t *testing.T) {
	if PriorityRank("high") >= PriorityRank("normal") || PriorityRank("normal") >= PriorityRank("low") {
		t.Error("优先级排序应为 high < normal < low")
	}
	if AGVSeverity("offline") <= AGVSeverity("error") || AGVSeverity("error") <= AGVSeverity("manual") {
		t.Error("AGV 状态严重度顺序不符合契约")
	}
}
