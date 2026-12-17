package realtime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func startTestClient(t *testing.T, mapID string, topics ...string) (*client, *websocket.Conn, func()) {
	t.Helper()
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	ready := make(chan *client, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		c := &client{conn: conn, topics: map[string]bool{}, mapID: mapID,
			send: make(chan []byte, 16), ctrl: make(chan []byte, ctrlQueue), wake: make(chan struct{}, 1), connID: "test"}
		for _, tp := range topics {
			c.topics[tp] = true
		}
		ready <- c
		c.writeLoop()
	}))
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("连接测试 WS 失败: %v", err)
	}
	c := <-ready
	return c, conn, func() {
		_ = conn.Close()
		srv.Close()
	}
}

// readUntil 读取批次直到命中 topic，返回耗时与是否收到 degraded。
func readUntil(t *testing.T, conn *websocket.Conn, topic string, timeout time.Duration) (time.Duration, bool) {
	t.Helper()
	start := time.Now()
	for time.Since(start) < timeout {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return time.Since(start), false
		}
		var msg struct {
			Type   string  `json:"type"`
			Events []Event `json:"events"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.Type == "degraded" {
			return time.Since(start), true
		}
		for _, ev := range msg.Events {
			if ev.Topic == topic {
				return time.Since(start), false
			}
		}
	}
	return time.Since(start), false
}

// TestSingleSparseEventDeliveredPromptly 覆盖 P2-01：单条告警必须在合并窗口内送达，不得滞留。
func TestSingleSparseEventDeliveredPromptly(t *testing.T) {
	c, conn, cleanup := startTestClient(t, "m1", "alarm")
	defer cleanup()
	h := NewHub()
	h.Add(c)
	h.Broadcast(Event{EventID: "e1", Topic: "alarm", MapID: "m1", Data: map[string]any{"alarmId": "a1"}})
	cost, _ := readUntil(t, conn, "alarm", 800*time.Millisecond)
	if cost >= 800*time.Millisecond {
		t.Fatalf("单条告警未在 800ms 内送达（%v）", cost)
	}
	t.Logf("单条告警送达耗时 %v（合并窗口 50ms）", cost)
}

// TestSparseEventNotStrandedByCtrl 覆盖 P2-01 的“控制帧路径消费唤醒后不 flush”回归。
func TestSparseEventNotStrandedByCtrl(t *testing.T) {
	c, conn, cleanup := startTestClient(t, "m1", "alarm")
	defer cleanup()
	h := NewHub()
	h.Add(c)
	c.pushDegraded("queue_overflow")
	h.Broadcast(Event{EventID: "e1", Topic: "alarm", MapID: "m1", Data: map[string]any{"alarmId": "a1"}})
	cost, sawDegraded := readUntil(t, conn, "alarm", time.Second)
	if cost >= time.Second {
		t.Fatalf("控制帧之后告警事件仍滞留（%v）", cost)
	}
	if !sawDegraded {
		t.Log("未观察到 degraded 帧（可能先收到 batch），不影响结论")
	}
}

// TestHealthyClientNoFalseDegraded 覆盖 P2-02：健康客户端高频位置推送不得误报 degraded、不得丢弃位置。
func TestHealthyClientNoFalseDegraded(t *testing.T) {
	c, conn, cleanup := startTestClient(t, "m1", "vehicle.position")
	defer cleanup()
	h := NewHub()
	h.Add(c)
	stop := make(chan struct{})
	var sawDegraded atomic.Bool
	var delivered atomic.Int64
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Type   string  `json:"type"`
				Events []Event `json:"events"`
			}
			if json.Unmarshal(raw, &msg) != nil {
				continue
			}
			if msg.Type == "degraded" {
				sawDegraded.Store(true)
				continue
			}
			delivered.Add(int64(len(msg.Events)))
		}
	}()
	// 500 车 × 2Hz 的等价突发：约 1s 内 1000 条位置事件。
	begin := time.Now()
	for round := 0; round < 2; round++ {
		for i := 0; i < 500; i++ {
			h.Broadcast(Event{EventID: "p", Topic: "vehicle.position", MapID: "m1",
				Data: map[string]any{"vehicleId": string(rune('A'+i%26)) + string(rune('a'+i/26)), "x": 1.0, "y": 2.0, "floorId": float64(1)}})
		}
		time.Sleep(350 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	<-readerDone
	c.mu.Lock()
	enq, drop := c.posEnqueued, c.posDropped
	c.mu.Unlock()
	elapsed := time.Since(begin)
	t.Logf("1000 事件/%v：交付 %d 条，丢 %d/%d（%.2f%%），degraded=%v，投递速率≈%.0f ev/s",
		elapsed.Round(time.Millisecond), delivered.Load(), drop, enq, float64(drop)*100/float64(max(enq, 1)),
		sawDegraded.Load(), float64(delivered.Load())/elapsed.Seconds())
	if sawDegraded.Load() {
		t.Fatal("健康客户端收到 degraded 误报")
	}
	if drop > 0 {
		t.Fatalf("健康客户端出现位置丢弃: enqueued=%d dropped=%d", enq, drop)
	}
}
