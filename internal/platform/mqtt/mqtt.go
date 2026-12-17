// Package mqtt 提供最小可用的 MQTT 3.1.1 客户端（QoS 0/1），用于 VDA5050 车辆接入。
// 仅实现接入所需的 CONNECT/SUBSCRIBE/PUBLISH/PING，避免为单一通道引入额外第三方依赖。
package mqtt

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	packetConnect     = 1
	packetConnack     = 2
	packetPublish     = 3
	packetPuback      = 4
	packetSubscribe   = 8
	packetSuback      = 9
	packetPingreq     = 12
	packetPingresp    = 13
	packetDisconnect  = 14
	protocolName      = "MQTT"
	protocolLevel     = 4
	defaultKeepAlive  = 30 * time.Second
	connectTimeout    = 10 * time.Second
	maxRemainingBytes = 8 << 20
)

// Options 客户端配置。
type Options struct {
	URL      string // mqtt://host:1883 / mqtts://host:8883，支持 user:pass@host
	ClientID string
	Username string
	Password string
	// KeepAlive 为 0 时使用 30s。
	KeepAlive time.Duration
	// TLSInsecure 仅用于自签名证书的联调环境。
	TLSInsecure bool
	Logger      *slog.Logger
	// OnConnect 在连接建立并完成订阅后回调（重连也会触发），用于补订阅与续传。
	OnConnect func()
	// OnDisconnect 连接断开时回调。
	OnDisconnect func(error)
	// OnMessage 收到订阅消息时回调，topic 不含通配符占位。
	OnMessage func(topic string, payload []byte)
}

// Client 是并发安全的最小 MQTT 客户端，Run 内部自动重连。
type Client struct {
	opts Options
	log  *slog.Logger

	mu       sync.Mutex
	conn     net.Conn
	writer   *bufio.Writer
	writeMu  sync.Mutex
	subs     map[string]byte
	pid      uint16
	ready    chan struct{}
	closed   bool
	closeCh  chan struct{}
	msgQueue chan message
}

type message struct {
	topic   string
	payload []byte
}

// New 创建客户端。
func New(opts Options) *Client {
	if opts.KeepAlive <= 0 {
		opts.KeepAlive = defaultKeepAlive
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{opts: opts, log: logger, subs: map[string]byte{}, ready: make(chan struct{}),
		closeCh: make(chan struct{}), msgQueue: make(chan message, 4096)}
}

// Run 建立连接并阻塞处理消息，断线后按 1s→30s 退避重连，直到 ctx 取消或 Close。
func (c *Client) Run(ctx context.Context) error {
	backoff := time.Second
	handlersStarted := false
	if !handlersStarted {
		handlersStarted = true
		for i := 0; i < 4; i++ {
			go c.dispatch()
		}
	}
	for {
		select {
		case <-ctx.Done():
			c.Close()
			return ctx.Err()
		case <-c.closeCh:
			return nil
		default:
		}
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return nil
		}
		err := c.connectAndServe(ctx)
		if ctx.Err() != nil || err == nil {
			return ctx.Err()
		}
		c.log.Warn("MQTT 连接中断，准备重连", "err", err, "backoff", backoff.String())
		if c.opts.OnDisconnect != nil {
			c.opts.OnDisconnect(err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.closeCh:
			return nil
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (c *Client) dispatch() {
	for {
		select {
		case <-c.closeCh:
			return
		case m := <-c.msgQueue:
			if c.opts.OnMessage != nil {
				c.opts.OnMessage(m.topic, m.payload)
			}
		}
	}
}

func (c *Client) connectAndServe(ctx context.Context) error {
	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	keepAlive := c.opts.KeepAlive
	// CONNECT
	if err := c.writePacket(conn, packetConnect, 0, c.connectPayload()); err != nil {
		_ = conn.Close()
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(connectTimeout))
	typ, _, body, err := readPacket(conn)
	if err != nil {
		_ = conn.Close()
		return err
	}
	if typ != packetConnack || len(body) < 2 || body[1] != 0 {
		_ = conn.Close()
		return fmt.Errorf("MQTT CONNACK 失败: type=%d body=%v", typ, body)
	}
	_ = conn.SetReadDeadline(time.Time{})

	c.mu.Lock()
	c.conn = conn
	c.writer = bufio.NewWriter(conn)
	subs := make(map[string]byte, len(c.subs))
	for t, q := range c.subs {
		subs[t] = q
	}
	c.mu.Unlock()

	for topic, qos := range subs {
		if err := c.subscribeOn(conn, topic, qos); err != nil {
			_ = conn.Close()
			return err
		}
	}
	c.log.Info("MQTT 已连接", "url", maskURL(c.opts.URL), "clientId", c.opts.ClientID, "subscriptions", len(subs))
	if c.opts.OnConnect != nil {
		c.opts.OnConnect()
	}
	select {
	case <-c.ready:
	default:
		close(c.ready)
	}

	// keepalive
	stopPing := make(chan struct{})
	go func() {
		t := time.NewTicker(keepAlive / 2)
		defer t.Stop()
		for {
			select {
			case <-stopPing:
				return
			case <-t.C:
				if err := c.writePacket(conn, packetPingreq, 0, nil); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	defer close(stopPing)

	for {
		typ, flags, body, err := readPacket(conn)
		if err != nil {
			_ = conn.Close()
			c.mu.Lock()
			if c.conn == conn {
				c.conn = nil
			}
			c.mu.Unlock()
			return err
		}
		switch typ {
		case packetPublish:
			qos := (flags >> 1) & 0x03
			topic, payload, pid, perr := parsePublish(body, qos)
			if perr != nil {
				continue
			}
			if qos == 1 {
				ack := []byte{byte(pid >> 8), byte(pid)}
				_ = c.writePacket(conn, packetPuback, 0, ack)
			}
			select {
			case c.msgQueue <- message{topic: topic, payload: payload}:
			default:
				c.log.Warn("MQTT 消息队列已满，丢弃消息", "topic", topic)
			}
		case packetPuback, packetSuback, packetPingresp:
			// 无状态机依赖，收到即忽略
		}
	}
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	u, err := url.Parse(c.opts.URL)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Host
	if !strings.Contains(host, ":") {
		switch scheme {
		case "mqtts", "ssl", "tls":
			host += ":8883"
		default:
			host += ":1883"
		}
	}
	if scheme == "mqtts" || scheme == "ssl" || scheme == "tls" {
		d := &tls.Dialer{Config: &tls.Config{ServerName: u.Hostname(), InsecureSkipVerify: c.opts.TLSInsecure}, NetDialer: &net.Dialer{Timeout: 10 * time.Second}}
		return d.DialContext(ctx, "tcp", host)
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	return d.DialContext(ctx, "tcp", host)
}

func (c *Client) connectPayload() []byte {
	var b []byte
	b = appendString(b, protocolName)
	b = append(b, protocolLevel)
	flags := byte(0x02) // clean session
	username, password := c.opts.Username, c.opts.Password
	if u, err := url.Parse(c.opts.URL); err == nil && u.User != nil {
		if username == "" {
			username = u.User.Username()
		}
		if password == "" {
			password, _ = u.User.Password()
		}
	}
	if username != "" {
		flags |= 0x80
	}
	if password != "" {
		flags |= 0x40
	}
	b = append(b, flags)
	keep := uint16(c.opts.KeepAlive / time.Second)
	b = binary.BigEndian.AppendUint16(b, keep)
	b = appendString(b, c.opts.ClientID)
	if username != "" {
		b = appendString(b, username)
	}
	if password != "" {
		b = appendString(b, password)
	}
	return b
}

// Subscribe 订阅主题（QoS 0/1），断线重连后自动恢复。
func (c *Client) Subscribe(topic string, qos byte) error {
	if qos > 1 {
		qos = 1
	}
	c.mu.Lock()
	c.subs[topic] = qos
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return nil // 连接建立后统一补订阅
	}
	return c.subscribeOn(conn, topic, qos)
}

func (c *Client) subscribeOn(conn net.Conn, topic string, qos byte) error {
	c.mu.Lock()
	c.pid++
	pid := c.pid
	c.mu.Unlock()
	var b []byte
	b = binary.BigEndian.AppendUint16(b, pid)
	b = appendString(b, topic)
	b = append(b, qos)
	return c.writePacket(conn, packetSubscribe, 0x02, b)
}

// Publish 发布消息，qos 仅支持 0/1。
func (c *Client) Publish(topic string, payload []byte, qos byte) error {
	c.mu.Lock()
	conn := c.conn
	c.pid++
	pid := c.pid
	c.mu.Unlock()
	if conn == nil {
		return errors.New("MQTT 未连接")
	}
	var b []byte
	b = appendString(b, topic)
	if qos > 0 {
		b = binary.BigEndian.AppendUint16(b, pid)
	}
	b = append(b, payload...)
	flags := byte(0)
	if qos > 0 {
		flags = 0x02
	}
	return c.writePacket(conn, packetPublish, flags, b)
}

// Connected 返回当前是否已连接。
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// Close 关闭客户端。
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	conn := c.conn
	c.conn = nil
	close(c.closeCh)
	c.mu.Unlock()
	if conn != nil {
		_ = c.writePacket(conn, packetDisconnect, 0, nil)
		_ = conn.Close()
	}
}

func (c *Client) writePacket(conn net.Conn, typ, flags byte, payload []byte) error {
	header := []byte{typ<<4 | flags}
	header = appendRemaining(header, len(payload))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := conn.Write(header); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readPacket(r io.Reader) (typ, flags byte, body []byte, err error) {
	var first [1]byte
	if _, err = io.ReadFull(r, first[:]); err != nil {
		return
	}
	typ = first[0] >> 4
	flags = first[0] & 0x0F
	length, err := readRemaining(r)
	if err != nil {
		return
	}
	if length > maxRemainingBytes {
		err = fmt.Errorf("MQTT 报文过大: %d", length)
		return
	}
	body = make([]byte, length)
	_, err = io.ReadFull(r, body)
	return
}

func readRemaining(r io.Reader) (int, error) {
	mult := 1
	value := 0
	for i := 0; i < 4; i++ {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, err
		}
		value += int(b[0]&0x7F) * mult
		if b[0]&0x80 == 0 {
			return value, nil
		}
		mult *= 128
	}
	return 0, errors.New("MQTT remaining length 非法")
}

func appendRemaining(b []byte, n int) []byte {
	for {
		d := byte(n % 128)
		n /= 128
		if n > 0 {
			d |= 0x80
		}
		b = append(b, d)
		if n == 0 {
			return b
		}
	}
}

func appendString(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

func parsePublish(body []byte, qos byte) (topic string, payload []byte, pid uint16, err error) {
	if len(body) < 2 {
		return "", nil, 0, errors.New("PUBLISH 报文过短")
	}
	tl := int(binary.BigEndian.Uint16(body[:2]))
	if len(body) < 2+tl {
		return "", nil, 0, errors.New("PUBLISH 主题非法")
	}
	topic = string(body[2 : 2+tl])
	rest := body[2+tl:]
	if qos > 0 {
		if len(rest) < 2 {
			return "", nil, 0, errors.New("PUBLISH packet id 缺失")
		}
		pid = binary.BigEndian.Uint16(rest[:2])
		rest = rest[2:]
	}
	return topic, rest, pid, nil
}

func maskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Scheme + "://" + u.Host
}
