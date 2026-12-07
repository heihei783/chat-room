package metrics

import (
	"chat-app/pkg/websocket"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	httpRequestsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "chat_http_requests_total",
			Help: "Total number of HTTP requests processed.",
		},
		[]string{"method", "path", "status"},
	)

	httpRequestDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "chat_http_request_duration_seconds",
			Help:    "HTTP request latency distributions in seconds.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"method", "path"},
	)

	wsSlowClientsTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "chat_ws_slow_clients_total",
			Help: "Total number of slow WebSocket clients disconnected.",
		},
	)
)

// RegisterHubMetrics 注册绑定到 WebSocket Hub 的实时观测指标
func RegisterHubMetrics(hub *websocket.Hub) {
	if hub == nil {
		return
	}
	hub.OnSlowClient = func() {
		wsSlowClientsTotal.Inc()
	}

	_ = prometheus.Register(prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Name: "chat_ws_connections_active",
			Help: "Current number of active WebSocket connections on this instance.",
		},
		func() float64 {
			return float64(hub.OnlineConnectionCount())
		},
	))
}

// Middleware 统计 HTTP 请求总数与响应耗时（使用路由模板避免高基数爆炸）
func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		if path == "" {
			path = "unmatched"
		}
		if path == "/metrics" {
			c.Next()
			return
		}

		start := time.Now()
		c.Next()

		duration := time.Since(start).Seconds()
		status := strconv.Itoa(c.Writer.Status())
		httpRequestsTotal.WithLabelValues(c.Request.Method, path, status).Inc()
		httpRequestDuration.WithLabelValues(c.Request.Method, path).Observe(duration)
	}
}

// Handler 返回 Prometheus /metrics 暴露端点
func Handler() gin.HandlerFunc {
	h := promhttp.Handler()
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		h.ServeHTTP(c.Writer, c.Request)
	}
}
