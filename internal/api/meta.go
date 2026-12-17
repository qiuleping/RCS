package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

type dictItem struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Order int    `json:"order,omitempty"`
}

func dict(values []string, labels map[string]string) []dictItem {
	out := make([]dictItem, 0, len(values))
	for i, v := range values {
		label := labels[v]
		if label == "" {
			label = v
		}
		out = append(out, dictItem{Value: v, Label: label, Order: i + 1})
	}
	return out
}

// enumDicts 对应 api-contract v1.1 4.2.11：仅对外枚举值，库位状态不含内部 locked（I-05）。
func enumDicts() map[string][]dictItem {
	taskStatus := []string{"wait", "dispatch", "load", "unload", "finished", "finished_manual", "failed", "cancel"}
	taskType := []string{"wait", "standby", "load", "unload", "charge", "scan", "weight", "modify_token", "wait_count_down"}
	priority := []string{"high", "normal", "low", "none"}
	agvStatus := []string{"manual", "idle", "work", "charging", "offline", "error", "transition"}
	locationStatus := []string{"free", "occupied"}
	areaState := []string{"normal", "locking", "locked", "clearing", "disabled"}
	alarmLevel := []string{"info", "warn", "error", "critical"}
	alarmStatus := []string{"active", "acked", "closed", "suppressed"}
	elevatorPhase := []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"}
	elevatorComm := []string{"online", "offline", "fault"}
	roadClass := []string{"main", "branch"}
	stationType := []string{"normal", "location", "charger", "standby", "handover", "elevator_hall", "elevator_inside", "buffer", "safe_park"}
	resourceType := []string{"robot", "door", "charger", "conveyor", "elevator"}
	resourceAction := []string{"release", "disable", "reset"}

	labels := map[string]map[string]string{
		"taskStatus":        {"wait": "等待", "dispatch": "已分派", "load": "取货中", "unload": "放货中", "finished": "已完成", "finished_manual": "人工完成", "failed": "失败", "cancel": "已取消"},
		"taskType":          {"wait": "等待", "standby": "待命", "load": "取货", "unload": "放货", "charge": "充电", "scan": "扫码", "weight": "称重", "modify_token": "改令牌", "wait_count_down": "倒计时"},
		"priority":          {"high": "高", "normal": "普通", "low": "低", "none": "不分派"},
		"agvStatus":         {"manual": "手动", "idle": "空闲", "work": "作业中", "charging": "充电中", "offline": "离线", "error": "故障", "transition": "过渡态"},
		"locationStatus":    {"free": "空闲", "occupied": "占用"},
		"areaState":         {"normal": "正常", "locking": "封锁中", "locked": "已封锁", "clearing": "清场中", "disabled": "停用"},
		"alarmLevel":        {"info": "提示", "warn": "警告", "error": "错误", "critical": "严重"},
		"alarmStatus":       {"active": "未确认", "acked": "已确认", "closed": "已关闭", "suppressed": "已屏蔽"},
		"elevatorPhase":     {"call": "呼梯", "door_open": "开门", "enter_done": "已进梯", "door_close": "关门", "arrive": "到达楼层", "door_open_exit": "开门出梯", "exit_done": "已出梯"},
		"elevatorCommState": {"online": "在线", "offline": "离线", "fault": "故障"},
		"roadClass":         {"main": "主干道", "branch": "分支线"},
		"stationType":       {"normal": "普通站点", "location": "库位站点", "charger": "充电位", "standby": "待命位", "handover": "交接位", "elevator_hall": "电梯厅", "elevator_inside": "梯内停靠位", "buffer": "缓存位", "safe_park": "安全停靠"},
		"resourceType":      {"robot": "机器人", "door": "自动门", "charger": "充电桩", "conveyor": "滚筒线", "elevator": "电梯"},
		"resourceAction":    {"release": "释放占用", "disable": "停用", "reset": "复位"},
	}
	return map[string][]dictItem{
		"taskStatus":        dict(taskStatus, labels["taskStatus"]),
		"taskType":          dict(taskType, labels["taskType"]),
		"priority":          dict(priority, labels["priority"]),
		"agvStatus":         dict(agvStatus, labels["agvStatus"]),
		"locationStatus":    dict(locationStatus, labels["locationStatus"]),
		"areaState":         dict(areaState, labels["areaState"]),
		"alarmLevel":        dict(alarmLevel, labels["alarmLevel"]),
		"alarmStatus":       dict(alarmStatus, labels["alarmStatus"]),
		"elevatorPhase":     dict(elevatorPhase, labels["elevatorPhase"]),
		"elevatorCommState": dict(elevatorComm, labels["elevatorCommState"]),
		"roadClass":         dict(roadClass, labels["roadClass"]),
		"stationType":       dict(stationType, labels["stationType"]),
		"resourceType":      dict(resourceType, labels["resourceType"]),
		"resourceAction":    dict(resourceAction, labels["resourceAction"]),
	}
}

func (s *Server) handleDict(w http.ResponseWriter, r *http.Request) {
	payload := enumDicts()
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	if r.Header.Get("If-None-Match") == etag {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "max-age=3600")
	httpx.Write(w, r, payload)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	mapID := r.URL.Query().Get("mapId")
	ov, err := s.Store.Overview(r.Context(), mapID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, ov)
}
