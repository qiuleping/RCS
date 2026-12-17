package mqtt

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// TestClientConnectPublishSubscribe 以进程内最小 Broker 验证连接、订阅与 QoS1 发布链路。
func TestClientConnectPublishSubscribe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	received := make(chan string, 1)
	subscribed := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		typ, _, _, err := readPacket(conn)
		if err != nil || typ != packetConnect {
			return
		}
		_ = writeTestPacket(conn, packetConnack, 0, []byte{0, 0})
		for {
			typ, _, body, err := readPacket(conn)
			if err != nil {
				return
			}
			switch typ {
			case packetSubscribe:
				tl := int(body[2])<<8 | int(body[3])
				topic := string(body[4 : 4+tl])
				_ = writeTestPacket(conn, packetSuback, 0, []byte{body[0], body[1], 0x01})
				subscribed <- topic
				pub := appendString(nil, "test/state")
				pub = append(pub, []byte(`{"ok":true}`)...)
				_ = writeTestPacket(conn, packetPublish, 0, pub)
			case packetPublish:
				received <- string(body)
			case packetPingreq:
				_ = writeTestPacket(conn, packetPingresp, 0, nil)
			}
		}
	}()

	msg := make(chan string, 1)
	connected := make(chan struct{}, 1)
	c := New(Options{URL: "mqtt://" + ln.Addr().String(), ClientID: "test-client",
		OnConnect: func() { connected <- struct{}{} },
		OnMessage: func(topic string, payload []byte) { msg <- topic + "|" + string(payload) }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	if err := c.Subscribe("test/#", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected:
	case <-time.After(3 * time.Second):
		t.Fatal("连接超时")
	}
	select {
	case got := <-subscribed:
		if got != "test/#" {
			t.Fatalf("订阅主题异常: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 SUBSCRIBE")
	}
	select {
	case got := <-msg:
		if got != `test/state|{"ok":true}` {
			t.Fatalf("消息内容异常: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到下行消息")
	}
	if err := c.Publish("test/order", []byte("hello"), 1); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		if !strings.Contains(got, "test/order") || !strings.HasSuffix(got, "hello") {
			t.Fatalf("上行报文异常: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 PUBLISH")
	}
	if !c.Connected() {
		t.Fatal("连接状态应为 true")
	}
}

func writeTestPacket(conn net.Conn, typ, flags byte, payload []byte) error {
	header := []byte{typ<<4 | flags}
	header = appendRemaining(header, len(payload))
	if _, err := conn.Write(header); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := conn.Write(payload)
		return err
	}
	return nil
}

func TestRemainingLengthRoundTrip(t *testing.T) {
	for _, n := range []int{0, 127, 128, 16383, 16384, 2097151} {
		raw := appendRemaining(nil, n)
		got, err := readRemaining(newByteReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if got != n {
			t.Fatalf("remaining length 往返失败: want %d got %d", n, got)
		}
	}
}

type byteReader struct {
	b []byte
	i int
}

func newByteReader(b []byte) *byteReader { return &byteReader{b: b} }

func (r *byteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}
