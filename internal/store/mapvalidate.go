package store

import (
	"fmt"
	"math"
	"time"

	"github.com/qiuleping/RCS/internal/space"
)

type IssueTarget struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type MapIssue struct {
	Code    string      `json:"code"`
	Kind    string      `json:"kind"`
	Message string      `json:"message"`
	Target  IssueTarget `json:"target"`
	FloorID int         `json:"floorId,omitempty"`
}

type ValidationResult struct {
	Blocking  []MapIssue     `json:"blocking"`
	Warnings  []MapIssue     `json:"warnings"`
	CostMs    int64          `json:"costMs"`
	Scanned   map[string]int `json:"scanned"`
	CheckedAt string         `json:"checkedAt"`
}

// ValidateGraph 八类阻断 + 三类警告（MAP-006 / interaction-spec 6.3）。
func ValidateGraph(g *space.Graph) ValidationResult {
	start := time.Now()
	res := ValidationResult{Blocking: []MapIssue{}, Warnings: []MapIssue{}, CheckedAt: NowISO(),
		Scanned: map[string]int{"stations": len(g.Stations), "edges": len(g.Edges), "areas": len(g.Areas), "locations": len(g.Locations)}}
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

	// MAP-001 孤立站点
	for _, s := range g.Stations {
		if deg[s.StationID] == 0 {
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-001", Kind: "孤立站点",
				Message: fmt.Sprintf("站点 %s 无任何连接边", s.StationID), Target: IssueTarget{"station", s.StationID}, FloorID: s.FloorID})
		}
	}

	// MAP-002 不可达站点（逐层 BFS）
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
				res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-002", Kind: "不可达站点",
					Message: fmt.Sprintf("%dF 站点 %s 从本层主网不可达", f.FloorID, s.StationID), Target: IssueTarget{"station", s.StationID}, FloorID: s.FloorID})
			}
		}
	}

	// MAP-003 重复坐标
	coords := map[string]string{}
	for _, s := range g.Stations {
		key := fmt.Sprintf("%d:%.2f:%.2f", s.FloorID, s.X, s.Y)
		if other, ok := coords[key]; ok {
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-003", Kind: "重复坐标",
				Message: fmt.Sprintf("站点 %s 与 %s 坐标重合", s.StationID, other), Target: IssueTarget{"station", s.StationID}, FloorID: s.FloorID})
		} else {
			coords[key] = s.StationID
		}
	}

	// MAP-004 重合边
	edgeKeys := map[string]bool{}
	for _, e := range g.Edges {
		a, b := e.FromStation, e.ToStation
		if a > b {
			a, b = b, a
		}
		key := a + "|" + b
		if edgeKeys[key] {
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-004", Kind: "重合边",
				Message: fmt.Sprintf("边 %s 与既有边端点重合", e.EdgeID), Target: IssueTarget{"edge", e.EdgeID}})
		}
		edgeKeys[key] = true
	}

	// MAP-005 库位未绑站点
	for _, l := range g.Locations {
		if _, ok := byID[l.StationID]; l.StationID == "" || !ok {
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-005", Kind: "库位未绑站点",
				Message: fmt.Sprintf("库位 %s 未绑定有效站点", l.LocationID), Target: IssueTarget{"location", l.LocationID}, FloorID: l.FloorID})
		}
	}

	// MAP-006 电梯厅未绑电梯
	for _, s := range g.Stations {
		if s.Type == "elevator_hall" && s.ElevatorID == "" {
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-006", Kind: "电梯厅未绑电梯",
				Message: fmt.Sprintf("电梯厅 %s 未绑定电梯编号", s.StationID), Target: IssueTarget{"station", s.StationID}, FloorID: s.FloorID})
		}
	}

	// MAP-007 区域边界交叉（AABB 近似）
	for i := 0; i < len(g.Areas); i++ {
		for j := i + 1; j < len(g.Areas); j++ {
			a, b := g.Areas[i], g.Areas[j]
			if a.FloorID != b.FloorID || len(a.Boundary) < 3 || len(b.Boundary) < 3 {
				continue
			}
			ax1, ax2, ay1, ay2 := bounds(a.Boundary)
			bx1, bx2, by1, by2 := bounds(b.Boundary)
			if ax1 < bx2-0.01 && bx1 < ax2-0.01 && ay1 < by2-0.01 && by1 < ay2-0.01 {
				res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-007", Kind: "区域边界交叉",
					Message: fmt.Sprintf("%s 与 %s 边界重叠（%dF）", a.AreaID, b.AreaID, a.FloorID), Target: IssueTarget{"area", a.AreaID}, FloorID: a.FloorID})
			}
		}
	}

	// MAP-008 单向边不连通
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
			res.Blocking = append(res.Blocking, MapIssue{Code: "MAP-008", Kind: "单向边不连通",
				Message: fmt.Sprintf("单向边 %s 无反向路径，末端站点无法返回", e.EdgeID), Target: IssueTarget{"edge", e.EdgeID}})
		}
	}

	// 警告
	for _, s := range g.Stations {
		if s.Type == "location" && s.LocationID == "" {
			res.Warnings = append(res.Warnings, MapIssue{Code: "MAP-W01", Kind: "库位站点未编号",
				Message: fmt.Sprintf("库位站点 %s 尚未生成库位编码", s.StationID), Target: IssueTarget{"station", s.StationID}, FloorID: s.FloorID})
		}
	}
	for _, e := range g.Edges {
		if e.LengthM > 40 {
			res.Warnings = append(res.Warnings, MapIssue{Code: "MAP-W02", Kind: "长边缺少中间站点",
				Message: fmt.Sprintf("边 %s 长度 %.0fm，建议拆分", e.EdgeID, e.LengthM), Target: IssueTarget{"edge", e.EdgeID}})
		}
	}
	for _, a := range g.Areas {
		if a.Capacity == 0 {
			res.Warnings = append(res.Warnings, MapIssue{Code: "MAP-W03", Kind: "区域未设容量",
				Message: fmt.Sprintf("区域 %s 容量为 0（不限），无法触发准入排队", a.AreaID), Target: IssueTarget{"area", a.AreaID}, FloorID: a.FloorID})
		}
	}

	res.CostMs = time.Since(start).Milliseconds()
	if res.CostMs < 1 {
		res.CostMs = 1
	}
	return res
}

func bounds(poly [][]float64) (x1, x2, y1, y2 float64) {
	x1, y1 = math.MaxFloat64, math.MaxFloat64
	x2, y2 = -math.MaxFloat64, -math.MaxFloat64
	for _, p := range poly {
		if len(p) < 2 {
			continue
		}
		x1 = math.Min(x1, p[0])
		x2 = math.Max(x2, p[0])
		y1 = math.Min(y1, p[1])
		y2 = math.Max(y2, p[1])
	}
	return
}
