package main

import (
	"chat-app/pkg/auth"
	"flag"
	"fmt"
	"log"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// 轻量 WebSocket 并发压测工具：
// 用法示例：
//   go run ./cmd/bench -addr=127.0.0.1:8080 -secret=your_jwt_secret -clients=200 -duration=15s
func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "服务地址 (host:port)")
	secret := flag.String("secret", "", "JWT 签名密钥（与服务端 config.yaml 一致）")
	clients := flag.Int("clients", 100, "并发 WebSocket 连接数")
	duration := flag.Duration("duration", 10*time.Second, "保活压测持续时间")
	pingInterval := flag.Duration("ping", 3*time.Second, "客户端发送 ping 的间隔")
	flag.Parse()

	if *secret == "" {
		log.Fatal("请通过 -secret 传入与服务端一致的 JWT 密钥")
	}
	auth.InitJWT(*secret)

	var connected atomic.Int64
	var failed atomic.Int64
	var pingsSent atomic.Int64
	var pongsRecv atomic.Int64
	var totalRTTNs atomic.Int64

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	start := time.Now()
	for i := 1; i <= *clients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			token, err := auth.GenerateToken(uint(10000+idx), fmt.Sprintf("bench_%d", idx), "user", time.Hour)
			if err != nil {
				failed.Add(1)
				return
			}

			u := url.URL{Scheme: "ws", Host: *addr, Path: "/ws", RawQuery: "token=" + token}
			conn, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
			if err != nil {
				failed.Add(1)
				return
			}
			defer conn.Close()
			connected.Add(1)

			var lastPingNs atomic.Int64
			done := make(chan struct{})

			go func() {
				defer close(done)
				for {
					if _, _, err := conn.ReadMessage(); err != nil {
						return
					}
					if sentAt := lastPingNs.Load(); sentAt > 0 {
						pongsRecv.Add(1)
						totalRTTNs.Add(time.Now().UnixNano() - sentAt)
					}
				}
			}()

			ticker := time.NewTicker(*pingInterval)
			defer ticker.Stop()

			for {
				select {
				case <-stopCh:
					_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bench done"))
					return
				case <-done:
					return
				case <-ticker.C:
					lastPingNs.Store(time.Now().UnixNano())
					if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
						return
					}
					pingsSent.Add(1)
				}
			}
		}(i)

		// 轻微错峰建连，避免本地测试瞬间打满半连接队列
		if i%20 == 0 {
			time.Sleep(20 * time.Millisecond)
		}
	}

	time.Sleep(*duration)
	close(stopCh)
	wg.Wait()

	elapsed := time.Since(start)
	recv := pongsRecv.Load()
	avgRTTMs := 0.0
	if recv > 0 {
		avgRTTMs = float64(totalRTTNs.Load()) / float64(recv) / 1e6
	}

	fmt.Printf("=== WebSocket 压测汇总 ===\n")
	fmt.Printf("总耗时:         %v\n", elapsed.Round(time.Millisecond))
	fmt.Printf("目标连接数:     %d\n", *clients)
	fmt.Printf("成功建连数:     %d\n", connected.Load())
	fmt.Printf("建连失败数:     %d\n", failed.Load())
	fmt.Printf("发送 Ping 数:   %d\n", pingsSent.Load())
	fmt.Printf("收到 Pong 数:   %d\n", recv)
	fmt.Printf("平均 Ping RTT:  %.2f ms\n", avgRTTMs)
}
