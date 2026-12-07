package websocket

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// 连接保活与消息限制参数（由 Configure 从配置文件中读取，缺省使用以下默认值）
var (
	// pingPeriod 心跳Ping发送周期，应小于pongWait
	pingPeriod = 54 * time.Second
	// pongWait 等待Pong响应的最大时间，超过则判定连接失效
	pongWait = 60 * time.Second
	// maxMessageSize 单条消息最大字节数，防止超大消息占用内存
	maxMessageSize = int64(4096)
)

// Client WebSocket客户端
type Client struct {
	ID     string
	UserID uint
	Conn   *websocket.Conn
	Send   chan []byte
	Hub    *Hub
	mu     sync.Mutex
	closed bool
	// Rooms 该客户端已加入的房间集合（房间ID → 是否存在），用于群聊消息定向推送
	Rooms map[uint]bool
}

// Hub 管理所有客户端连接
type Hub struct {
	Clients    map[*Client]bool
	Broadcast  chan []byte
	Register   chan *Client
	Unregister chan *Client
	mu         sync.RWMutex

	// OnUserDisconnect 用户最后一个连接断开时的回调（由业务层注入，如标记用户离线）
	// 仅在用户所有连接都断开时触发一次，避免多开场景下误标离线
	OnUserDisconnect func(userID uint)

	// OnUserHeartbeat 用户心跳（Pong / ping）触发的回调，用于续期在线状态TTL
	OnUserHeartbeat func(userID uint)

	// CanJoinRoom 校验用户是否有权订阅指定房间（由业务层注入 roomRepo.IsMember）
	CanJoinRoom func(userID, roomID uint) bool

	// OnSlowClient 慢客户端被主动剔除时的观测回调（用于指标统计）
	OnSlowClient func()

	// PublishMessage 可选的跨实例消息发布钩子（接入 Redis Pub/Sub 时设置）
	PublishMessage func(payload []byte) error

	stopOnce sync.Once
	stopCh   chan struct{}

	activeConns atomic.Int64
}

func NewHub() *Hub {
	return &Hub{
		Clients:    make(map[*Client]bool),
		Broadcast:  make(chan []byte, 256),
		Register:   make(chan *Client, 64),
		Unregister: make(chan *Client, 64),
		stopCh:     make(chan struct{}),
	}
}

// Run 启动 Hub 事件循环，直到传入的 ctx 取消或调用 Shutdown
func (h *Hub) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			h.closeAllClients()
			return
		case <-h.stopCh:
			h.closeAllClients()
			return
		case client := <-h.Register:
			h.mu.Lock()
			h.Clients[client] = true
			h.activeConns.Store(int64(len(h.Clients)))
			h.mu.Unlock()

		case client := <-h.Unregister:
			h.mu.Lock()
			h.unregister(client)
			h.mu.Unlock()

		case message := <-h.Broadcast:
			h.broadcastLocalBytes(message)
		}
	}
}

// Shutdown 主动停止 Hub 并关闭所有连接（用于优雅关机）
func (h *Hub) Shutdown() {
	h.stopOnce.Do(func() {
		close(h.stopCh)
	})
}

// OnlineConnectionCount 返回当前本机活跃的 WebSocket 连接数
func (h *Hub) OnlineConnectionCount() int64 {
	return h.activeConns.Load()
}

func (h *Hub) closeAllClients() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for client := range h.Clients {
		delete(h.Clients, client)
		client.closeSend()
		if client.Conn != nil {
			_ = client.Conn.Close()
		}
	}
	h.activeConns.Store(0)
}

// unregister 从Hub移除客户端并安全关闭其发送通道（调用方必须已持有写锁）
// 若该用户不再有任何在线连接，触发 OnUserDisconnect 回调（异步执行，避免阻塞Hub协程）
func (h *Hub) unregister(client *Client) {
	if _, ok := h.Clients[client]; ok {
		delete(h.Clients, client)
		h.activeConns.Store(int64(len(h.Clients)))
		client.closeSend()
		if h.OnUserDisconnect != nil && !h.hasConnection(client.UserID) {
			go h.OnUserDisconnect(client.UserID)
		}
	}
}

// hasConnection 判断指定用户是否还有其他在线连接（调用方必须已持有锁）
func (h *Hub) hasConnection(userID uint) bool {
	for client := range h.Clients {
		if client.UserID == userID {
			return true
		}
	}
	return false
}

// closeSend 标记客户端已关闭并关闭 Send 通道（幂等，防止重复 close 或并发 send panic）
func (c *Client) closeSend() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.closed = true
		close(c.Send)
	}
}

// safeSend 线程安全地向客户端发送队列写入数据；若已关闭或队列满则返回 false
func (c *Client) safeSend(msg []byte) (sent bool, alreadyClosed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false, true
	}
	select {
	case c.Send <- msg:
		return true, false
	default:
		return false, false
	}
}

func (h *Hub) enqueueUnregister(clients []*Client) {
	if len(clients) == 0 {
		return
	}
	if h.OnSlowClient != nil {
		for range clients {
			h.OnSlowClient()
		}
	}
	go func() {
		for _, client := range clients {
			select {
			case h.Unregister <- client:
			case <-h.stopCh:
				return
			}
		}
	}()
}

// ReadPump 从WebSocket连接读取消息
func (c *Client) ReadPump() {
	defer func() {
		select {
		case c.Hub.Unregister <- c:
		case <-c.Hub.stopCh:
		}
		_ = c.Conn.Close()
	}()

	// 限制单条消息大小，防止超大消息耗尽内存
	c.Conn.SetReadLimit(maxMessageSize)
	_ = c.Conn.SetReadDeadline(time.Now().Add(pongWait))
	c.Conn.SetPongHandler(func(string) error {
		_ = c.Conn.SetReadDeadline(time.Now().Add(pongWait))
		if c.Hub.OnUserHeartbeat != nil {
			go c.Hub.OnUserHeartbeat(c.UserID)
		}
		return nil
	})

	for {
		_, message, err := c.Conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				slog.Warn("WebSocket读取异常断开", "user_id", c.UserID, "client_id", c.ID, "err", err)
			}
			break
		}

		// 处理接收到的消息
		c.handleMessage(message)
	}
}

// WritePump 向WebSocket连接写入消息
func (c *Client) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.Conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.Send:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.Conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			w, err := c.Conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			_, _ = w.Write(message)

			// 批量发送队列中的消息
			n := len(c.Send)
			for i := 0; i < n; i++ {
				_, _ = w.Write([]byte{'\n'})
				_, _ = w.Write(<-c.Send)
			}

			if err := w.Close(); err != nil {
				return
			}

		case <-ticker.C:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

func (c *Client) handleMessage(message []byte) {
	var msg Message
	if err := json.Unmarshal(message, &msg); err != nil {
		slog.Warn("解析WebSocket消息失败", "user_id", c.UserID, "err", err)
		return
	}

	// 处理不同类型的消息
	switch msg.Type {
	case "ping":
		if c.Hub.OnUserHeartbeat != nil {
			go c.Hub.OnUserHeartbeat(c.UserID)
		}
		c.sendPong()
	case "join":
		// 加入房间：必须携带 room_id 且校验房间成员身份，防止越权订阅
		if msg.RoomID == nil {
			return
		}
		if c.Hub.CanJoinRoom != nil && !c.Hub.CanJoinRoom(c.UserID, *msg.RoomID) {
			slog.Warn("拒绝未加入房间的WebSocket订阅", "user_id", c.UserID, "room_id", *msg.RoomID)
			c.sendError("无权订阅该房间消息")
			return
		}
		c.JoinRoom(*msg.RoomID)
	case "leave":
		// 离开房间：消息需携带room_id
		if msg.RoomID != nil {
			c.LeaveRoom(*msg.RoomID)
		}
	default:
		slog.Debug("忽略未知WebSocket消息类型", "user_id", c.UserID, "type", msg.Type)
	}
}

func (c *Client) sendPong() {
	pong := NewMessage("pong", c.UserID, "")
	message, err := json.Marshal(pong)
	if err != nil {
		slog.Error("编码pong消息失败", "err", err)
		return
	}
	c.safeSend(message)
}

func (c *Client) sendError(errText string) {
	errMsg := NewMessage("error", c.UserID, errText)
	message, err := json.Marshal(errMsg)
	if err != nil {
		return
	}
	c.safeSend(message)
}

// JoinRoom 将客户端加入指定房间（首次加入时惰性初始化房间集合）
func (c *Client) JoinRoom(roomID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Rooms == nil {
		c.Rooms = make(map[uint]bool)
	}
	c.Rooms[roomID] = true
}

// LeaveRoom 将客户端移出指定房间
func (c *Client) LeaveRoom(roomID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.Rooms, roomID)
}

// InRoom 判断客户端是否在指定房间中
func (c *Client) InRoom(roomID uint) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Rooms[roomID]
}

// SendToUser 向指定用户的所有在线连接发送一条JSON消息（优先走跨实例发布，未配置则本地推送）
func (h *Hub) SendToUser(userID uint, data interface{}) {
	message, err := json.Marshal(data)
	if err != nil {
		slog.Error("编码私聊消息失败", "err", err)
		return
	}
	if h.PublishMessage != nil {
		if env, err := marshalEnvelope("user", userID, 0, message); err == nil {
			if err := h.PublishMessage(env); err == nil {
				return
			}
		}
	}
	h.SendToUserLocal(userID, message)
}

// SendToUserLocal 仅向本机内存中指定用户的在线连接发送原始字节消息
func (h *Hub) SendToUserLocal(userID uint, message []byte) {
	h.mu.RLock()
	var slow []*Client
	for client := range h.Clients {
		if client.UserID != userID {
			continue
		}
		if sent, closed := client.safeSend(message); !sent && !closed {
			slow = append(slow, client)
		}
	}
	h.mu.RUnlock()

	h.enqueueUnregister(slow)
}

// BroadcastToRoom 向指定房间内的所有在线客户端广播一条JSON消息（优先走跨实例发布，未配置则本地推送）
func (h *Hub) BroadcastToRoom(roomID uint, data interface{}) {
	message, err := json.Marshal(data)
	if err != nil {
		slog.Error("编码群聊消息失败", "err", err)
		return
	}
	if h.PublishMessage != nil {
		if env, err := marshalEnvelope("room", 0, roomID, message); err == nil {
			if err := h.PublishMessage(env); err == nil {
				return
			}
		}
	}
	h.BroadcastToRoomLocal(roomID, message)
}

// BroadcastToRoomLocal 仅向本机内存中指定房间的在线客户端发送原始字节消息
func (h *Hub) BroadcastToRoomLocal(roomID uint, message []byte) {
	h.mu.RLock()
	var slow []*Client
	for client := range h.Clients {
		if !client.InRoom(roomID) {
			continue
		}
		if sent, closed := client.safeSend(message); !sent && !closed {
			slow = append(slow, client)
		}
	}
	h.mu.RUnlock()

	h.enqueueUnregister(slow)
}

// BroadcastAll 全量广播（优先走跨实例发布，未配置则本地推送）
func (h *Hub) BroadcastAll(message []byte) {
	if h.PublishMessage != nil {
		if env, err := marshalEnvelope("all", 0, 0, message); err == nil {
			if err := h.PublishMessage(env); err == nil {
				return
			}
		}
	}
	select {
	case h.Broadcast <- message:
	default:
	}
}

func (h *Hub) broadcastLocalBytes(message []byte) {
	h.mu.RLock()
	var slow []*Client
	for client := range h.Clients {
		if sent, closed := client.safeSend(message); !sent && !closed {
			slow = append(slow, client)
		}
	}
	h.mu.RUnlock()

	h.enqueueUnregister(slow)
}

// PubSubEnvelope 用于跨实例 Redis Pub/Sub 路由的信封结构
type PubSubEnvelope struct {
	Target  string          `json:"target"` // "user" | "room" | "all"
	UserID  uint            `json:"user_id,omitempty"`
	RoomID  uint            `json:"room_id,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

func marshalEnvelope(target string, userID, roomID uint, payload []byte) ([]byte, error) {
	return json.Marshal(PubSubEnvelope{
		Target:  target,
		UserID:  userID,
		RoomID:  roomID,
		Payload: payload,
	})
}

// DispatchEnvelope 处理来自跨实例总线的消息信封并投递到本机连接
func (h *Hub) DispatchEnvelope(raw []byte) {
	var env PubSubEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		slog.Warn("解析PubSub信封失败", "err", err)
		return
	}
	switch env.Target {
	case "user":
		h.SendToUserLocal(env.UserID, env.Payload)
	case "room":
		h.BroadcastToRoomLocal(env.RoomID, env.Payload)
	case "all":
		h.broadcastLocalBytes(env.Payload)
	}
}

// IsUserOnline 判断指定用户是否至少有一个在线连接（用于在线状态实时判断）
func (h *Hub) IsUserOnline(userID uint) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for client := range h.Clients {
		if client.UserID == userID {
			return true
		}
	}
	return false
}

// OnlineUserIDs 返回当前所有在线连接的去重用户ID列表（用于获取在线用户集合）
func (h *Hub) OnlineUserIDs() []uint {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := make(map[uint]bool)
	ids := make([]uint, 0, len(h.Clients))
	for client := range h.Clients {
		if !seen[client.UserID] {
			seen[client.UserID] = true
			ids = append(ids, client.UserID)
		}
	}
	return ids
}
