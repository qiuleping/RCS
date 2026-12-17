package store

import (
	"context"
	"time"
)

type Overview struct {
	Vehicles struct {
		Total      int `json:"total"`
		Online     int `json:"online"`
		Work       int `json:"work"`
		Charging   int `json:"charging"`
		Error      int `json:"error"`
		Offline    int `json:"offline"`
		AvgBattery int `json:"avgBattery"`
	} `json:"vehicles"`
	Tasks struct {
		Active        int `json:"active"`
		Wait          int `json:"wait"`
		FinishedToday int `json:"finishedToday"`
		Failed        int `json:"failed"`
	} `json:"tasks"`
	Alarms struct {
		Active   int `json:"active"`
		Critical int `json:"critical"`
	} `json:"alarms"`
}

func (s *Store) Overview(ctx context.Context, mapID string) (*Overview, error) {
	var o Overview
	err := s.PG.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE status <> 'offline'),
		       count(*) FILTER (WHERE status = 'work'),
		       count(*) FILTER (WHERE status = 'charging'),
		       count(*) FILTER (WHERE status = 'error'),
		       count(*) FILTER (WHERE status = 'offline'),
		       COALESCE(round(avg(COALESCE(battery,0)))::int,0)
		FROM rcs.vehicle WHERE deleted_at IS NULL AND ($1='' OR map_id::text=$1)`, mapID).
		Scan(&o.Vehicles.Total, &o.Vehicles.Online, &o.Vehicles.Work, &o.Vehicles.Charging, &o.Vehicles.Error, &o.Vehicles.Offline, &o.Vehicles.AvgBattery)
	if err != nil {
		return nil, err
	}
	err = s.PG.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status IN ('wait','dispatch','load','unload')),
		       count(*) FILTER (WHERE status='wait'),
		       count(*) FILTER (WHERE status='finished' AND finished_at >= date_trunc('day', now())),
		       count(*) FILTER (WHERE status='failed')
		FROM rcs.task WHERE ($1='' OR map_id::text=$1)`, mapID).
		Scan(&o.Tasks.Active, &o.Tasks.Wait, &o.Tasks.FinishedToday, &o.Tasks.Failed)
	if err != nil {
		return nil, err
	}
	err = s.PG.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status='active'), count(*) FILTER (WHERE status='active' AND level='critical')
		FROM rcs.alarm WHERE ($1='' OR map_id::text=$1)`, mapID).
		Scan(&o.Alarms.Active, &o.Alarms.Critical)
	return &o, err
}

type VehicleTypeInfo struct {
	ID          string   `json:"id"`
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	MaxSpeed    float64  `json:"maxSpeed"`
	PayloadKG   int      `json:"payloadKg"`
	LiftCapable bool     `json:"liftCapable"`
	Actions     []string `json:"actions"`
}

type SceneInfo struct {
	ID     string   `json:"id"`
	Code   string   `json:"code"`
	Name   string   `json:"name"`
	MapIDs []string `json:"mapIds"`
	AreaIDs []string `json:"areaIds"`
}

func (s *Store) ListVehicleTypes(ctx context.Context) ([]VehicleTypeInfo, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, code, name, COALESCE(max_speed_mps,0)::float8, COALESCE(payload_kg,0), lift_capable, actions
		FROM rcs.vehicle_type WHERE is_enabled ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VehicleTypeInfo
	for rows.Next() {
		var v VehicleTypeInfo
		if err := rows.Scan(&v.ID, &v.Code, &v.Name, &v.MaxSpeed, &v.PayloadKG, &v.LiftCapable, &v.Actions); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if out == nil {
		out = []VehicleTypeInfo{}
	}
	return out, rows.Err()
}

func (s *Store) ListScenes(ctx context.Context) ([]SceneInfo, error) {
	rows, err := s.PG.Query(ctx, `SELECT id::text, code, name,
		COALESCE((SELECT array_agg(x::text) FROM unnest(map_ids) x), '{}'), area_ids
		FROM rcs.scene WHERE status='active' ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SceneInfo
	for rows.Next() {
		var sc SceneInfo
		if err := rows.Scan(&sc.ID, &sc.Code, &sc.Name, &sc.MapIDs, &sc.AreaIDs); err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	if out == nil {
		out = []SceneInfo{}
	}
	return out, rows.Err()
}

var _ = time.Now
