package algo

import "time"

// TrafficInput 交通管制插件输入（契约 5.2）。每周期一次批量调用。
type TrafficInput struct {
	Meta       SnapshotMeta    `json:"meta"`
	Contenders []AccessRequest `json:"contenders"`
	Locks      LockTableView   `json:"locks"`
	Queues     []QueueView     `json:"queues"`
	WaitGraph  []WaitForEdge   `json:"waitGraph"`
	Policy     TrafficPolicy   `json:"policy"`
	Params     map[string]any  `json:"params"`
}

// AccessRequest 单车路权请求。Requested 有序：站点 → 边 → 路口 → 区域 → 电梯。
type AccessRequest struct {
	VehicleID  string     `json:"vehicleId"`
	TaskID     string     `json:"taskId"`
	Priority   string     `json:"priority"` // high/normal/low
	Position   StationRef `json:"position"`
	Heading    string     `json:"heading"`
	Requested  []LockRef  `json:"requested"`
	Held       []LockRef  `json:"held"`
	WaitedMs   int64      `json:"waitedMs"`
	BlockedBy  []string   `json:"blockedBy"`
	DeadlineMs int64      `json:"deadlineMs"`
}

// LockRef 锁引用。
type LockRef struct {
	Type string `json:"type"` // station/edge/junction/area/elevator
	Key  string `json:"key"`
	Mode string `json:"mode"` // exclusive/shared
}

// LockTableView 当前锁表（只读）。
type LockTableView struct {
	Owners map[string][]LockHolder `json:"owners"`
	Leases map[string]time.Time    `json:"leases"`
}

// LockHolder 锁持有者。
type LockHolder struct {
	VehicleID  string    `json:"vehicleId"`
	TaskID     string    `json:"taskId"`
	Mode       string    `json:"mode"`
	Since      time.Time `json:"since"`
	LeaseUntil time.Time `json:"leaseUntil"`
}

// QueueView 单锁等待队列（按到达顺序）。
type QueueView struct {
	Key     string       `json:"key"`
	Waiting []QueueEntry `json:"waiting"`
}

// QueueEntry 等待队列条目。
type QueueEntry struct {
	VehicleID string    `json:"vehicleId"`
	Priority  string    `json:"priority"`
	Since     time.Time `json:"since"`
	WaitedMs  int64     `json:"waitedMs"`
}

// WaitForEdge 宿主预检测的等待图边。
type WaitForEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Lock string `json:"lock"`
}

// TrafficPolicy 管制策略（来自宿主配置）。
type TrafficPolicy struct {
	PriorityAgingSec        int            `json:"priorityAgingSec"`
	MaxLeaseMs              int            `json:"maxLeaseMs"`
	JunctionExclusive       bool           `json:"junctionExclusive"`
	OneWayEnforced          bool           `json:"oneWayEnforced"`
	MaxWaitBeforeRollbackMs int            `json:"maxWaitBeforeRollbackMs"`
	ElevatorCapacity        map[string]int `json:"elevatorCapacity"`
	AreaCapacity            map[string]int `json:"areaCapacity"`
	ForbiddenPairs          [][2]string    `json:"forbiddenPairs"`
}

// TrafficOutput 管制输出（契约 5.3）。
type TrafficOutput struct {
	Grants    []Grant              `json:"grants"`
	Denials   []Denial             `json:"denials"`
	Yields    []Yield              `json:"yields"`
	Rollbacks []Rollback           `json:"rollbacks"`
	Deadlocks []DeadlockResolution `json:"deadlocks"`
	Reasons   map[string]string    `json:"reasons"`
	Meta      map[string]any       `json:"meta"`
}

// Grant 授权。
type Grant struct {
	VehicleID string    `json:"vehicleId"`
	Locks     []LockRef `json:"locks"`
	LeaseMs   int       `json:"leaseMs"`
	Reason    string    `json:"reason"`
}

// Denial 拒绝。
type Denial struct {
	VehicleID    string  `json:"vehicleId"`
	Lock         LockRef `json:"lock"`
	Reason       string  `json:"reason"`
	RetryAfterMs int     `json:"retryAfterMs"`
}

// Yield 让行。
type Yield struct {
	VehicleID string    `json:"vehicleId"`
	Release   []LockRef `json:"release"`
	ToStation string    `json:"toStation"`
	Reason    string    `json:"reason"`
}

// Rollback 回退。
type Rollback struct {
	VehicleID string    `json:"vehicleId"`
	ToStation string    `json:"toStation"`
	Release   []LockRef `json:"release"`
	Reason    string    `json:"reason"`
}

// DeadlockResolution 死锁解除建议。
type DeadlockResolution struct {
	Cycle    []string `json:"cycle"`
	Strategy string   `json:"strategy"` // yield/reorder/rollback
	Victim   string   `json:"victim"`
	Reason   string   `json:"reason"`
}
