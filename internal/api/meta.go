package api

import (
	"net/http"

	"github.com/qiuleping/RCS/internal/platform/httpx"
)

var enums = map[string]any{
	"taskStatus":     []string{"wait", "dispatch", "load", "unload", "finished", "finished_manual", "failed", "cancel"},
	"taskType":       []string{"wait", "standby", "load", "unload", "charge", "scan", "weight", "modify_token", "wait_count_down"},
	"priority":       []string{"high", "normal", "low", "none"},
	"agvStatus":      []string{"manual", "idle", "work", "charging", "offline", "error", "transition"},
	"locationStatus": []string{"free", "occupied", "locked"},
	"areaState":      []string{"normal", "locking", "locked", "clearing", "disabled"},
	"alarmLevel":     []string{"info", "warn", "error", "critical"},
	"alarmStatus":    []string{"active", "acked", "closed", "suppressed"},
	"elevatorPhase":  []string{"call", "door_open", "enter_done", "door_close", "arrive", "door_open_exit", "exit_done"},
	"roadClass":      []string{"main", "branch"},
	"stationType":    []string{"normal", "location", "charger", "standby", "handover", "elevator_hall", "elevator_inside", "buffer", "safe_park"},
}

var cn = map[string]any{
	"taskStatus":   map[string]string{"wait": "等待", "dispatch": "分派", "load": "取货中", "unload": "放货中", "finished": "已完成", "finished_manual": "人工完成", "failed": "失败", "cancel": "已取消"},
	"taskType":     map[string]string{"wait": "等待", "standby": "待命", "load": "取货", "unload": "放货", "charge": "充电", "scan": "扫码", "weight": "称重", "modify_token": "改令牌", "wait_count_down": "倒计时"},
	"priority":     map[string]string{"high": "高", "normal": "普通", "low": "低", "none": "不分派"},
	"agvStatus":    map[string]string{"manual": "手动", "idle": "空闲", "work": "作业中", "charging": "充电中", "offline": "离线", "error": "故障", "transition": "过渡态"},
	"areaState":    map[string]string{"normal": "正常", "locking": "封锁中", "locked": "已封锁", "clearing": "清场中", "disabled": "停用"},
	"alarmLevel":   map[string]string{"info": "提示", "warn": "警告", "error": "错误", "critical": "严重"},
	"alarmStatus":  map[string]string{"active": "未确认", "acked": "已确认", "closed": "已关闭", "suppressed": "已屏蔽"},
	"roadClass":    map[string]string{"main": "主干道", "branch": "分支线"},
	"stationType":  map[string]string{"normal": "普通站点", "location": "库位站点", "charger": "充电位", "standby": "待命位", "handover": "交接位", "elevator_hall": "电梯厅", "elevator_inside": "梯内停靠位", "buffer": "缓存位", "safe_park": "安全停靠"},
	"resourceType": map[string]string{"robot": "机器人", "door": "自动门", "charger": "充电桩", "conveyor": "滚筒线", "elevator": "电梯"},
}

func (s *Server) handleDict(w http.ResponseWriter, r *http.Request) {
	maps, err := s.Store.ListMaps(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	types, err := s.Store.ListVehicleTypes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	scenes, err := s.Store.ListScenes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"enums": enums, "cn": cn, "maps": maps, "vehicleTypes": types, "scenes": scenes})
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
