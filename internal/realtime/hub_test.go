package realtime

import "testing"

func TestTopicOfContract(t *testing.T) {
	cases := map[string]string{
		"vehicle.telemetry": "vehicle.position",
		"vehicle.status":    "vehicle.status",
		"order.ack":         "vehicle.command",
		"task.stage_changed": "task.status",
		"resource.state":    "resource.state",
		"elevator.phase":    "elevator.state",
		"alarm":             "alarm",
		"map.published":     "map.published",
		"area.state":        "area.state",
		"unknown.event":     "",
	}
	for in, want := range cases {
		if got := topicOf(in); got != want {
			t.Errorf("%s: want %q got %q", in, want, got)
		}
	}
}

func TestWrapEventEnvelope(t *testing.T) {
	ev := Event{EventID: "1-0", Type: "vehicle.telemetry", MapID: "m1", OccurredAt: "2026-12-17T10:00:00+08:00",
		Payload: map[string]any{"vehicleId": "v1", "battery": 80,
			"position": map[string]any{"x": 1.5, "y": 2.5, "yaw": 0.1, "floorId": 2, "areaId": "A1"}}}
	got, ok := wrapEvent(ev)
	if !ok {
		t.Fatal("应生成 WS 事件")
	}
	if got["type"] != "event" || got["topic"] != "vehicle.position" || got["mapId"] != "m1" {
		t.Fatalf("封包异常: %+v", got)
	}
	data := got["data"].(map[string]any)
	if data["x"] != 1.5 || data["floorId"] != 2 || data["vehicleId"] != "v1" {
		t.Fatalf("data 展开异常: %+v", data)
	}
}

func TestClientFiltering(t *testing.T) {
	c := &client{mapID: "m1", topics: map[string]bool{"vehicle.position": true}, floors: map[int]bool{2: true}, areas: map[string]bool{}}
	ok := Event{Type: "vehicle.telemetry", MapID: "m1", Payload: map[string]any{"floorId": 2}}
	if !c.accepts(ok) {
		t.Fatal("同图同层应通过过滤")
	}
	if c.accepts(Event{Type: "alarm", MapID: "m1"}) {
		t.Fatal("未订阅 topic 应被过滤")
	}
	if c.accepts(Event{Type: "vehicle.telemetry", MapID: "m2", Payload: map[string]any{"floorId": 2}}) {
		t.Fatal("跨图应被过滤")
	}
	if c.accepts(Event{Type: "vehicle.telemetry", MapID: "m1", Payload: map[string]any{"floorId": 3}}) {
		t.Fatal("未订阅楼层应被过滤")
	}
}
