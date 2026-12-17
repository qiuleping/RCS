package realtime

import (
	"encoding/json"
	"log/slog"
	"net"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"
	"github.com/qiuleping/RCS/internal/platform/metrics"
)

// ioctlSIOCOUTQ 返回套接字内核发送队列未发送字节数（Linux）。
const ioctlSIOCOUTQ = 0x5411

// Event 是 WS 推送事件（api-contract 6.3）：topic 是前端分支的唯一依据。
type Event struct {
	EventID string         `json:"eventId"`
	Topic   string         `json:"topic"`
	MapID   string         `json:"mapId"`
	TS      string         `json:"ts"`
	Data    map[string]any `json:"data"`
}

const (
	batchWindow   = 50 * time.Millisecond
	maxPending    = 2000
	dropOldAbove  = 500
	degradedAfter = 500

	// 位置事件容量与丢弃口径（P2-02）：
	//   单连接 pending 上限 maxPending；位置事件超过 dropOldAbove 起丢弃最旧（每车合并后正常 ≤ 车数）。
	//   丢弃计入 rcs_ws_position_dropped_total，连接关闭时输出 positionDropRate，健康客户端应为 0。
	writeTimeout       = 30 * time.Second
	slowWriteAfter     = time.Second
	ctrlQueue          = 8
	sendQueueHighWater = 1 << 20 // 1MB：高于单帧 snapshot（500 车约 300KB），避免健康客户端误报
	// WS 关闭码（api-contract 6.5）
	closeAuthFailed = 4401
	closeSlowClient = 4408
	closeInternal   = 4500
)

type client struct {
	conn     *websocket.Conn
	mu       sync.Mutex
	topics   map[string]bool
	mapID    string
	floors   map[int]bool
	areas    map[string]bool
	send     chan []byte // 数据帧（batch/snapshot 等）
	ctrl     chan []byte // 控制帧（degraded），不参与丢弃
	wake     chan struct{}
	pending  []Event
	closed   bool
	user     string
	connID   string
	degraded bool
	// 位置事件入队/丢弃计数，用于丢弃率观测与门禁（P2-02）。
	posEnqueued int64
	posDropped  int64
}

type Hub struct {
	mu      sync.RWMutex
	clients map[*client]bool
}

func NewHub() *Hub { return &Hub{clients: map[*client]bool{}} }

func (h *Hub) Add(c *client) {
	h.mu.Lock()
	h.clients[c] = true
	h.mu.Unlock()
}

func (h *Hub) Remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.send)
		close(c.ctrl)
	}
	c.mu.Unlock()
}

// Broadcast 把增量事件投递到各连接的 50ms 合并窗口（api-contract 6.2 batch）。
func (h *Hub) Broadcast(ev Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.enqueue(ev)
	}
}

func (h *Hub) Count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func (c *client) enqueue(ev Event) {
	if !c.match(ev) {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if ev.Topic == "vehicle.position" {
		if vid, ok := ev.Data["vehicleId"].(string); ok && vid != "" {
			for i := len(c.pending) - 1; i >= 0; i-- {
				if c.pending[i].Topic == "vehicle.position" && c.pending[i].Data["vehicleId"] == vid {
					c.pending[i] = ev // 同车位置合并为最新
					c.mu.Unlock()
					select {
					case c.wake <- struct{}{}:
					default:
					}
					return
				}
			}
		}
	}
	degradedNow := false
	if len(c.pending) > dropOldAbove && ev.Topic == "vehicle.position" {
		c.dropOldestPositionLocked()
		degradedNow = c.markDegradedLocked("queue_overflow")
	}
	if len(c.pending) >= maxPending {
		// 先丢最旧位置事件；任务/告警等关键事件不得丢弃（api-contract 6.4）。
		c.dropAllPositionsLocked()
		if len(c.pending) >= maxPending {
			degradedNow = c.markDegradedLocked("queue_overflow") || degradedNow
			c.mu.Unlock()
			if degradedNow {
				c.pushDegraded("queue_overflow")
			}
			return
		}
	}
	c.pending = append(c.pending, ev)
	if ev.Topic == "vehicle.position" {
		c.posEnqueued++
		metrics.Inc("rcs_ws_position_enqueued_total")
	}
	// 严格大于 500 才降级：500 车全量位置合并后正好 500 条，不应误判为积压（P2-02）。
	if len(c.pending) > degradedAfter && c.markDegradedLocked("queue_overflow") {
		degradedNow = true
	}
	c.mu.Unlock()
	if degradedNow {
		c.pushDegraded("queue_overflow")
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// markDegradedLocked 置降级标记，返回是否为首次（调用方需持锁）。
func (c *client) markDegradedLocked(reason string) bool {
	if c.degraded {
		return false
	}
	c.degraded = true
	return true
}

// pushDegraded 通过独立控制通道下发 degraded（队列满时也不丢）。
func (c *client) pushDegraded(reason string) {
	raw, err := json.Marshal(map[string]any{"type": "degraded", "mode": "polling", "pollIntervalMs": 3000, "reason": reason})
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	select {
	case c.ctrl <- raw:
	default:
	}
}

func (c *client) dropOldestPositionLocked() {
	for i, ev := range c.pending {
		if ev.Topic == "vehicle.position" {
			c.pending = append(c.pending[:i], c.pending[i+1:]...)
			c.posDropped++
			metrics.Inc("rcs_ws_position_dropped_total")
			return
		}
	}
	c.pending = c.pending[1:]
}

func (c *client) dropAllPositionsLocked() {
	out := c.pending[:0]
	dropped := 0
	for _, ev := range c.pending {
		if ev.Topic != "vehicle.position" {
			out = append(out, ev)
		} else {
			dropped++
		}
	}
	c.pending = out
	if dropped > 0 {
		c.posDropped += int64(dropped)
		metrics.Add("rcs_ws_position_dropped_total", int64(dropped))
	}
}

// match 订阅过滤：topic + mapId + floorIds/areaIds（api-contract 6.1）。
// 事件不含位置字段时视为“不可判定”，放行以免误伤任务/告警类事件。
func (c *client) match(ev Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.mapID == "" {
		return false
	}
	if ev.MapID != c.mapID {
		return false
	}
	if len(c.topics) > 0 && !c.topics[ev.Topic] {
		return false
	}
	if len(c.floors) == 0 && len(c.areas) == 0 {
		return true
	}
	floorID, hasFloor, areaID, hasArea := eventLocation(ev)
	if len(c.floors) > 0 && hasFloor && !c.floors[floorID] {
		return false
	}
	if len(c.areas) > 0 && hasArea && !c.areas[areaID] {
		return false
	}
	return true
}

// eventLocation 按 topic 提取过滤字段；vehicle.position 的位置字段嵌套在 data.position 内。
func eventLocation(ev Event) (floorID int, hasFloor bool, areaID string, hasArea bool) {
	pick := func(m map[string]any) {
		if m == nil {
			return
		}
		if f, ok := numOf(m["floorId"]); ok {
			floorID, hasFloor = int(f), true
		}
		if a, ok := m["areaId"].(string); ok && a != "" {
			areaID, hasArea = a, true
		}
	}
	switch ev.Topic {
	case "vehicle.position", "vehicle.status":
		if pos, ok := ev.Data["position"].(map[string]any); ok {
			pick(pos)
		}
		pick(ev.Data)
	case "area.state":
		pick(ev.Data)
	case "task.status", "alarm":
		pick(ev.Data)
	}
	return
}

func numOf(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func (c *client) takeBatch() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) == 0 {
		return nil
	}
	out := c.pending
	c.pending = nil
	c.degraded = false
	return out
}

func (c *client) writeLoop() {
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		// 拥塞：不消费 wake，保留唤醒；待内核发送队列排空后回到顶部统一 flush。
		if c.congested() {
			c.mu.Lock()
			first := c.markDegradedLocked("queue_overflow")
			c.mu.Unlock()
			if first {
				c.pushDegraded("queue_overflow")
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		// 控制帧优先：degraded 必须在数据帧之前送达。
		if raw, ok := c.popCtrl(); ok {
			if !c.writeFrame(websocket.TextMessage, raw) {
				return
			}
			continue
		}
		// pending 非空即 flush：任何路径都不得只消费 wake 而不冲洗 pending（P2-01）。
		if c.hasPending() {
			timer := time.NewTimer(batchWindow)
		wait:
			for {
				select {
				case <-timer.C:
					break wait
				case <-c.wake:
					// 合并窗口内继续累积；窗口到期后统一取走全部 pending。
				}
			}
			events := c.takeBatch()
			if len(events) == 0 {
				continue
			}
			raw, err := json.Marshal(map[string]any{"type": "batch", "events": events})
			if err != nil {
				continue
			}
			if !c.writeFrame(websocket.TextMessage, raw) {
				return
			}
			continue
		}
		select {
		case <-c.wake:
			// 仅作唤醒，回到顶部统一 flush，避免丢失唤醒导致 pending 滞留。
		case raw, ok := <-c.send:
			if !ok {
				return
			}
			if !c.writeFrame(websocket.TextMessage, raw) {
				return
			}
		case raw, ok := <-c.ctrl:
			if !ok {
				return
			}
			if !c.writeFrame(websocket.TextMessage, raw) {
				return
			}
		case <-ping.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.shutdown(closeInternal, "write_timeout")
				return
			}
		}
	}
}

func (c *client) hasPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) > 0
}

// congested 读取内核发送队列字节数，判断客户端是否已停止消费。
func (c *client) congested() bool {
	tcp, ok := c.conn.UnderlyingConn().(*net.TCPConn)
	if !ok {
		return false
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return false
	}
	out := 0
	var errno syscall.Errno
	_ = raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlSIOCOUTQ, uintptr(unsafe.Pointer(&out)))
	})
	if errno != 0 {
		return false
	}
	return out > sendQueueHighWater
}

func (c *client) popCtrl() ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case raw, ok := <-c.ctrl:
		return raw, ok
	default:
		return nil, false
	}
}

// writeFrame 写一帧；慢写（>1s）判定降级，写超时/失败时下发 degraded + 4408 关闭帧。
func (c *client) writeFrame(kind int, raw []byte) bool {
	start := time.Now()
	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := c.conn.WriteMessage(kind, raw)
	if time.Since(start) >= slowWriteAfter {
		c.mu.Lock()
		first := c.markDegradedLocked("queue_overflow")
		c.mu.Unlock()
		if first {
			c.pushDegraded("queue_overflow")
		}
	}
	if err != nil {
		c.shutdown(closeInternal, "write_timeout")
		return false
	}
	return true
}

// shutdown 尽力下发 degraded 与关闭帧（契约 6.4/6.5），随后关闭连接。
func (c *client) shutdown(code int, reason string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	enq, drop := c.posEnqueued, c.posDropped
	c.mu.Unlock()
	rate := 0.0
	if enq > 0 {
		rate = float64(drop) / float64(enq)
	}
	slog.Warn("ws 关闭连接", "connectionId", c.connID, "code", code, "reason", reason,
		"positionsEnqueued", enq, "positionsDropped", drop, "positionDropRate", rate)
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if raw, err := json.Marshal(map[string]any{"type": "degraded", "mode": "polling", "pollIntervalMs": 3000, "reason": "ws_unavailable"}); err == nil {
		// 慢消费者恢复读取后应能收到 degraded + 关闭帧，因此给控制帧留出排空窗口（6s）。
		_ = c.conn.SetWriteDeadline(time.Now().Add(6 * time.Second))
		_ = c.conn.WriteMessage(websocket.TextMessage, raw)
	}
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(6*time.Second))
	_ = c.conn.Close()
}

// CloseWithCode 主动以契约关闭码结束连接（鉴权失败等，api-contract 6.5）。
func (c *client) CloseWithCode(code int, reason string) {
	c.shutdown(code, reason)
}

func (c *client) sendJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	select {
	case c.send <- raw:
		c.mu.Unlock()
	default:
		// 发送队列满 → 降级为轮询，并保证 degraded 走控制通道。
		first := c.markDegradedLocked("queue_overflow")
		c.mu.Unlock()
		if first {
			c.pushDegraded("queue_overflow")
		}
	}
}

func (c *client) sendMessage(v any) { c.sendJSON(v) }
