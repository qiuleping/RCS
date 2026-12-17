package api

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/realtime"
)

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request) {
	ticket := uuid.NewString()
	if err := realtime.IssueTicket(r.Context(), s.Store.RDB, s.Cfg.Env, ticket, httpx.Actor(r.Context()), 60_000_000_000); err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, map[string]any{"ticket": ticket, "expiresIn": 60, "wsPath": "/ws/v1?ticket=" + ticket})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, "monitor.view") {
		return
	}
	mapID := r.URL.Query().Get("mapId")
	if mapID == "" {
		maps, err := s.Store.ListMaps(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(maps) == 0 {
			httpx.Fail(w, r, httpx.NotFound("尚无地图"))
			return
		}
		mapID = maps[0].ID
	}
	if since := r.URL.Query().Get("since"); since != "" {
		events, err := realtime.ReadSince(r.Context(), s.Store.RDB, s.Cfg.Env, mapID, since, int64(queryInt(r, "limit", 200)))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		httpx.Write(w, r, map[string]any{"mapId": mapID, "events": events, "hasMore": len(events) >= 200})
		return
	}
	snap, err := realtime.BuildSnapshot(r.Context(), s.Store, mapID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.Write(w, r, snap)
}
