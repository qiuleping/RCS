package vgw

import (
	"log/slog"
	"testing"

	"github.com/qiuleping/RCS/internal/platform/config"
)

func testAdapter() *VDAAdapter {
	return NewVDAAdapter(nil, nil, config.Config{VDAVersion: "2.0.0", VDAManufacturer: "zl", MQTTTopic: "vda5050/v2"}, slog.Default())
}

func TestMapVDAStatus(t *testing.T) {
	cases := []struct {
		name string
		st   vdaState
		want string
	}{
		{"故障优先", vdaState{Driving: true, Errors: []vdaError{{ErrorLevel: "FATAL"}}}, "error"},
		{"手动", vdaState{OperatingMode: "MANUAL"}, "manual"},
		{"充电", vdaState{BatteryState: vdaBatteryState{Charging: true}}, "charging"},
		{"作业", vdaState{Driving: true}, "work"},
		{"过渡", vdaState{OrderID: "o-1"}, "transition"},
		{"空闲", vdaState{}, "idle"},
	}
	for _, c := range cases {
		got, _ := mapVDAStatus(&c.st)
		if got != c.want {
			t.Errorf("%s: want %s got %s", c.name, c.want, got)
		}
	}
}

func TestBuildOrderFromSegments(t *testing.T) {
	a := testAdapter()
	v := &vdaVehicle{ID: "v1", Code: "AGV-001", Serial: "SN-001", Manufacturer: "zl", MapID: "m1"}
	payload := map[string]any{
		"orderUpdateId": 2,
		"actionType":    "load",
		"nodes": []any{
			map[string]any{"nodeId": "S1", "stationId": "S1", "sequenceId": 1, "x": 1.0, "y": 2.0},
			map[string]any{"nodeId": "S2", "stationId": "S2", "sequenceId": 2, "x": 3.0, "y": 4.0},
		},
		"edges": []string{"E1"},
	}
	order := a.buildOrder(v, payload, "order-1")
	if order.OrderID != "order-1" || order.OrderUpdateID != 2 {
		t.Fatalf("订单头异常: %+v", order)
	}
	if len(order.Nodes) != 2 || order.Nodes[0].SequenceID != 1 || order.Nodes[1].NodeID != "S2" {
		t.Fatalf("节点异常: %+v", order.Nodes)
	}
	if len(order.Nodes[1].Actions) != 1 || order.Nodes[1].Actions[0].ActionType != "pick" {
		t.Fatalf("末节点动作应为 pick: %+v", order.Nodes[1].Actions)
	}
	if len(order.Edges) != 1 || order.Edges[0].StartNodeID != "S1" || order.Edges[0].EndNodeID != "S2" {
		t.Fatalf("边异常: %+v", order.Edges)
	}
	if order.SerialNumber != "SN-001" || order.Manufacturer != "zl" {
		t.Fatalf("VDA 头异常: %+v", order.vdaHeader)
	}
}

func TestOrderTopic(t *testing.T) {
	a := testAdapter()
	v := &vdaVehicle{Serial: "SN-001", Manufacturer: "zl"}
	if got := a.topic(v, vdaChannelOrder); got != "vda5050/v2/zl/SN-001/order" {
		t.Fatalf("主题异常: %s", got)
	}
}

func TestVDActionType(t *testing.T) {
	if vdaActionType("load") != "pick" || vdaActionType("unload") != "drop" || vdaActionType("wait") != "wait" {
		t.Fatal("VDA 动作映射异常")
	}
}
