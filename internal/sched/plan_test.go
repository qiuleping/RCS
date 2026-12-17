package sched

import (
	"testing"

	"github.com/qiuleping/RCS/internal/algo"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

func TestBuildOrderPayloadSegments(t *testing.T) {
	g := space.Build(&space.Graph{
		MapID: "m1",
		Floors: []space.Floor{{FloorID: 1}, {FloorID: 2}},
		Stations: []space.Station{
			{StationID: "S1", FloorID: 1, AreaID: "A1", Type: "normal", X: 0, Y: 0},
			{StationID: "H1", FloorID: 1, AreaID: "A1", Type: "elevator_hall", ElevatorID: "e1", X: 10, Y: 0},
			{StationID: "I2", FloorID: 2, AreaID: "A2", Type: "elevator_inside", ElevatorID: "e1", X: 10, Y: 0},
			{StationID: "S2", FloorID: 2, AreaID: "A2", Type: "normal", X: 20, Y: 0},
		},
	})
	rt := &mapRuntime{Graph: g}
	rv := &runtimeVehicle{Code: "AGV-001"}
	task := &runtimeTask{Task: store.Task{ID: "task-1"}, VehicleID: "veh-1",
		Plan: &algo.PlanOutput{Segments: []algo.PlanSegment{
			{FloorID: 1, Stations: []string{"S1", "H1"}, Edges: []string{"E1"}, ExitVia: "elevator_hall"},
			{FloorID: 2, Stations: []string{"I2", "S2"}, Edges: []string{"E2"}, EnterVia: "elevator_inside"},
		}, ElevatorChoices: []algo.ElevatorChoice{{ElevatorID: "e1", FromFloor: 1, ToFloor: 2,
			HallStation: "H1", InsideStation: "I2"}}, EtaSec: 42}}
	action := store.TaskAction{Type: "load", Station: "S2"}
	payload := buildOrderPayload(rt, task, 2, action, rv, "order-1")
	body := payload["payload"].(map[string]any)

	stations, _ := body["stations"].([]string)
	if len(stations) != 4 || stations[0] != "S1" || stations[1] != "H1" || stations[2] != "I2" || stations[3] != "S2" {
		t.Fatalf("分段展开异常: %+v", stations)
	}
	nodes := body["nodes"].([]map[string]any)
	if len(nodes) != 4 || nodes[3]["sequenceId"].(int) != 4 {
		t.Fatalf("节点序列异常: %+v", nodes)
	}
	if nodes[3]["actionType"] != "load" || nodes[1]["actionType"] != "" {
		t.Fatalf("动作绑定应仅在末节点: %+v", nodes)
	}
	if body["segments"].([]map[string]any)[0]["exitVia"] != "elevator_hall" {
		t.Fatal("段换层信息缺失")
	}
	if choices := body["elevatorChoices"].([]map[string]any); len(choices) != 1 || choices[0]["hallStation"] != "H1" {
		t.Fatalf("电梯选择缺失: %+v", body["elevatorChoices"])
	}
	if body["targetStation"] != "S2" || body["layer"] != 2 || body["orderUpdateId"] != 0 {
		t.Fatalf("订单头异常: %+v", body)
	}
}

func TestElevatorPhaseSequence(t *testing.T) {
	phases := []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"}
	for i, p := range phases {
		next := nextElevatorPhase(p)
		if i == len(phases)-1 {
			if next != "" {
				t.Fatalf("末阶段之后应为空，得到 %s", next)
			}
			continue
		}
		if next != phases[i+1] {
			t.Fatalf("%s 的下一阶段应为 %s，得到 %s", p, phases[i+1], next)
		}
	}
}

func TestChargingDuration(t *testing.T) {
	if d := chargingDuration(20, 95); d <= 0 {
		t.Fatal("充电时长应大于 0")
	}
	if d := chargingDuration(95, 90); d != 0 {
		t.Fatal("已达到目标电量时不应继续充电")
	}
}
