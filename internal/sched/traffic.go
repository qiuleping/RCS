package sched

import (
	"context"
	"time"

	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/domain"
)

// traffic 调用交通管制插件并落锁（v1.0 单机内存锁 + PG 审计/事件）。
func (s *Scheduler) traffic(ctx context.Context, rt *mapRuntime, now time.Time) {
	s.mu.Lock()
	contenders := make([]algo.AccessRequest, 0, 32)
	for vid, rv := range rt.Vehicles {
		if rv.TaskID == "" || rv.Status == "offline" || rv.Status == "error" || rv.Status == "charging" {
			continue
		}
		rtTask := rt.Tasks[rv.TaskID]
		if rtTask == nil {
			continue
		}
		seq := firstPending(rtTask.Actions)
		if seq == 0 {
			continue
		}
		target := rtTask.Actions[seq-1].Station
		if target == "" || target == rv.Pos.StationID {
			continue
		}
		held := []algo.LockRef{}
		for key, owner := range rt.Locks {
			if owner.VehicleID == vid && owner.Lease.After(now) {
				for _, l := range []algo.LockRef{{Type: "station", Key: key}} {
					held = append(held, l)
				}
			}
		}
		contenders = append(contenders, algo.AccessRequest{VehicleID: vid, TaskID: rv.TaskID, Priority: rtTask.Task.Priority,
			Position: stationRef(rt.Graph, rv.Pos.StationID, rv.Pos.FloorID, rv.Pos.AreaID, rv.Pos.X, rv.Pos.Y),
			Requested: []algo.LockRef{{Type: "station", Key: target, Mode: "exclusive"}}, Held: held,
			WaitedMs: now.Sub(rtTask.OrderAt).Milliseconds()})
	}
	locks := algo.LockTableView{Owners: map[string][]algo.LockHolder{}, Leases: map[string]time.Time{}}
	for key, owner := range rt.Locks {
		if owner.Lease.After(now) {
			locks.Owners[key] = []algo.LockHolder{{VehicleID: owner.VehicleID, TaskID: owner.TaskID, Mode: "exclusive", Since: now, LeaseUntil: owner.Lease}}
		}
	}
	s.mu.Unlock()
	if len(contenders) == 0 {
		return
	}
	policy := algo.TrafficPolicy{MaxLeaseMs: 5000, PriorityAgingSec: 60, JunctionExclusive: true, OneWayEnforced: true, MaxWaitBeforeRollbackMs: 60000}
	in := &algo.TrafficInput{Meta: algo.SnapshotMeta{MapID: rt.Graph.MapID, MapVersion: rt.Version, Now: now},
		Contenders: contenders, Locks: locks, Policy: policy}
	out, err := s.Host.InvokeTraffic(ctx, s.PluginTraffic, in)
	if err != nil || out == nil {
		return
	}
	s.mu.Lock()
	for _, g := range out.Grants {
		for _, l := range g.Locks {
			key := l.Key
			prev := rt.Locks[key]
			lease := now.Add(time.Duration(g.LeaseMs) * time.Millisecond)
			rt.Locks[key] = lockOwner{VehicleID: g.VehicleID, TaskID: taskOf(contenders, g.VehicleID), Lease: lease}
			if prev.VehicleID != g.VehicleID {
				s.logLock(ctx, rt.Graph.MapID, "station", key, g.VehicleID, taskOf(contenders, g.VehicleID), "acquire")
			}
		}
	}
	for key, owner := range rt.Locks {
		if !owner.Lease.After(now) {
			delete(rt.Locks, key)
		}
	}
	s.mu.Unlock()
}

func taskOf(list []algo.AccessRequest, vehicleID string) string {
	for _, c := range list {
		if c.VehicleID == vehicleID {
			return c.TaskID
		}
	}
	return ""
}

func (s *Scheduler) logLock(ctx context.Context, mapID, lockType, key, vehicleID, taskID, action string) {
	_, _ = s.Store.PG.Exec(ctx, `INSERT INTO rcs.traffic_lock_event (map_id,lock_type,lock_key,vehicle_id,task_id,action,cycle_id)
		VALUES ($1,$2,$3,NULLIF($4,'')::uuid,NULLIF($5,'')::uuid,$6,$7)`,
		mapID, lockType, key, vehicleID, taskID, action, "cy-"+time.Now().Format("150405.000"))
}

var _ = domain.TaskWait
