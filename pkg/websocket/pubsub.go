package websocket

import (
	"context"
	"log/slog"

	"github.com/go-redis/redis/v8"
)

const defaultPubSubChannel = "chat:ws:broadcast"

// StartPubSub 启动基于 Redis Pub/Sub 的跨实例消息总线：
// 1. 将 hub.PublishMessage 绑定为向 Redis 频道发布消息；
// 2. 后台协程订阅该频道，收到信封后交由 hub.DispatchEnvelope 投递至本机连接；
// 3. 若 Redis 不可用，仅记录告警并退化为单机内存广播，保证单节点仍可正常启动。
func StartPubSub(ctx context.Context, rdb *redis.Client, hub *Hub) {
	if rdb == nil || hub == nil {
		return
	}

	if err := rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("Redis Pub/Sub 初始化探测失败，退化为单机广播模式", "err", err)
		return
	}

	hub.PublishMessage = func(payload []byte) error {
		return rdb.Publish(context.Background(), defaultPubSubChannel, payload).Err()
	}

	pubsub := rdb.Subscribe(ctx, defaultPubSubChannel)
	if _, err := pubsub.Receive(ctx); err != nil {
		slog.Warn("订阅 Redis Pub/Sub 频道失败，退化为单机广播模式", "channel", defaultPubSubChannel, "err", err)
		hub.PublishMessage = nil
		_ = pubsub.Close()
		return
	}

	go func() {
		defer func() {
			_ = pubsub.Close()
		}()
		ch := pubsub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				hub.DispatchEnvelope([]byte(msg.Payload))
			}
		}
	}()

	slog.Info("Redis Pub/Sub 跨实例消息总线已启动", "channel", defaultPubSubChannel)
}
