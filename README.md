# chat-app — Go 实时即时通信系统

一个基于 **Go (Gin + GORM + Redis + Gorilla WebSocket)** 构建的生产级实时聊天系统，支持私聊 / 群聊、文件/图片收发、邮箱验证码认证、实时在线状态、离线通知推送、分布式限流、跨实例 Pub/Sub 消息总线与 Prometheus 可观测性监控。

## 架构设计

```mermaid
flowchart LR
    Client["Web / WS Client"] -->|HTTP / WS| Nginx["Nginx Reverse Proxy"]
    Nginx -->|/api/* & /ws| App1["chat-app 实例 A"]
    Nginx -->|/api/* & /ws| App2["chat-app 实例 B"]
    App1 <-->|Pub/Sub 跨实例广播 & ZSet 在线状态 & 限流| Redis[(Redis)]
    App2 <-->|Pub/Sub 跨实例广播 & ZSet 在线状态 & 限流| Redis
    App1 -->|GORM 持久化| MySQL[(MySQL)]
    App2 -->|GORM 持久化| MySQL
    Prometheus["Prometheus"] -->|GET /metrics| App1
```

## 核心工程与技术亮点

1. **高并发 WebSocket 连接管理与安全防护**（[pkg/websocket/client.go](pkg/websocket/client.go)、[pkg/websocket/upgrader.go](pkg/websocket/upgrader.go)）
   - 基于 `Hub / Client` 模型管理连接，读写分离（`ReadPump` / `WritePump`）配合 Ping/Pong 心跳保活与批量帧合并写出。
   - **线程安全关闭与慢客户端剔除**：通过 `safeSend` + 幂等 `closeSend` 避免高并发场景下 `send on closed channel` panic；发送队列满时将慢客户端收集后在锁外异步注销，避免死锁或阻塞广播。
   - **订阅鉴权 & Origin 校验**：WebSocket `join` 房间订阅强制校验房间成员身份（`CanJoinRoom`），防止越权窃听；支持按白名单或同源策略校验 `Origin`。
2. **支持多实例水平扩展（Redis Pub/Sub）**（[pkg/websocket/pubsub.go](pkg/websocket/pubsub.go)）
   - 通过 Redis Pub/Sub（`chat:ws:broadcast`）将私聊、群聊、状态变更信封分发至各实例本地 Hub；Redis 不可用时自动退化为单机内存广播。
3. **在线状态（Presence）ZSet + 心跳自动续期**（[internal/service/presence.go](internal/service/presence.go)）
   - 使用 Redis `ZSet`（`presence:online:users`，score 为活跃时间戳）替代 `SCAN` 全库扫键，实现 `O(log N)` 在线用户查询与过期清理；WebSocket 心跳自动续期缓存 TTL。
   - 多端登录场景下仅在用户**最后一个连接断开**时触发离线状态更新与广播。
4. **生产级服务治理与可观测性**（[pkg/middleware/](pkg/middleware/)、[pkg/metrics/metrics.go](pkg/metrics/metrics.go)、[cmd/server/main.go](cmd/server/main.go)）
   - **分布式滑动窗口限流**：基于 Redis Lua 脚本实现原子滑动窗口限流（验证码、登录、发消息），Redis 异常时 Fail-Open 降级放行。
   - **结构化日志与链路追踪**：基于 Go 标准库 `log/slog` 输出 JSON 日志，配合 `X-Request-ID` 中间件与统一 panic `Recovery`。
   - **健康探针与 Prometheus 监控**：提供 `/health`（Liveness）、`/health/ready`（MySQL + Redis 真实探活）及 `/metrics`（暴露 `chat_ws_connections_active`、`chat_ws_slow_clients_total`、`chat_http_requests_total`、`chat_http_request_duration_seconds`）。
   - **优雅关机（Graceful Shutdown）**：捕获 `SIGINT` / `SIGTERM`，5 秒超时安全排空 HTTP 请求、关闭 Hub 连接并释放 DB/Redis 资源。
5. **配置安全与 CI/CD**
   - 敏感配置与代码库剥离，提供 [config/config.example.yaml](config/config.example.yaml) 与环境变量覆盖（`viper.AutomaticEnv` + `_` 映射）。
   - 配置 GitHub Actions（[.github/workflows/ci.yml](.github/workflows/ci.yml)），自动执行 `go vet`、`go test -race` 与 Docker 镜像构建验证。

## 功能特性

- 🔐 邮箱验证码注册 / 登录 / 忘记密码重置（验证码存 Redis，5 次错误自动作废）
- 💬 群聊 + 私聊，文本 / 图片 / 文件消息
- ⚡ WebSocket 实时推送（心跳保活、断线重连、成员鉴权 `join/leave`）
- 🟢 在线状态（Redis ZSet 实时状态 + 心跳续期 + 上线/离线广播）
- 🔔 站内通知（离线消息上线推送、通知已读）
- 📁 安全文件上传与鉴权下载（扩展名白名单、按日期分目录、`nosniff` 防护、原文件名还原）
- 🌐 原生 ES Modules 前端（零依赖，同源部署免跨域）

## 技术栈

| 分类 | 选型 | 作用 |
|---|---|---|
| Web 框架 | [Gin](https://github.com/gin-gonic/gin) | HTTP 路由 / 中间件 / 参数绑定 |
| ORM | [GORM](https://gorm.io) + MySQL | 数据模型与 CRUD |
| 缓存 / 总线 | [go-redis/v8](https://github.com/go-redis/redis) | 验证码、ZSet 在线状态、Lua 限流、Pub/Sub |
| 认证 | [golang-jwt/v5](https://github.com/golang-jwt/jwt) | 登录态签发与校验 |
| 实时通信 | [gorilla/websocket](https://github.com/gorilla/websocket) | WebSocket 协议 |
| 可观测性 | `log/slog` + [Prometheus](https://github.com/prometheus/client_golang) | JSON 结构化日志、指标监控 |
| 配置 | [viper](https://github.com/spf13/viper) | YAML + 环境变量配置 |

## 快速开始

### 前置要求

- Go 1.26+
- MySQL 5.7+（需支持 `utf8mb4`）
- Redis 6+

### 本地启动

```bash
# 1. 复制配置模板并填写 MySQL、Redis、JWT Secret、SMTP 信息
cp config/config.example.yaml config/config.yaml

# 2. 建库（首次启动会自动建表）
mysql -u root -p -e "CREATE DATABASE chat_db CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 3. 启动服务
go run ./cmd/server
```

浏览器访问 <http://localhost:8080> 即可使用（前端由后端同源托管）。也支持通过环境变量覆盖配置，例如 `DATABASE_PASSWORD=xxx JWT_SECRET=xxx go run ./cmd/server`。

## 测试与压测

### 单元测试与竞态检测

```bash
go vet ./...
go test -race -v ./...
```

### WebSocket 并发压测工具

内置压测工具 [cmd/bench/main.go](cmd/bench/main.go)，可模拟多并发客户端长连接建连与 Ping/Pong 心跳压测：

```bash
go run ./cmd/bench -addr=127.0.0.1:8080 -secret=<你的JWT_SECRET> -clients=500 -duration=15s
```

## 目录结构

```
chat-app/
├── cmd/
│   ├── server/main.go          # 入口：依赖装配、中间件、路由、优雅关机
│   └── bench/main.go           # WebSocket 并发连接与 RTT 压测工具
├── config/
│   └── config.example.yaml     # 配置模板（敏感信息通过 config.yaml 或环境变量注入）
├── internal/
│   ├── model/                  # 数据模型（User / Room / Message / Notification / Session）
│   ├── repository/             # 数据访问层（MySQL / Redis）
│   ├── service/                # 业务逻辑层（认证、房间、消息、ZSet 在线状态、通知）
│   └── handler/                # HTTP & WebSocket 接入层
├── pkg/
│   ├── auth/                   # JWT 签发与鉴权中间件
│   ├── config/                 # Viper 配置加载（支持环境变量）
│   ├── email/                  # SMTP 邮件发送
│   ├── metrics/                # Prometheus 指标收集与 /metrics 端点
│   ├── middleware/             # Request-ID、slog 结构化日志、Recovery、Redis 滑动窗口限流
│   ├── upload/                 # 文件上传抽象与安全托管
│   └── websocket/              # Hub/Client 并发模型、Origin 校验、Redis Pub/Sub
├── deploy/nginx.conf           # Nginx 反向代理（含 WS Upgrade 配置）
├── .github/workflows/ci.yml    # GitHub Actions CI（vet / test -race / docker build）
└── web/                        # 原生 ES Modules 前端
```

## 接口文档

### 统一响应格式

```json
{ "success": true, "message": "操作成功", "data": { } }
```

| HTTP 状态码 | 含义 |
|---|---|
| 200 | 成功 |
| 400 | 参数错误 / 验证码错误 / 文件超限 |
| 401 | 未登录或 token 失效 |
| 403 | 不是房间成员，无权操作 |
| 404 | 用户 / 房间 / 消息不存在 |
| 409 | 邮箱已注册 / 已是房间成员 |
| 429 | 请求过于频繁（触发限流） |
| 503 | 就绪探针依赖不可用（`/health/ready`） |

### 公共与监控端点

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/health` | 存活探针（Liveness） |
| GET | `/health/ready` | 就绪探针（探测 MySQL & Redis 连通性） |
| GET | `/metrics` | Prometheus 指标 |
| GET | `/ws?token=<jwt>` | WebSocket 实时通信端点 |

### 认证与用户模块

| 方法 | 路径 | 参数 | 说明 |
|---|---|---|---|
| POST | `/api/auth/email-code` | `email` | 发送注册验证码（限流：5 次/分） |
| POST | `/api/auth/register` | `username, email, password, code` | 邮箱验证码注册 |
| POST | `/api/auth/login` | `email, password` | 登录返回 `{ token, user }`（限流：20 次/分） |
| POST | `/api/auth/password/reset-code` | `email` | 发送密码重置验证码（限流：5 次/分） |
| POST | `/api/auth/password/reset` | `email, code, new_password` | 重置密码 |
| GET | `/api/user/profile` | - | 获取当前用户资料（需 JWT） |
| PUT | `/api/user/profile` | `nickname` / `avatar` | 更新昵称 / 头像（需 JWT） |

### 房间、消息、状态与上传（需 JWT）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST / GET | `/api/rooms` | 创建房间 / 我的房间列表 |
| GET | `/api/rooms/:id` | 房间详情 |
| POST | `/api/rooms/:id/join`、`/leave` | 加入 / 退出房间 |
| GET | `/api/rooms/:id/members` | 房间成员列表 |
| POST / GET | `/api/messages` | 发送消息（限流：60 次/分）/ 分页查询历史 |
| GET | `/api/messages/unread-count` | 未读消息数 |
| POST | `/api/messages/:id/read` | 标记已读 |
| GET | `/api/messages/:id/download` | 鉴权下载附件（还原原始文件名） |
| GET | `/api/users/online`、`/:id/presence` | 在线用户列表 / 单用户状态 |
| GET / POST | `/api/notifications`、`/:id/read` | 通知列表 / 标记已读 |
| POST | `/api/upload` | 上传文件，返回 `{ url, name, size, kind }` |

## 部署

- **Docker Compose**：`docker compose up -d --build`（多阶段构建，配置文件通过卷挂载或环境变量注入，不将凭据打入镜像）
- **Nginx 反代**：参考 [deploy/nginx.conf](deploy/nginx.conf)
