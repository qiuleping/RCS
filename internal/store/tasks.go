package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/qiuleping/RCS/internal/domain"
)

type Task struct {
	ID                   string         `json:"id"`
	ClientID             string         `json:"clientId"`
	ExtTaskID            string         `json:"extTaskId"`
	SceneID              string         `json:"sceneId"`
	MapID                string         `json:"mapId"`
	Type                 string         `json:"type"`
	Priority             string         `json:"priority"`
	Status               string         `json:"status"`
	StatusSeq            int            `json:"statusSeq"`
	VehicleID            string         `json:"vehicleId"`
	VehicleCode          string         `json:"vehicleCode"`
	RequestedVehicleCode string         `json:"requestedVehicleCode"`
	MachineType          string         `json:"machineType"`
	Token                string         `json:"token"`
	CarrierNos           []string       `json:"carrierNos"`
	Origin               string         `json:"origin"`
	WaitReason           string         `json:"waitReason"`
	FailReason           string         `json:"failReason"`
	CurrentStation       string         `json:"currentStation"`
	CurrentLayer         int            `json:"currentLayer"`
	CreatedAt            time.Time      `json:"createdAt"`
	DispatchedAt         *time.Time     `json:"dispatchedAt"`
	StartedAt            *time.Time     `json:"startedAt"`
	FinishedAt           *time.Time     `json:"finishedAt"`
	Version              int64          `json:"version"`
	ExtPayload           map[string]any `json:"extPayload"`
}

type TaskAction struct {
	Seq        int            `json:"seq"`
	Type       string         `json:"type"`
	Station    string         `json:"station"`
	Layer      int            `json:"layer"`
	Status     string         `json:"status"`
	Params     map[string]any `json:"params"`
	Result     map[string]any `json:"result"`
	StartedAt  *time.Time     `json:"startedAt"`
	FinishedAt *time.Time     `json:"finishedAt"`
}

type TaskEventView struct {
	Seq      int       `json:"seq"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Source   string    `json:"source"`
	Operator string    `json:"operator"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
}

type TaskResource struct {
	Type string     `json:"type"`
	ID   string     `json:"id"`
	From time.Time  `json:"from"`
	To   *time.Time `json:"to"`
}

type TaskDetail struct {
	Task
	Actions   []TaskAction    `json:"actions"`
	Timeline  []TaskEventView `json:"timeline"`
	Resources []TaskResource  `json:"resources"`
}

type TaskListItem struct {
	ID             string     `json:"id"`
	ExtTaskID      string     `json:"extTaskId"`
	ClientID       string     `json:"clientId"`
	Status         string     `json:"status"`
	Priority       string     `json:"priority"`
	VehicleID      *string    `json:"vehicleId"`
	VehicleCode    *string    `json:"vehicleCode"`
	MapID          string     `json:"mapId"`
	SceneID        string     `json:"sceneId"`
	Type           string     `json:"type"`
	CurrentStation string     `json:"currentStation"`
	CurrentLayer   int        `json:"currentLayer"`
	WaitReason     *string    `json:"waitReason"`
	FailReason     *string    `json:"failReason"`
	CreatedAt      time.Time  `json:"createdAt"`
	DispatchedAt   *time.Time `json:"dispatchedAt"`
	FinishedAt     *time.Time `json:"finishedAt"`
	Version        int64      `json:"version"`
}

type TaskFilter struct {
	MapID    string
	Status   []string
	Priority []string
	ClientID string
	Vehicle  string
	AreaID   string
	SceneID  string
	Keyword  string
	From     time.Time
	To       time.Time
	Cursor   string
	Limit    int
}

const maxTaskListLimit = 200

const taskSelect = `
	SELECT t.id::text, t.client_id, t.ext_task_id, COALESCE(t.scene_id::text,''), t.map_id::text, t.type, t.priority,
	       t.status, t.status_seq, COALESCE(t.vehicle_id::text,''), COALESCE(v.code,''), COALESCE(t.requested_vehicle_code,''),
	       COALESCE(t.machine_type,''), COALESCE(t.token,''), t.carrier_nos, t.origin, COALESCE(t.wait_reason,''),
	       COALESCE(t.fail_reason,''), COALESCE(t.current_station,''), COALESCE(t.current_layer,0), t.created_at,
	       t.dispatched_at, t.started_at, t.finished_at, t.version, t.ext_payload
	FROM rcs.task t LEFT JOIN rcs.vehicle v ON v.id = t.vehicle_id`

const taskListSelect = `
	SELECT t.id::text, t.client_id, t.ext_task_id, COALESCE(t.scene_id::text,''), t.map_id::text, t.type, t.priority,
	       t.status, COALESCE(t.vehicle_id::text,''), COALESCE(v.code,''), COALESCE(t.current_station,''),
	       COALESCE(t.current_layer,0), COALESCE(t.wait_reason,''), COALESCE(t.fail_reason,''), t.created_at,
	       t.dispatched_at, t.finished_at, t.version
	FROM rcs.task t LEFT JOIN rcs.vehicle v ON v.id = t.vehicle_id`

func scanTask(row pgx.Row) (*Task, error) {
	var t Task
	var payload []byte
	if err := row.Scan(&t.ID, &t.ClientID, &t.ExtTaskID, &t.SceneID, &t.MapID, &t.Type, &t.Priority,
		&t.Status, &t.StatusSeq, &t.VehicleID, &t.VehicleCode, &t.RequestedVehicleCode, &t.MachineType,
		&t.Token, &t.CarrierNos, &t.Origin, &t.WaitReason, &t.FailReason, &t.CurrentStation, &t.CurrentLayer,
		&t.CreatedAt, &t.DispatchedAt, &t.StartedAt, &t.FinishedAt, &t.Version, &payload); err != nil {
		return nil, err
	}
	_ = scanJSONB(payload, &t.ExtPayload)
	if t.ExtPayload == nil {
		t.ExtPayload = map[string]any{}
	}
	return &t, nil
}

func (s *Store) GetTaskByExt(ctx context.Context, clientID, extTaskID string) (*Task, error) {
	t, err := scanTask(s.PG.QueryRow(ctx, taskSelect+` WHERE t.client_id=$1 AND t.ext_task_id=$2`, clientID, extTaskID))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *Store) GetTask(ctx context.Context, id string) (*TaskDetail, error) {
	t, err := scanTask(s.PG.QueryRow(ctx, taskSelect+` WHERE t.id=$1`, id))
	if pgErrNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d := &TaskDetail{Task: *t}
	rows, err := s.PG.Query(ctx, `SELECT seq,type,station_id,layer,status,params,result,started_at,finished_at
		FROM rcs.task_action WHERE task_id=$1 ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var a TaskAction
		var params, result []byte
		if err := rows.Scan(&a.Seq, &a.Type, &a.Station, &a.Layer, &a.Status, &params, &result, &a.StartedAt, &a.FinishedAt); err != nil {
			rows.Close()
			return nil, err
		}
		_ = scanJSONB(params, &a.Params)
		_ = scanJSONB(result, &a.Result)
		if a.Params == nil {
			a.Params = map[string]any{}
		}
		d.Actions = append(d.Actions, a)
	}
	rows.Close()

	rows, err = s.PG.Query(ctx, `SELECT seq,COALESCE(from_status,''),to_status,source,COALESCE(operator,''),COALESCE(reason,''),occurred_at
		FROM rcs.task_event WHERE task_id=$1 ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e TaskEventView
		if err := rows.Scan(&e.Seq, &e.From, &e.To, &e.Source, &e.Operator, &e.Reason, &e.At); err != nil {
			rows.Close()
			return nil, err
		}
		d.Timeline = append(d.Timeline, e)
	}
	rows.Close()

	rows, err = s.PG.Query(ctx, `SELECT r.type, r.code, o.started_at, o.released_at
		FROM rcs.resource_occupancy o JOIN rcs.resource r ON r.id=o.resource_id
		WHERE o.task_id=$1 ORDER BY o.started_at`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r TaskResource
		if err := rows.Scan(&r.Type, &r.ID, &r.From, &r.To); err != nil {
			rows.Close()
			return nil, err
		}
		d.Resources = append(d.Resources, r)
	}
	rows.Close()
	if d.Actions == nil {
		d.Actions = []TaskAction{}
	}
	if d.Timeline == nil {
		d.Timeline = []TaskEventView{}
	}
	if d.Resources == nil {
		d.Resources = []TaskResource{}
	}
	return d, nil
}

func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]TaskListItem, int, bool, string, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > maxTaskListLimit {
		f.Limit = maxTaskListLimit
	}
	var where []string
	var args []any
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", fmt.Sprintf("$%d", len(args)), 1)
		}
		where = append(where, cond)
	}
	if f.MapID != "" {
		add("t.map_id = ?::uuid", f.MapID)
	}
	if len(f.Status) > 0 {
		add("t.status = ANY(?)", f.Status)
	}
	if len(f.Priority) > 0 {
		add("t.priority = ANY(?)", f.Priority)
	}
	if f.ClientID != "" {
		add("t.client_id = ?", f.ClientID)
	}
	if f.Vehicle != "" {
		add("(t.vehicle_id::text = ? OR v.code = ?)", f.Vehicle, f.Vehicle)
	}
	if f.AreaID != "" {
		add("t.current_station LIKE ?", f.AreaID+"%")
	}
	if f.SceneID != "" {
		add("t.scene_id::text = ?", f.SceneID)
	}
	if f.Keyword != "" {
		add("(t.id::text ILIKE ? OR t.ext_task_id ILIKE ? OR array_to_string(COALESCE(t.carrier_nos,'{}'),',') ILIKE ?)",
			"%"+f.Keyword+"%", "%"+f.Keyword+"%", "%"+f.Keyword+"%")
	}
	if !f.From.IsZero() {
		add("t.created_at >= ?", f.From)
	}
	if !f.To.IsZero() {
		add("t.created_at <= ?", f.To)
	}
	countSQL := `SELECT count(*) FROM rcs.task t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id`
	if len(where) > 0 {
		countSQL += " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.PG.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, false, "", err
	}

	if f.Cursor != "" {
		if t, id, err := decodeCursor(f.Cursor); err == nil {
			add("(t.created_at, t.id) < (?, ?::uuid)", t, id)
		}
	}
	sql := taskListSelect
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += " ORDER BY t.created_at DESC, t.id DESC LIMIT ?"
	args = append(args, f.Limit+1)
	sql = strings.Replace(sql, "?", fmt.Sprintf("$%d", len(args)), 1)
	rows, err := s.PG.Query(ctx, sql, args...)
	if err != nil {
		return nil, 0, false, "", err
	}
	defer rows.Close()
	var items []TaskListItem
	for rows.Next() {
		var t TaskListItem
		if err := rows.Scan(&t.ID, &t.ClientID, &t.ExtTaskID, &t.SceneID, &t.MapID, &t.Type, &t.Priority,
			&t.Status, &t.VehicleID, &t.VehicleCode, &t.CurrentStation, &t.CurrentLayer, &t.WaitReason, &t.FailReason,
			&t.CreatedAt, &t.DispatchedAt, &t.FinishedAt, &t.Version); err != nil {
			return nil, 0, false, "", err
		}
		// 未分派/非对应状态的字段输出 null（裁定 C-01）。
		t.VehicleID = emptyToNil(t.VehicleID)
		t.VehicleCode = emptyToNil(t.VehicleCode)
		t.WaitReason = emptyToNil(t.WaitReason)
		t.FailReason = emptyToNil(t.FailReason)
		if t.Status != "wait" {
			t.WaitReason = nil
		}
		if t.Status != "failed" {
			t.FailReason = nil
		}
		items = append(items, t)
	}
	hasMore := len(items) > f.Limit
	if hasMore {
		items = items[:f.Limit]
	}
	next := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	if items == nil {
		items = []TaskListItem{}
	}
	return items, total, hasMore, next, rows.Err()
}

type cursor struct {
	T  time.Time `json:"t"`
	ID string    `json:"id"`
}

func encodeCursor(t time.Time, id string) string {
	b, _ := json.Marshal(cursor{T: t, ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", err
	}
	var c cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return time.Time{}, "", err
	}
	return c.T, c.ID, nil
}

// emptyToNil 空串统一输出 null（列表空值语义，裁定 C-01）。
func emptyToNil(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}

type CreateAction struct {
	Type    string         `json:"type"`
	Station string         `json:"station"`
	Layer   int            `json:"layer"`
	Params  map[string]any `json:"params"`
}

type CreateTaskInput struct {
	ClientID    string
	ExtTaskID   string
	MapID       string
	SceneID     string
	Priority    string
	MachineType string
	VehicleCode string
	Token       string
	CarrierNos  []string
	Origin      string
	Actions     []CreateAction
	ExtPayload  map[string]any
}

// CreateTask 幂等创建任务；同步写 task_action / task_event / outbox（EXT-002 前 5 步同事务）。
func (s *Store) CreateTask(ctx context.Context, in CreateTaskInput) (*Task, bool, error) {
	if len(in.Actions) == 0 {
		return nil, false, fmt.Errorf("任务动作不能为空")
	}
	var taskID string
	created := true
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO rcs.task
			(client_id,ext_task_id,scene_id,map_id,type,priority,status,vehicle_id,requested_vehicle_code,machine_type,token,carrier_nos,origin,current_station,current_layer,ext_payload)
			VALUES ($1,$2,NULLIF($3,'')::uuid,$4,$5,$6,'wait',
			        (SELECT id FROM rcs.vehicle WHERE code=$7 AND deleted_at IS NULL LIMIT 1),
			        NULLIF($7,''),NULLIF($8,''),NULLIF($9,''),$10,$11,$12,$13,$14)
			ON CONFLICT (client_id, ext_task_id) DO NOTHING
			RETURNING id::text`,
			in.ClientID, in.ExtTaskID, in.SceneID, in.MapID, in.Actions[0].Type, in.Priority,
			in.VehicleCode, in.MachineType, in.Token, in.CarrierNos, defaultStr(in.Origin, "external"),
			in.Actions[0].Station, in.Actions[0].Layer, marshal(in.ExtPayload)).Scan(&taskID)
		if pgErrNotFound(err) {
			created = false
			return tx.QueryRow(ctx, `SELECT id::text FROM rcs.task WHERE client_id=$1 AND ext_task_id=$2`,
				in.ClientID, in.ExtTaskID).Scan(&taskID)
		}
		if err != nil {
			return err
		}
		for i, a := range in.Actions {
			if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_action (task_id,seq,type,station_id,layer,status,params)
				VALUES ($1,$2,$3,$4,$5,'pending',$6)`, taskID, i+1, a.Type, a.Station, a.Layer, marshal(a.Params)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_event (task_id,seq,from_status,to_status,source,operator,reason)
			VALUES ($1,1,NULL,'wait','external',$2,'任务已受理')`, taskID, in.ClientID); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d", time.Now().UnixNano()), "type": "task.created", "version": 1,
			"occurredAt": NowISO(), "mapId": in.MapID, "shardKey": in.MapID,
			"payload": map[string]any{"taskId": taskID, "extTaskId": in.ExtTaskID, "clientId": in.ClientID, "status": "wait",
				"vehicleId": "", "station": "", "layer": 0, "seq": 1, "opTime": NowISO()}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:task", in.MapID, ev)
	})
	if err != nil {
		return nil, false, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, false, err
	}
	return &t.Task, created, nil
}

type TransitionInput struct {
	TaskID         string
	From           string
	To             string
	Source         string
	Operator       string
	Reason         string
	Payload        map[string]any
	VehicleID      string
	CurrentStation string
	CurrentLayer   int
	FailReason     string
}

// TransitionTask 是任务状态的唯一写入口（乐观锁 + 事件 + 回调 + outbox 同事务）。
func (s *Store) TransitionTask(ctx context.Context, in TransitionInput) (*Task, error) {
	if err := domain.CheckTransition(in.From, in.To); err != nil {
		return nil, err
	}
	var seq int
	var mapID string
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var cur string
		var version int64
		if err := tx.QueryRow(ctx, `SELECT status, version, map_id::text FROM rcs.task WHERE id=$1 FOR UPDATE`, in.TaskID).Scan(&cur, &version, &mapID); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if cur != in.From {
			return fmt.Errorf("%w: 任务当前状态为 %s", ErrConflict, cur)
		}
		if err := tx.QueryRow(ctx, `UPDATE rcs.task SET status=$2, status_seq=status_seq+1, version=version+1,
			dispatched_at = CASE WHEN $2='dispatch' THEN now() ELSE dispatched_at END,
			started_at = CASE WHEN $2 IN ('load','unload') AND started_at IS NULL THEN now() ELSE started_at END,
			finished_at = CASE WHEN $2 IN ('finished','finished_manual','failed','cancel') THEN now() ELSE finished_at END,
			vehicle_id = COALESCE(NULLIF($3,'')::uuid, vehicle_id),
			current_station = COALESCE(NULLIF($4,''), current_station),
			current_layer = CASE WHEN $5 > 0 THEN $5 ELSE current_layer END,
			wait_reason = CASE WHEN $2='dispatch' THEN NULL ELSE wait_reason END,
			fail_reason = COALESCE(NULLIF($6,''), fail_reason)
			WHERE id=$1 AND status=$7 RETURNING status_seq, map_id::text`,
			in.TaskID, in.To, in.VehicleID, in.CurrentStation, in.CurrentLayer, in.FailReason, in.From).Scan(&seq, &mapID); err != nil {
			if pgErrNotFound(err) {
				return fmt.Errorf("%w: 任务状态已变化", ErrConflict)
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_event (task_id,seq,from_status,to_status,source,operator,reason,payload)
			VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''),$8)`,
			in.TaskID, seq, in.From, in.To, in.Source, in.Operator, in.Reason, marshal(in.Payload)); err != nil {
			return err
		}
		// 终态/取消释放占用（RES-007）
		if domain.IsTerminal(in.To) {
			if _, err := tx.Exec(ctx, `UPDATE rcs.resource_occupancy SET released_at=now(), release_reason=$2
				WHERE task_id=$1 AND released_at IS NULL`, in.TaskID, "任务终态: "+in.To); err != nil {
				return err
			}
		}
		// 状态反馈（每个 (task_id,status_seq) 仅一条）
		status := map[string]any{"ReqId": "FB-" + fmt.Sprintf("%d", time.Now().UnixNano()), "ClientId": "",
			"ReqTime": NowISO(), "Data": map[string]any{"Id": "", "Status": in.To, "Layer": in.CurrentLayer, "VehicleId": in.VehicleID, "OpTime": NowISO()}}
		var clientID, extID, station string
		var layer int
		var vehicleCode string
		_ = tx.QueryRow(ctx, `SELECT t.client_id, t.ext_task_id, COALESCE(t.current_station,''), COALESCE(t.current_layer,0), COALESCE(v.code,'')
			FROM rcs.task t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id WHERE t.id=$1`, in.TaskID).Scan(&clientID, &extID, &station, &layer, &vehicleCode)
		status["ClientId"] = clientID
		status["Data"] = map[string]any{"Id": extID, "Status": in.To, "Station": station, "Layer": layer, "VehicleId": vehicleCode, "OpTime": NowISO()}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.ext_callback (client_id,task_id,status_seq,status,payload,state,next_retry_at,req_id)
			VALUES ($1,$2,$3,$4,$5,'pending',now(),$6) ON CONFLICT (task_id,status_seq) DO NOTHING`,
			clientID, in.TaskID, seq, in.To, marshal(status), status["ReqId"]); err != nil {
			return err
		}
		evType := "task.stage_changed"
		if domain.IsTerminal(in.To) {
			evType = "task.terminal"
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d-%s", time.Now().UnixNano(), in.TaskID[:8]), "type": evType, "version": 1,
			"occurredAt": NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"taskId": in.TaskID, "status": in.To, "from": in.From, "to": in.To, "seq": seq,
				"vehicleId": in.VehicleID, "station": station, "layer": layer, "opTime": NowISO()}}
		if err := InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:task", mapID, ev); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	d, err := s.GetTask(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	return &d.Task, nil
}

func (s *Store) StartAction(ctx context.Context, taskID string, seq int) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.task_action SET status='running', started_at=COALESCE(started_at,now())
		WHERE task_id=$1 AND seq=$2 AND status='pending'`, taskID, seq)
	return err
}

func (s *Store) FinishAction(ctx context.Context, taskID string, seq int) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.task_action SET status='done', finished_at=now()
		WHERE task_id=$1 AND seq=$2 AND status IN ('pending','running')`, taskID, seq)
	return err
}

func (s *Store) FailAction(ctx context.Context, taskID string, seq int, reason string) error {
	_, err := s.PG.Exec(ctx, `UPDATE rcs.task_action SET status='failed', finished_at=now(), result=$3
		WHERE task_id=$1 AND seq=$2`, taskID, seq, marshal(map[string]any{"reason": reason}))
	return err
}

// SetTaskPriority 仅 wait 可调优先级，追加状态事件并递增 status_seq（api-contract 5.5）。
func (s *Store) SetTaskPriority(ctx context.Context, id, priority, actor, reason string) (*Task, error) {
	var mapID string
	err := s.Tx(ctx, func(tx pgx.Tx) error {
		var status string
		var seq int
		if err := tx.QueryRow(ctx, `SELECT status, status_seq, map_id::text FROM rcs.task WHERE id=$1 FOR UPDATE`, id).
			Scan(&status, &seq, &mapID); err != nil {
			if pgErrNotFound(err) {
				return ErrNotFound
			}
			return err
		}
		if status != domain.TaskWait {
			return fmt.Errorf("%w: 任务当前状态为 %s，仅 wait 可调整优先级", ErrConflict, status)
		}
		seq++
		if _, err := tx.Exec(ctx, `UPDATE rcs.task SET priority=$2, status_seq=$3, version=version+1,
			wait_reason = CASE WHEN $2='none' THEN '优先级 none, 暂不分派' ELSE NULL END WHERE id=$1`, id, priority, seq); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rcs.task_event (task_id,seq,from_status,to_status,source,operator,reason)
			VALUES ($1,$2,'wait','wait','manual',$3,$4)`, id, seq, actor, reason); err != nil {
			return err
		}
		ev := map[string]any{"eventId": "evt-" + fmt.Sprintf("%d-%s", time.Now().UnixNano(), id[:8]), "type": "task.priority_changed", "version": 1,
			"occurredAt": NowISO(), "mapId": mapID, "shardKey": mapID,
			"payload": map[string]any{"taskId": id, "priority": priority, "seq": seq}}
		return InsertOutbox(ctx, tx, ev["eventId"].(string), "ev:task", mapID, ev)
	})
	if err != nil {
		return nil, err
	}
	d, err := s.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	return &d.Task, nil
}

type WaitTask struct {
	TaskID      string
	ExtTaskID   string
	ClientID    string
	MapID       string
	Priority    string
	Type        string
	MachineType string
	VehicleCode string
	Token       string
	SceneID     string
	CreatedAt   time.Time
	Actions     []CreateAction
}

// WaitTasks 返回待派单队列（priority + created_at 排序，单周期上限）。
func (s *Store) WaitTasks(ctx context.Context, mapID string, limit int) ([]WaitTask, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.PG.Query(ctx, `SELECT id::text, ext_task_id, client_id, map_id::text, priority, type,
		COALESCE(machine_type,''), COALESCE(requested_vehicle_code,''), COALESCE(token,''), COALESCE(scene_id::text,''), created_at
		FROM rcs.task WHERE status='wait' AND priority <> 'none' AND ($1='' OR map_id::text=$1)
		ORDER BY CASE priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 WHEN 'low' THEN 2 ELSE 3 END, created_at
		LIMIT $2`, mapID, limit)
	if err != nil {
		return nil, err
	}
	var list []WaitTask
	var ids []string
	for rows.Next() {
		var t WaitTask
		if err := rows.Scan(&t.TaskID, &t.ExtTaskID, &t.ClientID, &t.MapID, &t.Priority, &t.Type,
			&t.MachineType, &t.VehicleCode, &t.Token, &t.SceneID, &t.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, t)
		ids = append(ids, t.TaskID)
	}
	rows.Close()
	if len(ids) == 0 {
		return list, nil
	}
	arows, err := s.PG.Query(ctx, `SELECT task_id::text, seq, type, station_id, layer, params FROM rcs.task_action
		WHERE task_id = ANY($1::uuid[]) ORDER BY task_id, seq`, ids)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	idx := map[string]int{}
	for i := range list {
		idx[list[i].TaskID] = i
	}
	for arows.Next() {
		var tid string
		var seq int
		var a CreateAction
		var params []byte
		if err := arows.Scan(&tid, &seq, &a.Type, &a.Station, &a.Layer, &params); err != nil {
			return nil, err
		}
		_ = scanJSONB(params, &a.Params)
		if i, ok := idx[tid]; ok {
			list[i].Actions = append(list[i].Actions, a)
		}
	}
	return list, arows.Err()
}

type ActiveTask struct {
	TaskID       string
	MapID        string
	Status       string
	StatusSeq    int
	VehicleID    string
	VehicleCode  string
	Priority     string
	CurrentLayer int
	DispatchedAt *time.Time
}

func (s *Store) ActiveTasks(ctx context.Context, mapID string) ([]ActiveTask, error) {
	rows, err := s.PG.Query(ctx, `SELECT t.id::text, t.map_id::text, t.status, t.status_seq, COALESCE(t.vehicle_id::text,''),
		COALESCE(v.code,''), t.priority, COALESCE(t.current_layer,0), t.dispatched_at
		FROM rcs.task t LEFT JOIN rcs.vehicle v ON v.id=t.vehicle_id
		WHERE t.status IN ('dispatch','load','unload') AND ($1='' OR t.map_id::text=$1)`, mapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActiveTask
	for rows.Next() {
		var t ActiveTask
		if err := rows.Scan(&t.TaskID, &t.MapID, &t.Status, &t.StatusSeq, &t.VehicleID, &t.VehicleCode, &t.Priority, &t.CurrentLayer, &t.DispatchedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
