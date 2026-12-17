package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/qiuleping/RCS/internal/domain"
	"github.com/qiuleping/RCS/internal/store"
)

// advanceTasks 驱动任务动作与状态机（sched 是任务状态的唯一写者）。
func (s *Scheduler) advanceTasks(ctx context.Context, rt *mapRuntime, now time.Time) {
	s.mu.Lock()
	tasks := make([]*runtimeTask, 0, len(rt.Tasks))
	for _, t := range rt.Tasks {
		tasks = append(tasks, t)
	}
	s.mu.Unlock()

	for _, t := range tasks {
		if domain.IsTerminal(t.Task.Status) {
			s.removeTask(rt, t)
			continue
		}
		seq := firstPending(t.Actions)
		if seq == 0 {
			s.finishTask(ctx, rt, t, now, "全部动作已完成")
			continue
		}
		action := t.Actions[seq-1]
		if !t.Ordered || t.Seq != seq {
			_ = s.Store.StartAction(ctx, t.Task.ID, seq)
			s.publishOrder(ctx, rt, t.VehicleID, t.Task.ID, seq, action.Station)
			s.mu.Lock()
			t.Ordered = true
			t.Seq = seq
			t.OrderAt = now
			t.ArrivedAt = time.Time{}
			s.mu.Unlock()
		}

		arrived := !t.ArrivedAt.IsZero()
		if !arrived {
			if rv := rt.veh(t.VehicleID); rv != nil {
				if rv.Pos.StationID == action.Station || near(rt, rv.Pos, action.Station, 1.2) {
					s.mu.Lock()
					t.ArrivedAt = now
					s.mu.Unlock()
					arrived = true
				}
			}
		}

		if arrived && now.Sub(t.ArrivedAt) >= 1200*time.Millisecond {
			_ = s.Store.FinishAction(ctx, t.Task.ID, seq)
			s.mu.Lock()
			t.Actions[seq-1].Status = "done"
			t.Ordered = false
			s.mu.Unlock()

			next := firstPending(t.Actions)
			if next == 0 {
				s.finishTask(ctx, rt, t, now, "动作完成，任务结束")
				continue
			}
			nextType := t.Actions[next-1].Type
			// 状态机推进：dispatch→load/unload，load→unload
			if t.Task.Status == domain.TaskDispatch {
				to := domain.TaskLoad
				if nextType == "unload" {
					to = domain.TaskUnload
				}
				s.move(ctx, t, to, "进入执行阶段")
			} else if t.Task.Status == domain.TaskLoad && nextType == "unload" {
				s.move(ctx, t, domain.TaskUnload, "取货完成，前往放货位")
			}
			_ = s.Store.StartAction(ctx, t.Task.ID, next)
			s.publishOrder(ctx, rt, t.VehicleID, t.Task.ID, next, t.Actions[next-1].Station)
			s.mu.Lock()
			t.Ordered = true
			t.Seq = next
			t.OrderAt = now
			t.ArrivedAt = time.Time{}
			s.mu.Unlock()
			continue
		}

		if t.Ordered && now.Sub(t.OrderAt) > 90*time.Second {
			s.failTask(ctx, rt, t, fmt.Sprintf("动作 %d（%s）执行超时", seq, action.Type))
		}
	}
}

func (s *Scheduler) move(ctx context.Context, t *runtimeTask, to, reason string) bool {
	task, err := s.Store.TransitionTask(ctx, store.TransitionInput{TaskID: t.Task.ID, From: t.Task.Status, To: to,
		Source: "system", Operator: "rcs-sched", Reason: reason, VehicleID: t.VehicleID})
	if err != nil {
		s.Logger.Warn("任务状态推进失败", "taskId", t.Task.ID, "from", t.Task.Status, "to", to, "err", err)
		return false
	}
	t.Task = *task
	return true
}

func (s *Scheduler) finishTask(ctx context.Context, rt *mapRuntime, t *runtimeTask, now time.Time, reason string) {
	if t.Task.Status == domain.TaskDispatch && !s.move(ctx, t, domain.TaskLoad, reason) {
		return
	}
	if t.Task.Status == domain.TaskLoad && !s.move(ctx, t, domain.TaskUnload, reason) {
		return
	}
	if t.Task.Status == domain.TaskUnload {
		s.move(ctx, t, domain.TaskFinished, reason)
	}
	if !domain.IsTerminal(t.Task.Status) {
		return
	}
	s.releaseVehicle(rt, t.VehicleID, now)
	s.removeTask(rt, t)
}

func (s *Scheduler) failTask(ctx context.Context, rt *mapRuntime, t *runtimeTask, reason string) {
	_ = s.Store.FailAction(ctx, t.Task.ID, t.Seq, reason)
	if t.Task.Status == domain.TaskDispatch || t.Task.Status == domain.TaskLoad || t.Task.Status == domain.TaskUnload {
		task, err := s.Store.TransitionTask(ctx, store.TransitionInput{TaskID: t.Task.ID, From: t.Task.Status, To: domain.TaskFailed,
			Source: "system", Operator: "rcs-sched", Reason: reason, FailReason: reason, VehicleID: t.VehicleID})
		if err == nil {
			t.Task = *task
		} else {
			s.Logger.Warn("任务置失败失败", "taskId", t.Task.ID, "err", err)
		}
	}
	s.releaseVehicle(rt, t.VehicleID, time.Now())
	s.removeTask(rt, t)
}

func (s *Scheduler) releaseVehicle(rt *mapRuntime, vehicleID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rv, ok := rt.Vehicles[vehicleID]; ok && rv.TaskID != "" {
		rv.TaskID = ""
		rv.Status = "idle"
		rv.IdleSince = now
		rv.ArrivedAt = time.Time{}
		rv.ArrivedSeq = 0
		s.publishStatus(rt.Graph.MapID, vehicleID, "idle")
	}
}

func (s *Scheduler) removeTask(rt *mapRuntime, t *runtimeTask) {
	s.mu.Lock()
	delete(rt.Tasks, t.Task.ID)
	s.mu.Unlock()
}

func firstPending(actions []store.TaskAction) int {
	for _, a := range actions {
		if a.Status != "done" && a.Status != "skipped" {
			return a.Seq
		}
	}
	return 0
}

func near(rt *mapRuntime, pos store.Position, station string, tolerance float64) bool {
	st, ok := rt.Graph.Station(station)
	if !ok || pos.FloorID != st.FloorID {
		return false
	}
	dx, dy := pos.X-st.X, pos.Y-st.Y
	return dx*dx+dy*dy <= tolerance*tolerance
}
