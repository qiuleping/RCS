package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	raw, err := io.ReadAll(io.LimitReader(r.Body, (10<<20)+1))
	if err != nil {
		httpx.Fail(w, r, httpx.BadRequest("读取请求体失败"))
		return
	}
	if len(raw) > 10<<20 {
		httpx.Fail(w, r, httpx.BadRequest("请求体超过 10MB"))
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		httpx.Fail(w, r, httpx.BadRequest("请求体不是合法 JSON"))
		return
	}
	if changeRaw, ok := probe["changes"]; ok {
		var req struct {
			DraftVersion int64               `json:"draftVersion"`
			Changes      store.GraphChanges  `json:"changes"`
		}
		if err := json.Unmarshal(changeRaw, &req.Changes); err != nil {
			httpx.Fail(w, r, httpx.BadRequest("changes 结构非法"))
			return
		}
		if req.DraftVersion == 0 {
			_ = json.Unmarshal(probe["draftVersion"], &req.DraftVersion)
		}
		if totalDiffObjects(req.Changes) > 5000*5 {
			httpx.Fail(w, r, httpx.BadRequest("单次增量变更超过 5000 个对象上限"))
			return
		}
		version, applied, err := s.Store.ApplyGraphDiff(r.Context(), id, req.DraftVersion, req.Changes)
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				_, current, _ := s.Store.DraftGraph(r.Context(), id)
				failDetail(w, r, http.StatusConflict, "RCS-1002", "草稿版本冲突，请刷新后重试",
					map[string]any{"currentDraftVersion": current})
				return
			}
			s.fail(w, r, err)
			return
		}
		s.audit(r, "map.draft.save", "map", id, nil, map[string]any{"draftVersion": version, "mode": "diff"}, "")
		httpx.Write(w, r, map[string]any{"draftVersion": version, "applied": applied, "warnings": []any{}})
		return
	}
	var g space.Graph
	if err := json.Unmarshal(raw, &g); err != nil {
		httpx.Fail(w, r, httpx.BadRequest("图数据不是合法 JSON"))
		return
	}
	if g.MapID != "" && g.MapID != id {
		httpx.Fail(w, r, httpx.BadRequest("路径 mapId 与请求体不一致"))
		return
	}
	newVersion, err := s.Store.SaveDraft(r.Context(), id, g.DraftVersion, &g)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			_, current, _ := s.Store.DraftGraph(r.Context(), id)
			failDetail(w, r, http.StatusConflict, "RCS-1002", "草稿版本冲突，请刷新后重试",
				map[string]any{"currentDraftVersion": current})
			return
		}
		s.fail(w, r, err)
		return
	}
	s.audit(r, "map.draft.save", "map", id, nil, map[string]any{"draftVersion": newVersion, "mode": "full"}, "")
	httpx.Write(w, r, map[string]any{"mapId": id, "draftVersion": newVersion, "savedAt": store.NowISO(), "savedBy": httpx.Actor(r.Context())})
}

func totalDiffObjects(ch store.GraphChanges) int {
	n := 0
	if ch.Floors != nil {
		n += len(ch.Floors.Upsert) + len(ch.Floors.Delete)
	}
	if ch.Areas != nil {
		n += len(ch.Areas.Upsert) + len(ch.Areas.Delete)
	}
	if ch.Stations != nil {
		n += len(ch.Stations.Upsert) + len(ch.Stations.Delete)
	}
	if ch.Edges != nil {
		n += len(ch.Edges.Upsert) + len(ch.Edges.Delete)
	}
	if ch.Locations != nil {
		n += len(ch.Locations.Upsert) + len(ch.Locations.Delete)
	}
	return n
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
	draftVersion := g.DraftVersion
	if len(g.Stations) == 0 {
		g2, ver, err := s.Store.DraftGraph(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		g = *g2
		draftVersion = ver
	}
	space.Build(&g)
	res := store.ValidateGraph(&g)
	res.DraftVersion = draftVersion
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
			s.fail(w, r, err)
			return
		}
	}
	// C-04：阻断 → RCS-3003；仅警告且 force=false → RCS-3005；明细随 detail 返回
	if draft, _, err := s.Store.DraftGraph(r.Context(), id); err == nil {
		v := store.ValidateGraph(draft)
		if len(v.Blocking) > 0 {
			failDetail(w, r, http.StatusConflict, "RCS-3003", fmt.Sprintf("存在 %d 个阻断问题", len(v.Blocking)),
				map[string]any{"blocking": v.Blocking})
			return
		}
		if len(v.Warnings) > 0 && !req.Force {
			failDetail(w, r, http.StatusConflict, "RCS-3005",
				fmt.Sprintf("存在 %d 条警告，确认后以 force=true 重新提交", len(v.Warnings)),
				map[string]any{"warnings": v.Warnings})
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
