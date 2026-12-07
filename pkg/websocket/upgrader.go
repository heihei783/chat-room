package websocket

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var Upgrader = websocket.Upgrader{
	ReadBufferSize:   1024,
	WriteBufferSize:  1024,
	CheckOrigin:      BuildOriginChecker(nil),
	HandshakeTimeout: 10 * time.Second,
}

// BuildOriginChecker 构建 WebSocket Origin 校验函数：
// - 若配置了 allowedOrigins，仅允许白名单内的 Origin（支持 "*" 通配）
// - 若未配置白名单，仅允许无 Origin（非浏览器客户端）或与请求 Host 同源的 Origin
func BuildOriginChecker(allowedOrigins []string) func(*http.Request) bool {
	normalized := make(map[string]struct{}, len(allowedOrigins))
	allowAll := false
	for _, o := range allowedOrigins {
		trimmed := strings.TrimRight(strings.TrimSpace(o), "/")
		if trimmed == "*" {
			allowAll = true
			break
		}
		if trimmed != "" {
			normalized[strings.ToLower(trimmed)] = struct{}{}
		}
	}

	return func(r *http.Request) bool {
		if allowAll {
			return true
		}
		origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
		if origin == "" {
			return true
		}
		if len(normalized) > 0 {
			_, ok := normalized[strings.ToLower(origin)]
			return ok
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return strings.EqualFold(u.Host, r.Host)
	}
}

// Configure 根据配置设置WebSocket连接参数（由main在启动时调用）
// 同时将ping/pong周期与消息大小上限同步到读写泵，使config.yaml中的websocket段真正生效
func Configure(readBuffer, writeBuffer int, handshakeTimeout, pingPeriodCfg, pongWaitCfg time.Duration, maxMessageSizeCfg int64, checkOrigin func(*http.Request) bool) {
	Upgrader.ReadBufferSize = readBuffer
	Upgrader.WriteBufferSize = writeBuffer
	Upgrader.HandshakeTimeout = handshakeTimeout
	if checkOrigin != nil {
		Upgrader.CheckOrigin = checkOrigin
	}

	// 仅当配置值合法（>0）时覆盖默认值
	if pingPeriodCfg > 0 {
		pingPeriod = pingPeriodCfg
	}
	if pongWaitCfg > 0 {
		pongWait = pongWaitCfg
	}
	if maxMessageSizeCfg > 0 {
		maxMessageSize = maxMessageSizeCfg
	}
}
