package api

import (
	"net/http"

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
	st := g.ComputeStats()
	g.Stats = &st
	httpx.Write(w, r, g)
}

func (s *Server) handleSaveGraph(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.edit") {
		return
	}
	id := r.PathValue("id")
	var g space.Graph
	if err := decodeLoose(r, &g); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if g.MapID != "" && g.MapID != id {
		httpx.Fail(w, r, httpx.BadRequest("路径 mapId 与请求体不一致"))
		return
	}
	newVersion, err := s.Store.SaveDraft(r.Context(), id, g.DraftVersion, &g)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "map.draft.save", "map", id, nil, map[string]any{"draftVersion": newVersion}, "")
	httpx.Write(w, r, map[string]any{"mapId": id, "draftVersion": newVersion, "savedAt": store.NowISO(), "savedBy": httpx.Actor(r.Context())})
}

func (s *Server) handleValidateMap(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "map.edit") {
		return
	}
	var g space.Graph
	if err := decodeLoose(r, &g); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if len(g.Stations) == 0 {
		g2, _, err := s.Store.DraftGraph(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		g = *g2
	}
	space.Build(&g)
	httpx.Write(w, r, store.ValidateGraph(&g))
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
			s.fail(w, r, err)
			return
		}
	}
	res, err := s.Store.Publish(r.Context(), id, req.VersionNote, req.Force, httpx.Actor(r.Context()), clientIP(r), r.UserAgent())
	if err != nil {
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
