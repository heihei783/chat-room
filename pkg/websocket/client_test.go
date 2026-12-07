package websocket

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHubMultiClientDisconnectCallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := NewHub()
	var disconnectCalls atomic.Int32
	hub.OnUserDisconnect = func(userID uint) {
		if userID == 10 {
			disconnectCalls.Add(1)
		}
	}
	go hub.Run(ctx)

	c1 := &Client{ID: "c1", UserID: 10, Send: make(chan []byte, 4), Hub: hub}
	c2 := &Client{ID: "c2", UserID: 10, Send: make(chan []byte, 4), Hub: hub}

	hub.Register <- c1
	hub.Register <- c2

	// 等待注册完成
	deadline := time.Now().Add(time.Second)
	for hub.OnlineConnectionCount() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := hub.OnlineConnectionCount(); got != 2 {
		t.Fatalf("expected 2 active connections, got %d", got)
	}

	// 断开第一个连接时用户仍在线，不应触发 OnUserDisconnect
	hub.Unregister <- c1
	time.Sleep(50 * time.Millisecond)
	if disconnectCalls.Load() != 0 {
		t.Fatalf("expected 0 disconnect callbacks while second client is online, got %d", disconnectCalls.Load())
	}

	// 断开最后一个连接后应触发一次 OnUserDisconnect
	hub.Unregister <- c2
	deadline = time.Now().Add(time.Second)
	for disconnectCalls.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if disconnectCalls.Load() != 1 {
		t.Fatalf("expected 1 disconnect callback, got %d", disconnectCalls.Load())
	}
}

func TestHubSlowClientEvictionAndRoomBroadcast(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := NewHub()
	var slowCount atomic.Int32
	hub.OnSlowClient = func() {
		slowCount.Add(1)
	}
	go hub.Run(ctx)

	normalClient := &Client{ID: "normal", UserID: 1, Send: make(chan []byte, 8), Hub: hub}
	normalClient.JoinRoom(99)

	// 缓冲区容量为 1 且提前塞满，模拟慢客户端
	slowClient := &Client{ID: "slow", UserID: 2, Send: make(chan []byte, 1), Hub: hub}
	slowClient.JoinRoom(99)
	slowClient.Send <- []byte("backlog")

	otherRoomClient := &Client{ID: "other", UserID: 3, Send: make(chan []byte, 8), Hub: hub}
	otherRoomClient.JoinRoom(100)

	hub.Register <- normalClient
	hub.Register <- slowClient
	hub.Register <- otherRoomClient

	deadline := time.Now().Add(time.Second)
	for hub.OnlineConnectionCount() != 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	hub.BroadcastToRoom(99, map[string]string{"content": "hello"})

	select {
	case msg := <-normalClient.Send:
		if len(msg) == 0 {
			t.Fatal("expected non-empty message")
		}
	case <-time.After(time.Second):
		t.Fatal("normalClient did not receive room broadcast")
	}

	select {
	case msg := <-otherRoomClient.Send:
		t.Fatalf("otherRoomClient should not receive room 99 message, got %s", string(msg))
	case <-time.After(30 * time.Millisecond):
	}

	// 慢客户端应被剔除且指标回调被触发
	deadline = time.Now().Add(time.Second)
	for hub.OnlineConnectionCount() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if slowCount.Load() != 1 {
		t.Fatalf("expected 1 slow client eviction, got %d", slowCount.Load())
	}

	// 已关闭客户端再次 safeSend 不应 panic
	sent, closed := slowClient.safeSend([]byte("after-close"))
	if sent || !closed {
		t.Fatalf("expected (false, true) on closed client, got (%v, %v)", sent, closed)
	}
}

func TestClientJoinRoomAuthorization(t *testing.T) {
	hub := NewHub()
	hub.CanJoinRoom = func(userID, roomID uint) bool {
		return userID == 1 && roomID == 10
	}

	client := &Client{ID: "c1", UserID: 1, Send: make(chan []byte, 4), Hub: hub}

	// 未加入的房间 20 应被拒绝并收到 error 帧
	denyPayload, _ := json.Marshal(map[string]any{"type": "join", "room_id": 20})
	client.handleMessage(denyPayload)
	if client.InRoom(20) {
		t.Fatal("client should not join unauthorized room 20")
	}
	select {
	case raw := <-client.Send:
		var m Message
		if err := json.Unmarshal(raw, &m); err != nil || m.Type != "error" {
			t.Fatalf("expected error frame, got %s", string(raw))
		}
	default:
		t.Fatal("expected error message sent to unauthorized client")
	}

	// 有权限的房间 10 应允许加入
	allowPayload, _ := json.Marshal(map[string]any{"type": "join", "room_id": 10})
	client.handleMessage(allowPayload)
	if !client.InRoom(10) {
		t.Fatal("client should join authorized room 10")
	}
}

func TestBuildOriginChecker(t *testing.T) {
	sameOrigin := BuildOriginChecker(nil)
	reqSame := httptest.NewRequest("GET", "http://chat.example.com/ws", nil)
	reqSame.Host = "chat.example.com"
	reqSame.Header.Set("Origin", "https://chat.example.com")
	if !sameOrigin(reqSame) {
		t.Fatal("expected same-host origin to be allowed")
	}

	reqCross := httptest.NewRequest("GET", "http://chat.example.com/ws", nil)
	reqCross.Host = "chat.example.com"
	reqCross.Header.Set("Origin", "https://evil.com")
	if sameOrigin(reqCross) {
		t.Fatal("expected cross-origin to be rejected when whitelist is empty")
	}

	whitelist := BuildOriginChecker([]string{"https://app.example.com/"})
	reqListed := httptest.NewRequest("GET", "http://api.example.com/ws", nil)
	reqListed.Header.Set("Origin", "https://app.example.com")
	if !whitelist(reqListed) {
		t.Fatal("expected whitelisted origin to be allowed")
	}
}
