package store

import (
	"context"

	"github.com/qiuleping/RCS/internal/space"
)

// GraphChanges 对应 api-contract v1.1 4.2.10 的增量 diff（upsert 整体替换，delete 按主键）。
type EntityDiff[T any] struct {
	Upsert []T      `json:"upsert"`
	Delete []string `json:"delete"`
}

type FloorDiff struct {
	Upsert []space.Floor `json:"upsert"`
	Delete []int         `json:"delete"`
}

type GraphChanges struct {
	Floors    *FloorDiff                 `json:"floors"`
	Areas     *EntityDiff[space.Area]    `json:"areas"`
	Stations  *EntityDiff[space.Station] `json:"stations"`
	Edges     *EntityDiff[space.Edge]    `json:"edges"`
	Locations *EntityDiff[space.Location] `json:"locations"`
}

type AppliedCount struct {
	Upserted int `json:"upserted"`
	Deleted  int `json:"deleted"`
}

// ApplyGraphDiff 将增量变更应用到草稿并递增 draftVersion；版本不一致返回 ErrConflict。
func (s *Store) ApplyGraphDiff(ctx context.Context, mapID string, expected int64, ch GraphChanges) (int64, map[string]AppliedCount, error) {
	g, current, err := s.DraftGraph(ctx, mapID)
	if err != nil {
		return 0, nil, err
	}
	if current != expected {
		return 0, nil, ErrConflict
	}
	applied := map[string]AppliedCount{"floors": {}, "areas": {}, "stations": {}, "edges": {}, "locations": {}}

	if ch.Floors != nil {
		idx := map[int]int{}
		for i, f := range g.Floors {
			idx[f.FloorID] = i
		}
		for _, f := range ch.Floors.Upsert {
			if i, ok := idx[f.FloorID]; ok {
				g.Floors[i] = f
			} else {
				idx[f.FloorID] = len(g.Floors)
				g.Floors = append(g.Floors, f)
			}
			c := applied["floors"]
			c.Upserted++
			applied["floors"] = c
		}
		for _, id := range ch.Floors.Delete {
			out := g.Floors[:0]
			for _, f := range g.Floors {
				if f.FloorID != id {
					out = append(out, f)
					continue
				}
				c := applied["floors"]
				c.Deleted++
				applied["floors"] = c
			}
			g.Floors = out
		}
	}

	if ch.Areas != nil {
		idx := map[string]int{}
		for i, a := range g.Areas {
			idx[a.AreaID] = i
		}
		for _, a := range ch.Areas.Upsert {
			if i, ok := idx[a.AreaID]; ok {
				// 运行时字段不得被编辑器回写
				a.State, a.StateReason, a.StateChangedAt, a.StateChangedBy = g.Areas[i].State, g.Areas[i].StateReason,
					g.Areas[i].StateChangedAt, g.Areas[i].StateChangedBy
				g.Areas[i] = a
			} else {
				if a.State == "" {
					a.State = "normal"
				}
				idx[a.AreaID] = len(g.Areas)
				g.Areas = append(g.Areas, a)
			}
			c := applied["areas"]
			c.Upserted++
			applied["areas"] = c
		}
		for _, id := range ch.Areas.Delete {
			out := g.Areas[:0]
			for _, a := range g.Areas {
				if a.AreaID != id {
					out = append(out, a)
					continue
				}
				c := applied["areas"]
				c.Deleted++
				applied["areas"] = c
			}
			g.Areas = out
		}
	}

	if ch.Stations != nil {
		idx := map[string]int{}
		for i, st := range g.Stations {
			idx[st.StationID] = i
		}
		for _, st := range ch.Stations.Upsert {
			if i, ok := idx[st.StationID]; ok {
				g.Stations[i] = st
			} else {
				idx[st.StationID] = len(g.Stations)
				g.Stations = append(g.Stations, st)
			}
			c := applied["stations"]
			c.Upserted++
			applied["stations"] = c
		}
		for _, id := range ch.Stations.Delete {
			out := g.Stations[:0]
			for _, st := range g.Stations {
				if st.StationID != id {
					out = append(out, st)
					continue
				}
				c := applied["stations"]
				c.Deleted++
				applied["stations"] = c
			}
			g.Stations = out
		}
	}

	if ch.Edges != nil {
		idx := map[string]int{}
		for i, e := range g.Edges {
			idx[e.EdgeID] = i
		}
		for _, e := range ch.Edges.Upsert {
			if i, ok := idx[e.EdgeID]; ok {
				g.Edges[i] = e
			} else {
				idx[e.EdgeID] = len(g.Edges)
				g.Edges = append(g.Edges, e)
			}
			c := applied["edges"]
			c.Upserted++
			applied["edges"] = c
		}
		for _, id := range ch.Edges.Delete {
			out := g.Edges[:0]
			for _, e := range g.Edges {
				if e.EdgeID != id {
					out = append(out, e)
					continue
				}
				c := applied["edges"]
				c.Deleted++
				applied["edges"] = c
			}
			g.Edges = out
		}
	}

	if ch.Locations != nil {
		idx := map[string]int{}
		for i, l := range g.Locations {
			idx[l.LocationID] = i
		}
		for _, l := range ch.Locations.Upsert {
			if i, ok := idx[l.LocationID]; ok {
				if l.Status == "" {
					l.Status = g.Locations[i].Status
				}
				if l.Version == 0 {
					l.Version = g.Locations[i].Version
				}
				l.UpdatedAt = g.Locations[i].UpdatedAt
				g.Locations[i] = l
			} else {
				if l.Status == "" {
					l.Status = "free"
				}
				idx[l.LocationID] = len(g.Locations)
				g.Locations = append(g.Locations, l)
			}
			c := applied["locations"]
			c.Upserted++
			applied["locations"] = c
		}
		for _, id := range ch.Locations.Delete {
			out := g.Locations[:0]
			for _, l := range g.Locations {
				if l.LocationID != id {
					out = append(out, l)
					continue
				}
				c := applied["locations"]
				c.Deleted++
				applied["locations"] = c
			}
			g.Locations = out
		}
	}

	version, err := s.SaveDraft(ctx, mapID, expected, g)
	if err != nil {
		return 0, nil, err
	}
	return version, applied, nil
}
