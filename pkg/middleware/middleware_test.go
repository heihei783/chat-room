package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRequestIDAndRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestID(), SlogRecovery())
	r.GET("/ok", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.GET("/panic", func(c *gin.Context) {
		panic("unexpected boom")
	})

	// 1. 自动生成 X-Request-ID
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if w1.Code != http.StatusOK || w1.Header().Get("X-Request-ID") == "" {
		t.Fatalf("expected 200 and generated X-Request-ID, got code=%d rid=%q", w1.Code, w1.Header().Get("X-Request-ID"))
	}

	// 2. 透传客户端 X-Request-ID
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/ok", nil)
	req2.Header.Set("X-Request-ID", "trace-123")
	r.ServeHTTP(w2, req2)
	if w2.Header().Get("X-Request-ID") != "trace-123" {
		t.Fatalf("expected echoed X-Request-ID trace-123, got %q", w2.Header().Get("X-Request-ID"))
	}

	// 3. Recovery 捕获 panic 返回 500 JSON
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if w3.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on panic, got %d", w3.Code)
	}
}

func TestRateLimitFailOpenWhenRedisNil(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RateLimit(nil, "test", 5, time.Minute, nil))
	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected fail-open 200 when redis is nil, got %d", w.Code)
	}
}
