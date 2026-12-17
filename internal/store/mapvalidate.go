package store

import (
	"fmt"
	"math"
	"regexp"

	"github.com/qiuleping/RCS/internal/space"
)

// MapIssue 地图校验项，结构固定为 {code,kind,targetType,targetId,floorId,message}（api-contract 4.2.10）。
type MapIssue struct {
	Code       string `json:"code"`
	Kind       string `json:"kind"` // blocking | warning（前端分级权威字段）
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	FloorID    int    `json:"floorId"`
	Message    string `json:"message"`
}

type ValidationStats struct {
	Floors           int `json:"floors"`
	Areas            int `json:"areas"`
	Stations         int `json:"stations"`
	Edges            int `json:"edges"`
	Locations        int `json:"locations"`
	IsolatedStations int `json:"isolatedStations"`
}

type ValidationResult struct {
	Valid    bool            `json:"valid"`
	Blocking []MapIssue      `json:"blocking"`
	Warnings []MapIssue      `json:"warnings"`
	Stats    ValidationStats `json:"stats"`
	// DraftVersion 由 API 层按请求/草稿填充。
	DraftVersion int64 `json:"draftVersion,omitempty"`
}

const (
	minStationSpacingM = 0.8
	maxBranchLengthM   = 40
)

var locationCodePattern = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]*$`)

// ValidateGraph 静态校验：阻断 MAP-E01..E08，警告 MAP-W01..W08（裁定 C-10/C-12）。
func ValidateGraph(g *space.Graph) ValidationResult {
	res := ValidationResult{Blocking: []MapIssue{}, Warnings: []MapIssue{}, Stats: ValidationStats{
		Floors: len(g.Floors), Areas: len(g.Areas), Stations: len(g.Stations), Edges: len(g.Edges), Locations: len(g.Locations)}}
	byID := map[string]*space.Station{}
	deg := map[string]int{}
	adjDir := map[string][]string{}
	for i := range g.Stations {
		s := &g.Stations[i]
		byID[s.StationID] = s
		deg[s.StationID] = 0
		adjDir[s.StationID] = nil
	}
	for _, e := range g.Edges {
		deg[e.FromStation]++
		deg[e.ToStation]++
		if _, ok := adjDir[e.FromStation]; ok {
			adjDir[e.FromStation] = append(adjDir[e.FromStation], e.ToStation)
		}
		// 双向边同时建立反向邻接，否则可达性校验（E02/E08）会把合法双向图误判为阻断。
		if e.Direction == "bidirectional" {
			if _, ok := adjDir[e.ToStation]; ok {
				adjDir[e.ToStation] = append(adjDir[e.ToStation], e.FromStation)
			}
		}
	}

	blocking := func(code, targetType, targetID string, floor int, format string, args ...any) {
		res.Blocking = append(res.Blocking, MapIssue{Code: code, Kind: "blocking", TargetType: targetType,
			TargetID: targetID, FloorID: floor, Message: fmt.Sprintf(format, args...)})
	}
	warning := func(code, targetType, targetID string, floor int, format string, args ...any) {
		res.Warnings = append(res.Warnings, MapIssue{Code: code, Kind: "warning", TargetType: targetType,
			TargetID: targetID, FloorID: floor, Message: fmt.Sprintf(format, args...)})
	}

	// MAP-E01 孤立站点
	for _, s := range g.Stations {
		if deg[s.StationID] == 0 {
			res.Stats.IsolatedStations++
			blocking("MAP-E01", "station", s.StationID, s.FloorID, "孤立站点：无任何边连接")
		}
	}

	// MAP-E02 不可达站点（从电梯厅/梯内位或本层首个站点做有向 BFS）
	for _, f := range g.Floors {
		roots := make([]string, 0, 4)
		var floorStations []string
		for _, s := range g.Stations {
			if s.FloorID != f.FloorID {
				continue
			}
			floorStations = append(floorStations, s.StationID)
			if s.Type == "elevator_hall" || s.Type == "elevator_inside" {
				roots = append(roots, s.StationID)
			}
		}
		if len(floorStations) == 0 {
			continue
		}
		if len(roots) == 0 {
			roots = append(roots, floorStations[0])
		}
		seen := map[string]bool{}
		queue := append([]string{}, roots...)
		for _, r := range roots {
			seen[r] = true
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, next := range adjDir[cur] {
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		for _, id := range floorStations {
			if !seen[id] && deg[id] > 0 {
				blocking("MAP-E02", "station", id, f.FloorID, "%dF 站点从任一入口不可达", f.FloorID)
			}
		}
	}

	// MAP-E03 站点坐标重复（同层）
	coords := map[string]string{}
	for _, s := range g.Stations {
		key := fmt.Sprintf("%d:%.2f:%.2f", s.FloorID, s.X, s.Y)
		if other, ok := coords[key]; ok {
			blocking("MAP-E03", "station", s.StationID, s.FloorID, "站点与 %s 坐标重复", other)
		} else {
			coords[key] = s.StationID
		}
	}

	// MAP-E04 边重复（同起终点同向）
	edgeKeys := map[string]bool{}
	for _, e := range g.Edges {
		key := e.FromStation + "|" + e.ToStation + "|" + e.Direction
		if e.Direction == "bidirectional" {
			a, b := e.FromStation, e.ToStation
			if a > b {
				a, b = b, a
			}
			key = a + "|" + b + "|bidirectional"
		}
		if edgeKeys[key] {
			blocking("MAP-E04", "edge", e.EdgeID, floorOfStation(byID, e.FromStation), "边与既有边同起终点同向重复")
		}
		edgeKeys[key] = true
	}

	// MAP-E05 库位未绑定站点 / 一站点多库位
	locPerStation := map[string]int{}
	for _, l := range g.Locations {
		if l.StationID == "" || byID[l.StationID] == nil {
			blocking("MAP-E05", "location", l.LocationID, l.FloorID, "库位未绑定有效站点")
			continue
		}
		locPerStation[l.StationID]++
	}
	for stationID, n := range locPerStation {
		if n > 1 {
			blocking("MAP-E05", "station", stationID, floorOfStation(byID, stationID), "一个站点绑定 %d 个库位", n)
		}
	}

	// MAP-E06 电梯厅位/梯内位未绑定电梯
	for _, s := range g.Stations {
		if (s.Type == "elevator_hall" || s.Type == "elevator_inside") && s.ElevatorID == "" {
			blocking("MAP-E06", "station", s.StationID, s.FloorID, "电梯厅位/梯内位未绑定电梯")
		}
	}

	// MAP-E07 区域边界自相交或退化
	for _, a := range g.Areas {
		if len(a.Boundary) == 0 {
			continue
		}
		if len(a.Boundary) < 3 {
			blocking("MAP-E07", "area", a.AreaID, a.FloorID, "区域边界少于 3 个点")
			continue
		}
		if polygonSelfIntersects(a.Boundary) {
			blocking("MAP-E07", "area", a.AreaID, a.FloorID, "区域边界自相交")
		}
	}

	// MAP-E08 单向边导致站点不可达（目标无法反向回到起点）
	for _, e := range g.Edges {
		if e.Direction != "oneway" {
			continue
		}
		if !reachable(adjDir, e.ToStation, e.FromStation) {
			blocking("MAP-E08", "edge", e.EdgeID, floorOfStation(byID, e.FromStation), "单向边无反向可达路径，末端站点无法返回")
		}
	}

	// MAP-W01 站点间距小于最小值
	for _, pair := range closeStationPairs(g.Stations) {
		warning("MAP-W01", "station", pair[1], floorOfStation(byID, pair[1]), "站点间距小于最小值 %.1fm", minStationSpacingM)
	}

	// MAP-W02 分支过长且无错车点
	for _, e := range g.Edges {
		if e.RoadClass != "main" && e.LengthM > maxBranchLengthM {
			warning("MAP-W02", "edge", e.EdgeID, floorOfStation(byID, e.FromStation), "分支边长 %.0fm 超过 %.0fm 且无错车点",
				e.LengthM, float64(maxBranchLengthM))
		}
	}

	// MAP-W03 区域容量小于区内站点数
	stationCountByArea := map[string]int{}
	for _, s := range g.Stations {
		if s.AreaID != "" {
			stationCountByArea[s.AreaID]++
		}
	}
	for _, a := range g.Areas {
		if a.Capacity > 0 && stationCountByArea[a.AreaID] > a.Capacity {
			warning("MAP-W03", "area", a.AreaID, a.FloorID, "区域容量 %d 小于区内站点数 %d", a.Capacity, stationCountByArea[a.AreaID])
		}
	}

	// MAP-W04 边缺少限速
	for _, e := range g.Edges {
		if e.MaxSpeed <= 0 {
			warning("MAP-W04", "edge", e.EdgeID, floorOfStation(byID, e.FromStation), "边缺少限速，将按车型默认值执行")
		}
	}

	// MAP-W05 某楼层仅单梯服务
	elevatorsByFloor := map[int]map[string]bool{}
	for _, s := range g.Stations {
		if s.ElevatorID == "" || (s.Type != "elevator_hall" && s.Type != "elevator_inside") {
			continue
		}
		if elevatorsByFloor[s.FloorID] == nil {
			elevatorsByFloor[s.FloorID] = map[string]bool{}
		}
		elevatorsByFloor[s.FloorID][s.ElevatorID] = true
	}
	for floor, set := range elevatorsByFloor {
		if len(set) == 1 {
			for id := range set {
				warning("MAP-W05", "floor", fmt.Sprint(floor), floor, "该楼层仅电梯 %s 服务，存在可用性风险", id)
			}
		}
	}

	// MAP-W06 库位编码不符合规范
	for _, l := range g.Locations {
		if !locationCodePattern.MatchString(l.LocationID) {
			warning("MAP-W06", "location", l.LocationID, l.FloorID, "库位编码不符合规范（大写字母/数字/下划线/短横线）")
		}
	}

	// MAP-W07 主干道断头（端点仅一条主线连接）
	for _, e := range g.Edges {
		if e.RoadClass != "main" {
			continue
		}
		for _, id := range []string{e.FromStation, e.ToStation} {
			if mainDegree(g.Edges, id) == 1 {
				warning("MAP-W07", "station", id, floorOfStation(byID, id), "主干道断头：站点仅一条主干线连接")
			}
		}
	}

	// MAP-W08 未使用站点：无库位绑定、非功能站点且为路径末端（静态近似“无任务/无路径经过”）
	locStations := make(map[string]bool, len(g.Locations))
	for _, l := range g.Locations {
		locStations[l.StationID] = true
	}
	for _, s := range g.Stations {
		if locStations[s.StationID] {
			continue
		}
		switch s.Type {
		case "elevator_hall", "elevator_inside", "charger", "handover", "standby", "buffer", "safe_park":
			continue
		}
		if deg[s.StationID] <= 1 {
			warning("MAP-W08", "station", s.StationID, s.FloorID, "未使用站点：无库位绑定且为路径末端")
		}
	}

	res.Valid = len(res.Blocking) == 0
	return res
}

func floorOfStation(byID map[string]*space.Station, id string) int {
	if s, ok := byID[id]; ok {
		return s.FloorID
	}
	return 0
}

func reachable(adj map[string][]string, from, to string) bool {
	if from == to {
		return true
	}
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if next == to {
				return true
			}
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

func mainDegree(edges []space.Edge, stationID string) int {
	n := 0
	for _, e := range edges {
		if e.RoadClass != "main" {
			continue
		}
		if e.FromStation == stationID || e.ToStation == stationID {
			n++
		}
	}
	return n
}

// closeStationPairs 同层站点间距低于最小值；网格分桶避免 O(n²)。
func closeStationPairs(stations []space.Station) [][2]string {
	buckets := map[[3]int][]space.Station{}
	var out [][2]string
	for _, s := range stations {
		gx, gy := int(math.Floor(s.X)), int(math.Floor(s.Y))
		for dx := -1; dx <= 1; dx++ {
			for dy := -1; dy <= 1; dy++ {
				for _, other := range buckets[[3]int{s.FloorID, gx + dx, gy + dy}] {
					d := math.Hypot(s.X-other.X, s.Y-other.Y)
					if d > 0 && d < minStationSpacingM {
						out = append(out, [2]string{other.StationID, s.StationID})
					}
				}
			}
		}
		buckets[[3]int{s.FloorID, gx, gy}] = append(buckets[[3]int{s.FloorID, gx, gy}], s)
	}
	return out
}

func polygonSelfIntersects(poly [][]float64) bool {
	n := len(poly)
	for i := 0; i < n; i++ {
		a1, a2 := poly[i], poly[(i+1)%n]
		for j := i + 1; j < n; j++ {
			if j == i || (j+1)%n == i || (i+1)%n == j {
				continue
			}
			b1, b2 := poly[j], poly[(j+1)%n]
			if segmentsIntersect(a1, a2, b1, b2) {
				return true
			}
		}
	}
	return false
}

func segmentsIntersect(p1, p2, p3, p4 []float64) bool {
	if len(p1) < 2 || len(p2) < 2 || len(p3) < 2 || len(p4) < 2 {
		return false
	}
	d1 := cross(p3, p4, p1)
	d2 := cross(p3, p4, p2)
	d3 := cross(p1, p2, p3)
	d4 := cross(p1, p2, p4)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	return (d1 == 0 && onSegment(p3, p4, p1)) || (d2 == 0 && onSegment(p3, p4, p2)) ||
		(d3 == 0 && onSegment(p1, p2, p3)) || (d4 == 0 && onSegment(p1, p2, p4))
}

func cross(a, b, c []float64) float64 {
	return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
}

func onSegment(a, b, p []float64) bool {
	return math.Min(a[0], b[0]) <= p[0] && p[0] <= math.Max(a[0], b[0]) &&
		math.Min(a[1], b[1]) <= p[1] && p[1] <= math.Max(a[1], b[1])
}
