package store

import (
	"context"
	"time"
)

type UserAuth struct {
	ID           string
	Username     string
	DisplayName  string
	PasswordHash string
	Status       string
	Roles        []string
	Permissions  []string
	AreaIDs      []string
}

func (s *Store) GetUserAuth(ctx context.Context, username string) (*UserAuth, error) {
	var u UserAuth
	err := s.PG.QueryRow(ctx, `SELECT id::text, username, display_name, password_hash, status FROM rcs.app_user WHERE username=$1`, username).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Status)
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.PG.Query(ctx, `SELECT r.code FROM rcs.user_role ur JOIN rcs.role r ON r.id=ur.role_id WHERE ur.user_id=$1 ORDER BY r.code`, u.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			rows.Close()
			return nil, err
		}
		u.Roles = append(u.Roles, code)
	}
	rows.Close()
	rows, err = s.PG.Query(ctx, `SELECT DISTINCT rp.permission_code FROM rcs.user_role ur
		JOIN rcs.role_permission rp ON rp.role_id=ur.role_id WHERE ur.user_id=$1 ORDER BY rp.permission_code`, u.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			rows.Close()
			return nil, err
		}
		u.Permissions = append(u.Permissions, code)
	}
	rows.Close()
	rows, err = s.PG.Query(ctx, `SELECT DISTINCT unnest(area_ids) FROM rcs.area_acl WHERE subject_type='user' AND subject_id=$1`, u.Username)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var area string
		if err := rows.Scan(&area); err != nil {
			rows.Close()
			return nil, err
		}
		u.AreaIDs = append(u.AreaIDs, area)
	}
	rows.Close()
	return &u, nil
}

func (s *Store) TouchLogin(ctx context.Context, id string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.app_user SET last_login_at=now() WHERE id=$1`, id)
}

type TokenState struct {
	Token     string    `json:"token"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expiresAt"`
	Revoked   bool      `json:"revoked"`
}
