package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ApplyVehicleTelemetry 由真实接入通道写入车辆最新态：位置、电量、对外状态与心跳。
// 状态变化时补写 vehicle_state_history（VEH-006）。
func (s *Store) ApplyVehicleTelemetry(ctx context.Context, vehicleID, status, internal string, battery int, pos Position, at time.Time) error {
	if at.IsZero() {
		at = time.Now()
	}
	pos.At = &at
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT status FROM rcs.vehicle WHERE id=$1 FOR UPDATE`, vehicleID).Scan(&old); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.vehicle SET status=$2, internal_status=NULLIF($3,''), battery=$4,
			position=$5, last_heartbeat_at=$6, updated_at=now(), version=version+1 WHERE id=$1`,
			vehicleID, status, internal, nullableInt(battery), marshal(pos), at); err != nil {
			return err
		}
		if old != status {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.vehicle_state_history (vehicle_id,status,battery,position)
				VALUES ($1,$2,$3,$4)`, vehicleID, status, nullableInt(battery), marshal(pos)); err != nil {
				return err
			}
		}
		return nil
	})
}

// MarkVehicleOffline 由接入通道判定断连后置离线并释放其资源占用（VEH-005）。
func (s *Store) MarkVehicleOffline(ctx context.Context, vehicleID string) error {
	return s.Tx(ctx, func(tx pgx.Tx) error {
		var old string
		if err := tx.QueryRow(ctx, `SELECT status FROM rcs.vehicle WHERE id=$1 FOR UPDATE`, vehicleID).Scan(&old); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if old == "offline" {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE rcs.vehicle SET status='offline', updated_at=now(), version=version+1 WHERE id=$1`, vehicleID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.vehicle_state_history (vehicle_id,status) VALUES ($1,'offline')`, vehicleID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE rcs.resource_occupancy SET released_at=now(), release_reason='车辆离线'
			WHERE holder_type='vehicle' AND holder_id=$1 AND released_at IS NULL`, vehicleID)
		return err
	})
}

// OpenVehicleSession 记录接入会话（VEH-002 连接/断连可观测）。
func (s *Store) OpenVehicleSession(ctx context.Context, vehicleID, connectionID, gateway, protocol string) {
	_, _ = s.PG.Exec(ctx, `INSERT INTO rcs.vehicle_session (vehicle_id,connection_id,gateway,protocol)
		VALUES ($1,$2,$3,$4)`, vehicleID, connectionID, gateway, protocol)
}

// CloseVehicleSession 关闭当前会话。
func (s *Store) CloseVehicleSession(ctx context.Context, vehicleID, connectionID, reason string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.vehicle_session SET disconnected_at=now(), close_reason=$3
		WHERE vehicle_id=$1 AND connection_id=$2 AND disconnected_at IS NULL`, vehicleID, connectionID, reason)
}

// InsertVehicleOrder 记录下发给车端的订单（VEH-002 下发确认与重连续传依据）。
func (s *Store) InsertVehicleOrder(ctx context.Context, orderID, vehicleID, taskID string, updateID int, payload any) error {
	_, err := s.PG.Exec(ctx, `INSERT INTO rcs.vehicle_order (order_id,vehicle_id,task_id,order_update_id,payload,state)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,$5,'issued') ON CONFLICT (order_id) DO NOTHING`,
		orderID, vehicleID, taskID, updateID, marshal(payload))
	return err
}

// UpdateVehicleOrderState 更新订单状态（issued/accepted/running/finished/failed/superseded）。
func (s *Store) UpdateVehicleOrderState(ctx context.Context, orderID, state, errMsg string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.vehicle_order SET state=$2,
		acked_at=CASE WHEN $2 IN ('accepted','running') THEN COALESCE(acked_at,now()) ELSE acked_at END,
		finished_at=CASE WHEN $2 IN ('finished','failed','superseded') THEN now() ELSE finished_at END,
		error=NULLIF($3,'') WHERE order_id=$1`, orderID, state, errMsg)
}

// PendingVehicleOrder 是重连续传所需的订单快照。
type PendingVehicleOrder struct {
	OrderID       string
	TaskID        string
	UpdateID      int
	State         string
	Payload       []byte
}

// PendingOrders 返回未终结订单，供重连后恢复（VEH-002）。
func (s *Store) PendingOrders(ctx context.Context, vehicleID string) ([]PendingVehicleOrder, error) {
	rows, err := s.PG.Query(ctx, `SELECT order_id, COALESCE(task_id::text,''), order_update_id, state, payload::text
		FROM rcs.vehicle_order WHERE vehicle_id=$1 AND state IN ('issued','accepted','running')
		ORDER BY issued_at DESC LIMIT 20`, vehicleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingVehicleOrder
	for rows.Next() {
		var o PendingVehicleOrder
		if err := rows.Scan(&o.OrderID, &o.TaskID, &o.UpdateID, &o.State, &o.Payload); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpdateVehicleCommandState 更新控制指令三态（VEH-007）。
func (s *Store) UpdateVehicleCommandState(ctx context.Context, commandID, state, errMsg string) {
	_, _ = s.PG.Exec(ctx, `UPDATE rcs.vehicle_command SET state=$2, finished_at=CASE WHEN $2 IN ('acked','failed','timeout') THEN now() ELSE finished_at END,
		error=NULLIF($3,'') WHERE id::text=$1`, commandID, state, errMsg)
}
