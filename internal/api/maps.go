package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/space"
	"github.com/qiuleping/RCS/internal/store"
)

func (s *Server) handleListMaps(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	maps, err := s.Store.ListMaps(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, maps)
}

func (s *Server) handleGetGraph(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	id := r.PathValue("id")
	g, draftVersion, err := s.Store.DraftGraph(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.Store.GetMap(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g.DraftVersion = draftVersion
	g.Version = m.CurrentVersionNo
	g.UpdatedAt = store.ISO(m.UpdatedAt)
	st := g.ComputeStats()
	g.Stats = &st
	httpx.Write(w, r, g)
}

type entityChange[T any] struct {
	Upsert []T      `json:"upsert"`
	Delete []string `json:"delete"`
}

type graphChanges struct {
	Floors    entityChange[space.Floor]    `json:"floors"`
	Areas     entityChange[space.Area]     `json:"areas"`
	Stations  entityChange[space.Station]  `json:"stations"`
	Edges     entityChange[space.Edge]     `json:"edges"`
	Locations entityChange[space.Location] `json:"locations"`
}

type saveGraphRequest struct {
	space.Graph
	Changes *graphChanges `json:"changes"`
}

func (s *Server) handleSaveGraph(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.edit") {
		return
	}
	id := r.PathValue("id")
	var req saveGraphRequest
	if r.ContentLength > 10<<20 {
		httpx.Fail(w, r, httpx.BadRequest("请求体超过 10MB"))
		return
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	applied := map[string]map[string]int{
		"floors": {"upserted": 0, "deleted": 0}, "areas": {"upserted": 0, "deleted": 0},
		"stations": {"upserted": 0, "deleted": 0}, "edges": {"upserted": 0, "deleted": 0},
		"locations": {"upserted": 0, "deleted": 0},
	}
	g := &req.Graph
	if req.Changes != nil {
		cur, draftVersion, err := s.Store.DraftGraph(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if req.DraftVersion != draftVersion {
			httpx.Fail(w, r, httpx.Conflict("RCS-1002", "草稿版本冲突，请刷新后重试").
				WithDetail(map[string]any{"currentDraftVersion": draftVersion}))
			return
		}
		if err := applyGraphChanges(cur, req.Changes, applied); err != nil {
			httpx.Fail(w, r, err)
			return
		}
		g = cur
		g.DraftVersion = draftVersion
	} else {
		if g.MapID != "" && g.MapID != id {
			httpx.Fail(w, r, httpx.BadRequest("路径 mapId 与请求体不一致"))
			return
		}
		if len(g.Floors)+len(g.Areas)+len(g.Stations)+len(g.Edges)+len(g.Locations) == 0 {
			_, current, err := s.Store.DraftGraph(r.Context(), id)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if req.DraftVersion != 0 && req.DraftVersion != current {
				httpx.Fail(w, r, httpx.Conflict("RCS-1002", "草稿版本冲突，请刷新后重试").
					WithDetail(map[string]any{"currentDraftVersion": current}))
				return
			}
			httpx.Write(w, r, map[string]any{"draftVersion": current, "applied": applied, "warnings": []any{}})
			return
		}
		applied["floors"]["upserted"], applied["areas"]["upserted"] = len(g.Floors), len(g.Areas)
		applied["stations"]["upserted"], applied["edges"]["upserted"], applied["locations"]["upserted"] =
			len(g.Stations), len(g.Edges), len(g.Locations)
	}
	newVersion, err := s.Store.SaveDraft(r.Context(), id, g.DraftVersion, g)
	if err != nil {
		var vc *store.VersionConflictError
		if errors.As(err, &vc) {
			httpx.Fail(w, r, httpx.Conflict("RCS-1002", "草稿版本冲突，请刷新后重试").
				WithDetail(map[string]any{"currentDraftVersion": vc.Current}))
			return
		}
		s.fail(w, r, err)
		return
	}
	s.audit(r, "map.draft.save", "map", id, nil, map[string]any{"draftVersion": newVersion, "applied": applied}, "")
	httpx.Write(w, r, map[string]any{"draftVersion": newVersion, "applied": applied, "warnings": []any{}})
}

const maxChangeItems = 5000

func applyGraphChanges(g *space.Graph, c *graphChanges, applied map[string]map[string]int) error {
	if len(c.Floors.Upsert) > maxChangeItems || len(c.Floors.Delete) > maxChangeItems ||
		len(c.Areas.Upsert) > maxChangeItems || len(c.Areas.Delete) > maxChangeItems ||
		len(c.Stations.Upsert) > maxChangeItems || len(c.Stations.Delete) > maxChangeItems ||
		len(c.Edges.Upsert) > maxChangeItems || len(c.Edges.Delete) > maxChangeItems ||
		len(c.Locations.Upsert) > maxChangeItems || len(c.Locations.Delete) > maxChangeItems {
		return httpx.BadRequest("单段 upsert/delete 不得超过 5000 个对象")
	}
	g.Floors, applied["floors"] = applyFloors(g.Floors, c.Floors)
	g.Areas, applied["areas"] = applyAreas(g.Areas, c.Areas)
	g.Stations, applied["stations"] = applyStations(g.Stations, c.Stations)
	g.Edges, applied["edges"] = applyEdges(g.Edges, c.Edges)
	g.Locations, applied["locations"] = applyLocations(g.Locations, c.Locations)
	return nil
}

func applyFloors(cur []space.Floor, ch entityChange[space.Floor]) ([]space.Floor, map[string]int) {
	deleted := map[int]bool{}
	for _, id := range ch.Delete {
		if n, err := strconv.Atoi(id); err == nil {
			deleted[n] = true
		}
	}
	out := make([]space.Floor, 0, len(cur)+len(ch.Upsert))
	for _, v := range cur {
		if !deleted[v.FloorID] {
			out = append(out, v)
		}
	}
	for _, v := range ch.Upsert {
		replaced := false
		for j := range out {
			if out[j].FloorID == v.FloorID {
				out[j] = v
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, v)
		}
	}
	return out, map[string]int{"upserted": len(ch.Upsert), "deleted": len(ch.Delete)}
}

func applyAreas(cur []space.Area, ch entityChange[space.Area]) ([]space.Area, map[string]int) {
	existing := map[string]space.Area{}
	for _, v := range cur {
		existing[v.AreaID] = v
	}
	deleted := map[string]bool{}
	for _, id := range ch.Delete {
		deleted[id] = true
	}
	out := make([]space.Area, 0, len(cur)+len(ch.Upsert))
	for _, v := range cur {
		if !deleted[v.AreaID] {
			out = append(out, v)
		}
	}
	for _, v := range ch.Upsert {
		// 运行时 state 不得被编辑回写（api-contract 4.2.10）。
		if old, ok := existing[v.AreaID]; ok {
			v.State, v.StateReason, v.StateChangedAt, v.StateChangedBy = old.State, old.StateReason, old.StateChangedAt, old.StateChangedBy
		}
		replaced := false
		for j := range out {
			if out[j].AreaID == v.AreaID {
				out[j] = v
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, v)
		}
	}
	return out, map[string]int{"upserted": len(ch.Upsert), "deleted": len(ch.Delete)}
}

func applyStations(cur []space.Station, ch entityChange[space.Station]) ([]space.Station, map[string]int) {
	deleted := map[string]bool{}
	for _, id := range ch.Delete {
		deleted[id] = true
	}
	out := make([]space.Station, 0, len(cur)+len(ch.Upsert))
	for _, v := range cur {
		if !deleted[v.StationID] {
			out = append(out, v)
		}
	}
	for _, v := range ch.Upsert {
		replaced := false
		for j := range out {
			if out[j].StationID == v.StationID {
				out[j] = v
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, v)
		}
	}
	return out, map[string]int{"upserted": len(ch.Upsert), "deleted": len(ch.Delete)}
}

func applyEdges(cur []space.Edge, ch entityChange[space.Edge]) ([]space.Edge, map[string]int) {
	deleted := map[string]bool{}
	for _, id := range ch.Delete {
		deleted[id] = true
	}
	out := make([]space.Edge, 0, len(cur)+len(ch.Upsert))
	for _, v := range cur {
		if !deleted[v.EdgeID] {
			out = append(out, v)
		}
	}
	for _, v := range ch.Upsert {
		replaced := false
		for j := range out {
			if out[j].EdgeID == v.EdgeID {
				out[j] = v
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, v)
		}
	}
	return out, map[string]int{"upserted": len(ch.Upsert), "deleted": len(ch.Delete)}
}

func applyLocations(cur []space.Location, ch entityChange[space.Location]) ([]space.Location, map[string]int) {
	existing := map[string]space.Location{}
	for _, v := range cur {
		existing[v.LocationID] = v
	}
	deleted := map[string]bool{}
	for _, id := range ch.Delete {
		deleted[id] = true
	}
	out := make([]space.Location, 0, len(cur)+len(ch.Upsert))
	for _, v := range cur {
		if !deleted[v.LocationID] {
			out = append(out, v)
		}
	}
	for _, v := range ch.Upsert {
		// 运行时 status/lockReason 不得被编辑回写。
		if old, ok := existing[v.LocationID]; ok {
			v.Status, v.LockReason, v.Version, v.UpdatedAt = old.Status, old.LockReason, old.Version, old.UpdatedAt
		}
		replaced := false
		for j := range out {
			if out[j].LocationID == v.LocationID {
				out[j] = v
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, v)
		}
	}
	return out, map[string]int{"upserted": len(ch.Upsert), "deleted": len(ch.Delete)}
}

func (s *Server) handleValidateMap(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.edit") {
		return
	}
	var req struct {
		DraftVersion int64        `json:"draftVersion"`
		Graph        *space.Graph `json:"graph"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	g := req.Graph
	if g == nil || len(g.Stations) == 0 {
		draft, draftVersion, err := s.Store.DraftGraph(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if req.DraftVersion != 0 && req.DraftVersion != draftVersion {
			httpx.Fail(w, r, httpx.Conflict("RCS-1002", "草稿版本冲突，请刷新后重试").
				WithDetail(map[string]any{"currentDraftVersion": draftVersion}))
			return
		}
		g = draft
		req.DraftVersion = draftVersion
	}
	space.Build(g)
	res := store.ValidateGraph(g)
	res.DraftVersion = req.DraftVersion
	httpx.Write(w, r, res)
}

func (s *Server) handlePublishMap(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.publish") {
		return
	}
	id := r.PathValue("id")
	var req struct {
		VersionNote string       `json:"versionNote"`
		Force       bool         `json:"force"`
		Graph       *space.Graph `json:"graph"`
	}
	if err := decodeLoose(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.Graph != nil && len(req.Graph.Stations) > 0 {
		if _, err := s.Store.SaveDraft(r.Context(), id, req.Graph.DraftVersion, req.Graph); err != nil {
			var vc *store.VersionConflictError
			if errors.As(err, &vc) {
				httpx.Fail(w, r, httpx.Conflict("RCS-1002", "草稿版本冲突，请刷新后重试").
					WithDetail(map[string]any{"currentDraftVersion": vc.Current}))
				return
			}
			s.fail(w, r, err)
			return
		}
	}
	res, err := s.Store.Publish(r.Context(), id, req.VersionNote, req.Force, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		var pv *store.PublishValidationError
		if errors.As(err, &pv) {
			if len(pv.Blocking) > 0 {
				httpx.Fail(w, r, httpx.Conflict("RCS-3003", "地图存在阻断问题，禁止发布").
					WithDetail(map[string]any{"blocking": pv.Blocking, "warnings": pv.Warnings}))
				return
			}
			httpx.Fail(w, r, httpx.Conflict("RCS-3005", "地图存在警告，确认后以 force=true 重新提交").
				WithDetail(map[string]any{"warnings": pv.Warnings}))
			return
		}
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleRollbackMap(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.publish") {
		return
	}
	var req struct {
		VersionNo int `json:"versionNo"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if req.VersionNo <= 0 {
		httpx.Fail(w, r, httpx.BadRequest("versionNo 必填"))
		return
	}
	res, err := s.Store.Rollback(r.Context(), r.PathValue("id"), req.VersionNo, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, res)
}

func (s *Server) handleVersions(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.edit") {
		return
	}
	list, err := s.Store.Versions(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, list)
}

func (s *Server) handleMapStats(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	g, _, err := s.Store.DraftGraph(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, g.ComputeStats())
}
