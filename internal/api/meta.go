package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

type enumItem struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Order int    `json:"order"`
}

type dictDef struct {
	name   string
	labels map[string]string
}

// dictDefs 对外枚举唯一出处（api-contract 8.2 / 4.2.11，裁定 C-09）。
// 只输出协议值；库位 locked 等内部值不得出现在字典中。
var dictDefs = []dictDef{
	{"taskStatus", map[string]string{"wait": "等待", "dispatch": "已分派", "load": "取货中", "unload": "放货中",
		"finished": "已完成", "finished_manual": "人工完成", "failed": "失败", "cancel": "已取消"}},
	{"taskType", map[string]string{"wait": "等待", "standby": "待命", "load": "取货", "unload": "放货", "charge": "充电",
		"scan": "扫码", "weight": "称重", "modify_token": "改令牌", "wait_count_down": "倒计时"}},
	{"priority", map[string]string{"high": "高", "normal": "普通", "low": "低", "none": "不分派"}},
	{"agvStatus", map[string]string{"manual": "手动", "idle": "空闲", "work": "作业中", "charging": "充电中",
		"offline": "离线", "error": "故障", "transition": "过渡态"}},
	{"locationStatus", map[string]string{"free": "空闲", "occupied": "占用"}},
	{"areaState", map[string]string{"normal": "正常", "locking": "封锁中", "locked": "已封锁", "clearing": "清场中", "disabled": "停用"}},
	{"alarmLevel", map[string]string{"info": "提示", "warn": "警告", "error": "错误", "critical": "严重"}},
	{"alarmStatus", map[string]string{"active": "未确认", "acked": "已确认", "closed": "已关闭", "suppressed": "已屏蔽"}},
	{"elevatorPhase", map[string]string{"call": "呼梯", "door_open": "开门", "enter_done": "进梯完成",
		"door_close": "关门", "arrive": "到层", "door_open_exit": "开门出梯", "exit_done": "出梯完成"}},
	{"elevatorCommState", map[string]string{"online": "在线", "offline": "离线", "fault": "故障"}},
	{"roadClass", map[string]string{"main": "主干道", "branch": "分支线"}},
	{"stationType", map[string]string{"normal": "普通站点", "location": "库位站点", "charger": "充电位",
		"standby": "待命位", "handover": "交接位", "elevator_hall": "电梯厅", "elevator_inside": "梯内停靠位",
		"buffer": "缓存位", "safe_park": "安全停靠"}},
	{"resourceType", map[string]string{"robot": "机器人", "door": "自动门", "charger": "充电桩", "conveyor": "滚筒线",
		"elevator": "电梯", "location": "库位", "station": "站点"}},
	{"resourceAction", map[string]string{"free": "释放", "occupied": "占用", "lock": "锁定", "release": "解锁"}},
}

func buildDict() map[string][]enumItem {
	out := make(map[string][]enumItem, len(dictDefs))
	for _, d := range dictDefs {
		items := make([]enumItem, 0, len(d.labels))
		for i, v := range orderedValues(d.name) {
			items = append(items, enumItem{Value: v, Label: d.labels[v], Order: i + 1})
		}
		out[d.name] = items
	}
	return out
}

func orderedValues(name string) []string {
	switch name {
	case "taskStatus":
		return []string{"wait", "dispatch", "load", "unload", "finished", "finished_manual", "failed", "cancel"}
	case "taskType":
		return []string{"wait", "standby", "load", "unload", "charge", "scan", "weight", "modify_token", "wait_count_down"}
	case "priority":
		return []string{"high", "normal", "low", "none"}
	case "agvStatus":
		return []string{"manual", "idle", "work", "charging", "offline", "error", "transition"}
	case "locationStatus":
		return []string{"free", "occupied"}
	case "areaState":
		return []string{"normal", "locking", "locked", "clearing", "disabled"}
	case "alarmLevel":
		return []string{"info", "warn", "error", "critical"}
	case "alarmStatus":
		return []string{"active", "acked", "closed", "suppressed"}
	case "elevatorPhase":
		return []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"}
	case "elevatorCommState":
		return []string{"online", "offline", "fault"}
	case "roadClass":
		return []string{"main", "branch"}
	case "stationType":
		return []string{"normal", "location", "charger", "standby", "handover", "elevator_hall", "elevator_inside", "buffer", "safe_park"}
	case "resourceType":
		return []string{"robot", "door", "charger", "conveyor", "elevator", "location", "station"}
	case "resourceAction":
		return []string{"free", "occupied", "lock", "release"}
	}
	return nil
}

var dictPayload = buildDict()

func dictETag() string {
	raw, _ := json.Marshal(dictPayload)
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func (s *Server) handleDict(w http.ResponseWriter, r *http.Request) {
	etag := dictETag()
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "max-age=3600")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	httpx.Write(w, r, dictPayload)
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
