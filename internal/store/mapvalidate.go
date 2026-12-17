package store

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/qiuleping/RCS/internal/space"
)

type MapIssue struct {
	Code       string `json:"code"`
	Kind       string `json:"kind"`
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	FloorID    int    `json:"floorId,omitempty"`
	Message    string `json:"message"`
}

type ValidationResult struct {
	Valid        bool           `json:"valid"`
	DraftVersion int64          `json:"draftVersion"`
	Blocking     []MapIssue     `json:"blocking"`
	Warnings     []MapIssue     `json:"warnings"`
	Stats        map[string]int `json:"stats"`
	CostMs       int64          `json:"costMs"`
	CheckedAt    string         `json:"checkedAt"`
}

// ValidateGraph 按 api-contract v1.1 4.2.10 的 MAP-E01..E08 / MAP-W01..W08 码表校验。
func ValidateGraph(g *space.Graph) ValidationResult {
	start := time.Now()
	res := ValidationResult{Blocking: []MapIssue{}, Warnings: []MapIssue{}, CheckedAt: NowISO(),
		Stats: map[string]int{"floors": len(g.Floors), "areas": len(g.Areas), "stations": len(g.Stations),
			"edges": len(g.Edges), "locations": len(g.Locations), "isolatedStations": 0}}
	byID := map[string]*space.Station{}
	deg := map[string]int{}
	for i := range g.Stations {
		s := &g.Stations[i]
		byID[s.StationID] = s
		deg[s.StationID] = 0
	}
	for _, e := range g.Edges {
		deg[e.FromStation]++
		deg[e.ToStation]++
	}
	addB := func(code, targetType, targetID string, floor int, msg string) {
		res.Blocking = append(res.Blocking, MapIssue{Code: code, Kind: "blocking", TargetType: targetType,
			TargetID: targetID, FloorID: floor, Message: msg})
	}
	addW := func(code, targetType, targetID string, floor int, msg string) {
		res.Warnings = append(res.Warnings, MapIssue{Code: code, Kind: "warning", TargetType: targetType,
			TargetID: targetID, FloorID: floor, Message: msg})
	}

	// MAP-E01 孤立站点
	for _, s := range g.Stations {
		if deg[s.StationID] == 0 {
			res.Stats["isolatedStations"]++
			addB("MAP-E01", "station", s.StationID, s.FloorID, fmt.Sprintf("孤立站点：%s 无任何边连接", s.StationID))
		}
	}

	// MAP-E02 不可达站点（逐层 BFS）
	for _, f := range g.Floors {
		var floorStations []*space.Station
		adj := map[string][]string{}
		for i := range g.Stations {
			if g.Stations[i].FloorID == f.FloorID {
				floorStations = append(floorStations, &g.Stations[i])
				adj[g.Stations[i].StationID] = nil
			}
		}
		if len(floorStations) == 0 {
			continue
		}
		for _, e := range g.Edges {
			if _, ok := adj[e.FromStation]; !ok {
				continue
			}
			if _, ok := adj[e.ToStation]; !ok {
				continue
			}
			adj[e.FromStation] = append(adj[e.FromStation], e.ToStation)
			if e.Direction == "bidirectional" {
				adj[e.ToStation] = append(adj[e.ToStation], e.FromStation)
			}
		}
		seen := map[string]bool{floorStations[0].StationID: true}
		queue := []string{floorStations[0].StationID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, next := range adj[cur] {
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		for _, s := range floorStations {
			if !seen[s.StationID] && deg[s.StationID] > 0 {
				addB("MAP-E02", "station", s.StationID, s.FloorID, fmt.Sprintf("%dF 站点 %s 从本层主网不可达", f.FloorID, s.StationID))
			}
		}
	}

	// MAP-E03 站点坐标重复
	coords := map[string]string{}
	for _, s := range g.Stations {
		key := fmt.Sprintf("%d:%.2f:%.2f", s.FloorID, s.X, s.Y)
		if other, ok := coords[key]; ok {
			addB("MAP-E03", "station", s.StationID, s.FloorID, fmt.Sprintf("站点 %s 与 %s 坐标重合", s.StationID, other))
		} else {
			coords[key] = s.StationID
		}
	}

	// MAP-E04 边重合或重复（同起终点同向）
	edgeKeys := map[string]bool{}
	for _, e := range g.Edges {
		key := e.FromStation + "|" + e.ToStation + "|" + e.Direction
		if edgeKeys[key] {
			addB("MAP-E04", "edge", e.EdgeID, 0, fmt.Sprintf("边 %s 与既有边端点及方向重合", e.EdgeID))
		}
		edgeKeys[key] = true
	}

	// MAP-E05 库位未绑站点 / 一站点多库位
	locByStation := map[string]int{}
	for _, l := range g.Locations {
		if _, ok := byID[l.StationID]; l.StationID == "" || !ok {
			addB("MAP-E05", "location", l.LocationID, l.FloorID, fmt.Sprintf("库位 %s 未绑定有效站点", l.LocationID))
		}
		locByStation[l.StationID]++
	}
	for st, n := range locByStation {
		if n > 1 {
			addB("MAP-E05", "station", st, 0, fmt.Sprintf("站点 %s 绑定了 %d 个库位", st, n))
		}
	}

	// MAP-E06 电梯厅位/梯内位未绑定电梯
	for _, s := range g.Stations {
		if (s.Type == "elevator_hall" || s.Type == "elevator_inside") && s.ElevatorID == "" {
			addB("MAP-E06", "station", s.StationID, s.FloorID, fmt.Sprintf("%s 未绑定电梯编号", s.StationID))
		}
	}

	// MAP-E07 区域边界自相交或越界
	for _, a := range g.Areas {
		if len(a.Boundary) == 0 {
			continue
		}
		if len(a.Boundary) < 3 {
			addB("MAP-E07", "area", a.AreaID, a.FloorID, fmt.Sprintf("区域 %s 边界少于 3 个点", a.AreaID))
			continue
		}
		if selfIntersect(a.Boundary) {
			addB("MAP-E07", "area", a.AreaID, a.FloorID, fmt.Sprintf("区域 %s 边界自相交", a.AreaID))
		}
		for _, p := range a.Boundary {
			if len(p) < 2 || math.Abs(p[0]) > 100000 || math.Abs(p[1]) > 100000 {
				addB("MAP-E07", "area", a.AreaID, a.FloorID, fmt.Sprintf("区域 %s 边界坐标越界", a.AreaID))
				break
			}
		}
	}

	// MAP-E08 单向边导致站点不可达（末端无返回路径）
	for _, e := range g.Edges {
		if e.Direction != "oneway" {
			continue
		}
		hasReverse := false
		for _, x := range g.Edges {
			if x.FromStation == e.ToStation && x.ToStation == e.FromStation {
				hasReverse = true
				break
			}
		}
		if !hasReverse {
			addB("MAP-E08", "edge", e.EdgeID, 0, fmt.Sprintf("单向边 %s 无反向路径，末端站点无法返回", e.EdgeID))
		}
	}

	// MAP-W01 站点间距小于最小值 0.8m
	floorStations := map[int][]*space.Station{}
	for i := range g.Stations {
		s := &g.Stations[i]
		floorStations[s.FloorID] = append(floorStations[s.FloorID], s)
	}
	for _, list := range floorStations {
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				dist := math.Hypot(list[i].X-list[j].X, list[i].Y-list[j].Y)
				if dist > 0.001 && dist < 0.8 {
					addW("MAP-W01", "station", list[j].StationID, list[j].FloorID,
						fmt.Sprintf("站点 %s 与 %s 间距 %.2fm 小于最小值 0.8m", list[j].StationID, list[i].StationID, dist))
				}
			}
		}
	}
	// MAP-W02 分支过长且无错车点
	for _, e := range g.Edges {
		if e.RoadClass == "branch" && e.LengthM > 40 {
			addW("MAP-W02", "edge", e.EdgeID, 0, fmt.Sprintf("分支边 %s 长度 %.0fm，建议拆分并设置错车点", e.EdgeID, e.LengthM))
		}
	}
	// MAP-W03 区域容量小于区内站点数
	areaStations := map[string]int{}
	for _, s := range g.Stations {
		if s.AreaID != "" {
			areaStations[s.AreaID]++
		}
	}
	for _, a := range g.Areas {
		if a.Capacity > 0 && a.Capacity < areaStations[a.AreaID] {
			addW("MAP-W03", "area", a.AreaID, a.FloorID,
				fmt.Sprintf("区域 %s 容量 %d 小于区内站点数 %d", a.AreaID, a.Capacity, areaStations[a.AreaID]))
		}
	}
	// MAP-W04 边缺少限速
	for _, e := range g.Edges {
		if e.MaxSpeed <= 0 {
			addW("MAP-W04", "edge", e.EdgeID, 0, fmt.Sprintf("边 %s 未配置限速，将按车型默认值下发", e.EdgeID))
		}
	}
	// MAP-W05 某楼层仅单梯服务
	hallElevators := map[int]map[string]bool{}
	for _, s := range g.Stations {
		if s.Type != "elevator_hall" || s.ElevatorID == "" {
			continue
		}
		if hallElevators[s.FloorID] == nil {
			hallElevators[s.FloorID] = map[string]bool{}
		}
		hallElevators[s.FloorID][s.ElevatorID] = true
	}
	for floor, set := range hallElevators {
		if len(set) == 1 {
			var id string
			for k := range set {
				id = k
			}
			addW("MAP-W05", "elevator", id, floor, fmt.Sprintf("%dF 仅一部电梯服务，存在可用性风险", floor))
		}
	}
	// MAP-W06 库位编码不规范
	for _, l := range g.Locations {
		if !strings.Contains(l.LocationID, "-") || len(l.LocationID) < 4 || strings.ContainsAny(l.LocationID, " \t") {
			addW("MAP-W06", "location", l.LocationID, l.FloorID, fmt.Sprintf("库位编码 %s 不符合 <区域>-<序号> 规范", l.LocationID))
		}
	}
	// MAP-W07 主干道断头
	for _, s := range g.Stations {
		if s.Type == "normal" && deg[s.StationID] == 1 {
			main := false
			for _, e := range g.Edges {
				if (e.FromStation == s.StationID || e.ToStation == s.StationID) && e.RoadClass == "main" {
					main = true
					break
				}
			}
			if main {
				addW("MAP-W07", "station", s.StationID, s.FloorID, fmt.Sprintf("主干道站点 %s 只有一条连接（断头）", s.StationID))
			}
		}
	}

	res.Valid = len(res.Blocking) == 0
	res.CostMs = time.Since(start).Milliseconds()
	if res.CostMs < 1 {
		res.CostMs = 1
	}
	return res
}

func selfIntersect(poly [][]float64) bool {
	n := len(poly)
	for i := 0; i < n; i++ {
		a1, a2 := poly[i], poly[(i+1)%n]
		for j := i + 2; j < n; j++ {
			if (j+1)%n == i {
				continue
			}
			b1, b2 := poly[j], poly[(j+1)%n]
			if segmentsCross(a1, a2, b1, b2) {
				return true
			}
		}
	}
	return false
}

func segmentsCross(a, b, c, d []float64) bool {
	if len(a) < 2 || len(b) < 2 || len(c) < 2 || len(d) < 2 {
		return false
	}
	d1 := cross(c, d, a)
	d2 := cross(c, d, b)
	d3 := cross(a, b, c)
	d4 := cross(a, b, d)
	return ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0))
}

func cross(o, a, b []float64) float64 {
	return (a[0]-o[0])*(b[1]-o[1]) - (a[1]-o[1])*(b[0]-o[0])
}
