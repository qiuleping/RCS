package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/qiuleping/RCS/internal/platform/auth"
	"github.com/qiuleping/RCS/internal/platform/httpx"
	"github.com/qiuleping/RCS/internal/platform/rdb"
	"github.com/qiuleping/RCS/internal/store"
)

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type userProfile struct {
	Username    string   `json:"username"`
	DisplayName string   `json:"displayName"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	AreaIDs     []string `json:"areaIds"`
}

type tokenResp struct {
	AccessToken  string      `json:"accessToken"`
	RefreshToken string      `json:"refreshToken"`
	ExpiresIn    int         `json:"expiresIn"`
	TokenType    string      `json:"tokenType"`
	User         userProfile `json:"user"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	if strings.TrimSpace(req.Username) == "" || req.Password == "" {
		httpx.Fail(w, r, httpx.BadRequest("用户名和口令必填"))
		return
	}
	u, err := s.Store.GetUserAuth(r.Context(), req.Username)
	if err != nil {
		httpx.Fail(w, r, httpx.Unauthorized("用户名或口令错误"))
		return
	}
	if u.Status != "active" || !auth.VerifyPassword(u.PasswordHash, req.Password) {
		httpx.Fail(w, r, httpx.Unauthorized("用户名或口令错误"))
		return
	}
	resp, err := s.issueTokens(r.Context(), u)
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	s.Store.TouchLogin(r.Context(), u.ID)
	s.audit(r, "auth.login", "user", u.Username, nil, map[string]any{"roles": u.Roles}, "")
	httpx.Write(w, r, resp)
}

func (s *Server) issueTokens(ctx context.Context, u *store.UserAuth) (*tokenResp, error) {
	now := time.Now()
	access := auth.Claims{Sub: u.Username, Name: u.DisplayName, Roles: u.Roles, Perms: u.Permissions,
		Typ: "access", JTI: uuid.NewString(), Iat: now.Unix(), Exp: now.Add(s.Cfg.JWTTTL).Unix()}
	accessToken, err := auth.Sign(s.Cfg.JWTSecret, access)
	if err != nil {
		return nil, err
	}
	refresh := auth.Claims{Sub: u.Username, Typ: "refresh", JTI: uuid.NewString(), Iat: now.Unix(), Exp: now.Add(s.Cfg.RefreshTTL).Unix()}
	refreshToken, err := auth.Sign(s.Cfg.JWTSecret, refresh)
	if err != nil {
		return nil, err
	}
	if err := s.Store.RDB.Set(ctx, rdb.Key(s.Cfg.Env, "auth", "refresh", refresh.JTI), u.Username, s.Cfg.RefreshTTL).Err(); err != nil {
		return nil, err
	}
	return &tokenResp{AccessToken: accessToken, RefreshToken: refreshToken, ExpiresIn: int(s.Cfg.JWTTTL.Seconds()),
		TokenType: "Bearer", User: userProfile{Username: u.Username, DisplayName: u.DisplayName, Roles: u.Roles, Permissions: u.Permissions, AreaIDs: u.AreaIDs}}, nil
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Fail(w, r, err)
		return
	}
	c, err := auth.Parse(s.Cfg.JWTSecret, req.RefreshToken)
	if err != nil || c.Typ != "refresh" {
		httpx.Fail(w, r, httpx.Unauthorized("刷新令牌无效"))
		return
	}
	key := rdb.Key(s.Cfg.Env, "auth", "refresh", c.JTI)
	if _, err := s.Store.RDB.Get(r.Context(), key).Result(); err != nil {
		httpx.Fail(w, r, httpx.Unauthorized("刷新令牌已失效"))
		return
	}
	_ = s.Store.RDB.Del(r.Context(), key).Err()
	u, err := s.Store.GetUserAuth(r.Context(), c.Sub)
	if err != nil {
		httpx.Fail(w, r, httpx.Unauthorized("用户不存在或已禁用"))
		return
	}
	resp, err := s.issueTokens(r.Context(), u)
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.Write(w, r, resp)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refreshToken"`
	}
	_ = httpx.Decode(r, &req)
	if req.RefreshToken != "" {
		if c, err := auth.Parse(s.Cfg.JWTSecret, req.RefreshToken); err == nil {
			_ = s.Store.RDB.Del(r.Context(), rdb.Key(s.Cfg.Env, "auth", "refresh", c.JTI)).Err()
		}
	}
	s.audit(r, "auth.logout", "user", httpx.Actor(r.Context()), nil, nil, "")
	httpx.Write(w, r, map[string]any{"loggedOutAt": store.NowISO()})
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request) {
	u, err := s.Store.GetUserAuth(r.Context(), httpx.Actor(r.Context()))
	if err != nil {
		httpx.Fail(w, r, httpx.Unauthorized("用户不存在"))
		return
	}
	httpx.Write(w, r, userProfile{Username: u.Username, DisplayName: u.DisplayName, Roles: u.Roles, Permissions: u.Permissions, AreaIDs: u.AreaIDs})
}
