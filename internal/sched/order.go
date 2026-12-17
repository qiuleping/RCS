package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

// issueOrder 规划分段路径并下发车辆订单（SCH-002/FLR-003；订单含 nodes/edges 供 VDA5050 适配）。
// 返回 false 表示本周期未成功下发（规划失败/重试中），调用方保持任务等待原因。
func (s *Scheduler) issueOrder(ctx context.Context, rt *mapRuntime, t *runtimeTask, seq int, action store.TaskAction, rv *runtimeVehicle) bool {
	now := time.Now()
	if t.Plan == nil {
		if now.Before(t.PlanRetry) {
			return false
		}
		plan, err := s.planRoute(ctx, rt, rv, action.Station, nil, "task:"+t.Task.ID)
		if err != nil {
			t.PlanFails++
			t.PlanRetry = now.Add(5 * time.Second)
			reason := "路径不可用: " + err.Error()
			s.Store.SetTaskWaitReason(ctx, t.Task.ID, reason)
			_, _, _ = s.Store.RaiseAlarm(ctx, store.RaiseAlarmInput{RuleCode: "task_failed", MapID: rt.Graph.MapID,
				Level: "warn", ObjectType: "task", ObjectID: t.Task.ID, TaskID: t.Task.ID,
				Title: "任务路径规划失败", Detail: reason})
			if t.PlanFails >= 6 {
				s.failTask(ctx, rt, t, reason)
			}
			return false
		}
		t.Plan = plan
		t.PlanFails = 0
	}
	orderID := uuid.NewString()
	payload := buildOrderPayload(rt, t, seq, action, rv, orderID)
	raw, _ := jsonMarshal(payload)
	key := rdb.StreamKey(s.Cfg.Env, "cmd:vehicle", rt.Graph.MapID)
	if err := s.RDB.XAdd(ctx, &redis.XAddArgs{Stream: key, MaxLen: 10000, Approx: true,
		Values: map[string]any{"event": string(raw), "type": "vehicle.order"}}).Err(); err != nil {
		s.Logger.Warn("下发车辆订单失败", "vehicleId", t.VehicleID, "err", err)
		return false
	}
	if err := s.Store.InsertVehicleOrder(ctx, orderID, t.VehicleID, t.Task.ID, t.OrderUpdate, raw); err != nil {
		s.Logger.Warn("记录车辆订单失败", "orderId", orderID, "err", err)
	}
	rv.OrderAt = now
	rv.OrderSeq = seq
	rv.TaskID = t.Task.ID
	if rv.Status != "work" {
		rv.Status = "work"
	}
	t.Ordered = true
	t.OrderAt = now
	t.Seq = seq
	t.OrderSeq = seq
	s.Store.ClearTaskWaitReason(ctx, t.Task.ID)
	return true
}

// buildOrderPayload 构造统一订单：分段路径 + 展平节点/边 + 电梯选择 + 动作绑定。
func buildOrderPayload(rt *mapRuntime, t *runtimeTask, seq int, action store.TaskAction, rv *runtimeVehicle, orderID string) map[string]any {
	nodes := make([]map[string]any, 0, 8)
	stations := make([]string, 0, 8)
	edges := make([]string, 0, 8)
	segments := make([]map[string]any, 0, len(t.Plan.Segments))
	seen := map[string]bool{}
	for _, seg := range t.Plan.Segments {
		segments = append(segments, map[string]any{"floorId": seg.FloorID, "stations": seg.Stations,
			"edges": seg.Edges, "enterVia": seg.EnterVia, "exitVia": seg.ExitVia, "etaSec": seg.EtaSec, "lengthM": seg.LengthM})
		for _, st := range seg.Stations {
			// 换层处厅位/梯内位可能相邻重复，保留首个保证序列单调
			if len(stations) > 0 && stations[len(stations)-1] == st {
				continue
			}
			stations = append(stations, st)
			ref := stationRef(rt.Graph, st, 0, "", 0, 0)
			node := map[string]any{"nodeId": st, "stationId": st, "sequenceId": len(stations),
				"floorId": ref.FloorID, "x": ref.X, "y": ref.Y, "yaw": ref.Yaw}
			if len(stations) == 1 {
				node["actionType"] = ""
			}
			nodes = append(nodes, node)
		}
		for _, e := range seg.Edges {
			if !seen[e] {
				seen[e] = true
				edges = append(edges, e)
			}
		}
	}
	if len(nodes) > 0 {
		nodes[len(nodes)-1]["actionType"] = action.Type
	}
	choices := make([]map[string]any, 0, len(t.Plan.ElevatorChoices))
	for _, ch := range t.Plan.ElevatorChoices {
		choices = append(choices, map[string]any{"elevatorId": ch.ElevatorID, "fromFloor": ch.FromFloor, "toFloor": ch.ToFloor,
			"hallStation": ch.HallStation, "insideStation": ch.InsideStation, "estWaitSec": ch.EstWaitSec, "estRideSec": ch.EstRideSec})
	}
	return map[string]any{"eventId": "evt-" + orderID, "type": "vehicle.order", "version": 1,
		"occurredAt": store.NowISO(), "mapId": rt.Graph.MapID, "shardKey": rt.Graph.MapID,
		"payload": map[string]any{"orderId": orderID, "orderUpdateId": t.OrderUpdate, "vehicleId": t.VehicleID,
			"vehicleCode": rv.Code, "taskId": t.Task.ID, "seq": seq, "actionType": action.Type,
			"targetStation": action.Station, "layer": stationFloor(rt.Graph, action.Station),
			"stations": stations, "edges": edges, "nodes": nodes, "segments": segments, "elevatorChoices": choices,
			"etaSec": t.Plan.EtaSec, "issuedAt": store.NowISO()}}
}

// routeETASeconds 供日志/指标使用。
func routeETASeconds(p *algo.PlanOutput) float64 {
	if p == nil {
		return 0
	}
	return p.EtaSec
}

var _ = fmt.Sprintf
