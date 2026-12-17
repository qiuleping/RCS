package realtime

import "testing"

// TestClientMatchLocationFilter 覆盖 D-06：floorIds/areaIds 需按 topic 提取位置字段。
func TestClientMatchLocationFilter(t *testing.T) {
	c := &client{
		topics: map[string]bool{"vehicle.position": true, "task.status": true},
		mapID:  "m1",
		floors: map[int]bool{3: true},
		areas:  map[string]bool{"A1": true},
	}
	cases := []struct {
		name string
		ev   Event
		want bool
	}{
		{"嵌套位置命中楼层", Event{Topic: "vehicle.position", MapID: "m1",
			Data: map[string]any{"vehicleId": "v1", "position": map[string]any{"floorId": float64(3), "areaId": "A1"}}}, true},
		{"嵌套位置楼层不符", Event{Topic: "vehicle.position", MapID: "m1",
			Data: map[string]any{"vehicleId": "v1", "position": map[string]any{"floorId": float64(1), "areaId": "A1"}}}, false},
		{"嵌套位置区域不符", Event{Topic: "vehicle.position", MapID: "m1",
			Data: map[string]any{"vehicleId": "v1", "position": map[string]any{"floorId": float64(3), "areaId": "A2"}}}, false},
		{"拍平位置命中", Event{Topic: "vehicle.position", MapID: "m1",
			Data: map[string]any{"vehicleId": "v1", "floorId": float64(3), "areaId": "A1"}}, true},
		{"无位置字段放行", Event{Topic: "task.status", MapID: "m1",
			Data: map[string]any{"taskId": "t1", "status": "finished"}}, true},
		{"地图不符丢弃", Event{Topic: "vehicle.position", MapID: "m2",
			Data: map[string]any{"vehicleId": "v1", "floorId": float64(3)}}, false},
		{"topic 未订阅丢弃", Event{Topic: "alarm", MapID: "m1", Data: map[string]any{"alarmId": "a1"}}, false},
	}
	for _, tc := range cases {
		if got := c.match(tc.ev); got != tc.want {
			t.Errorf("%s: match=%v want %v", tc.name, got, tc.want)
		}
	}
}
