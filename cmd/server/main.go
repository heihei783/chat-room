package main

import (
	"chat-app/internal/handler"
	"chat-app/internal/repository"
	"chat-app/internal/service"
	"chat-app/pkg/auth"
	"chat-app/pkg/config"
	"chat-app/pkg/email"
	"chat-app/pkg/metrics"
	"chat-app/pkg/middleware"
	"chat-app/pkg/websocket"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

func main() {
	// 1. 加载配置（支持 config.yaml + 环境变量覆盖）
	cfg, err := config.LoadConfig("./config")
	if err != nil {
		slog.Error("加载配置失败", "err", err)
		os.Exit(1)
	}

	// 初始化结构化 JSON 日志
	middleware.InitLogger(cfg.Server.Mode)

	// 创建可响应 SIGINT / SIGTERM 的根上下文，用于统一控制优雅关机
	rootCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	// 解析 JWT 令牌有效期，配置无效时默认 24 小时
	tokenTTL, err := time.ParseDuration(cfg.JWT.Expire)
	if err != nil || tokenTTL <= 0 {
		tokenTTL = 24 * time.Hour
	}

	// 初始化 JWT（密钥来自配置或环境变量 JWT_SECRET）
	auth.InitJWT(cfg.JWT.Secret)

	// 初始化数据库
	dsn := repository.BuildDSN(cfg.Database)
	db, err := repository.InitDB(dsn)
	if err != nil {
		slog.Error("初始化数据库失败", "err", err)
		os.Exit(1)
	}

	// 初始化 Redis 客户端（用于在线状态缓存、验证码、分布式限流与 Pub/Sub）
	redisClient := redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%s:%s", cfg.Redis.Host, cfg.Redis.Port),
		Password: cfg.Redis.Password,
		DB:       cfg.Redis.DB,
	})

	// 配置 WebSocket（握手超时、心跳周期、消息大小上限、Origin 白名单均取自配置）
	websocket.Configure(
		cfg.WebSocket.ReadBufferSize,
		cfg.WebSocket.WriteBufferSize,
		cfg.WebSocket.HandshakeTimeout,
		cfg.WebSocket.PingPeriod,
		cfg.WebSocket.PongWait,
		cfg.WebSocket.MaxMessageSize,
		websocket.BuildOriginChecker(cfg.WebSocket.AllowedOrigins),
	)

	// 创建 WebSocket Hub 并启动（支持跨实例 Redis Pub/Sub 与 Prometheus 指标）
	hub := websocket.NewHub()
	handler.InitHub(rootCtx, hub)
	metrics.RegisterHubMetrics(hub)
	websocket.StartPubSub(rootCtx, redisClient, hub)

	// 设置 Gin 模式并挂载全局工程化中间件
	gin.SetMode(cfg.Server.Mode)
	r := gin.New()
	r.Use(
		middleware.RequestID(),
		middleware.SlogLogger(),
		middleware.SlogRecovery(),
		metrics.Middleware(),
	)

	// 按业务模块注册路由
	registerCommonRoutes(r, db, redisClient)
	registerAuthRoutes(rootCtx, r, db, redisClient, cfg, tokenTTL)
	roomRepo := registerRoomRoutes(r, db)

	// 注入 WebSocket 房间订阅权限校验：防止未加入房间的用户订阅群聊广播
	hub.CanJoinRoom = func(userID, roomID uint) bool {
		isMember, err := roomRepo.IsMember(roomID, userID)
		return err == nil && isMember
	}

	// 消息模块返回服务实例：附件下载接口需要复用同一消息服务做访问权限校验
	messageService := registerMessageRoutes(r, db, hub, redisClient)
	registerPresenceRoutes(r, db, hub, redisClient)
	registerNotificationRoutes(r, db, hub)
	registerUploadRoutes(r, cfg, messageService)

	// 静态托管前端：所有未匹配 API/WebSocket 的请求回退到 web 目录
	registerWebRoutes(r)

	// 构造 HTTP Server 并启动
	addr := fmt.Sprintf("%s:%s", cfg.Server.Host, cfg.Server.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		slog.Info("聊天服务器启动", "addr", addr, "mode", cfg.Server.Mode)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("HTTP服务器异常退出", "err", err)
			stopSignals()
		}
	}()

	// 等待退出信号并执行优雅关机
	<-rootCtx.Done()
	slog.Info("收到退出信号，开始优雅关机...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("HTTP服务器优雅关闭失败", "err", err)
	}
	hub.Shutdown()

	if err := redisClient.Close(); err != nil {
		slog.Warn("关闭Redis连接失败", "err", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		if err := sqlDB.Close(); err != nil {
			slog.Warn("关闭数据库连接失败", "err", err)
		}
	}

	slog.Info("服务已安全退出")
}

// registerCommonRoutes 注册全局公共路由：存活/就绪探针、Prometheus 指标与 WebSocket 端点
func registerCommonRoutes(r *gin.Engine, db *gorm.DB, redisClient *redis.Client) {
	// Liveness 存活检查
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":  "ok",
			"message": "服务运行正常",
		})
	})

	// Readiness 就绪检查：真实探测 MySQL 与 Redis 连通性
	r.GET("/health/ready", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()

		dbStatus := "ok"
		redisStatus := "ok"
		ready := true

		if sqlDB, err := db.DB(); err != nil {
			dbStatus = err.Error()
			ready = false
		} else if err := sqlDB.PingContext(ctx); err != nil {
			dbStatus = err.Error()
			ready = false
		}

		if err := redisClient.Ping(ctx).Err(); err != nil {
			redisStatus = err.Error()
			ready = false
		}

		code := http.StatusOK
		statusText := "ready"
		if !ready {
			code = http.StatusServiceUnavailable
			statusText = "not_ready"
		}
		c.JSON(code, gin.H{
			"status": statusText,
			"checks": gin.H{
				"mysql": dbStatus,
				"redis": redisStatus,
			},
		})
	})

	// Prometheus 指标端点
	r.GET("/metrics", metrics.Handler())

	// WebSocket端点（需JWT认证：浏览器客户端以 /ws?token=<jwt> 方式连接）
	r.GET("/ws", auth.AuthMiddleware(), handler.HandleWebSocket)
}

// registerAuthRoutes 注册认证与用户模块路由
func registerAuthRoutes(ctx context.Context, r *gin.Engine, db *gorm.DB, redisClient *redis.Client, cfg *config.Config, tokenTTL time.Duration) {
	emailCodeRepo := repository.NewEmailCodeRepository(redisClient)
	emailSender := email.NewSender(email.Config{
		Host:     cfg.Email.Host,
		Port:     cfg.Email.Port,
		Username: cfg.Email.Username,
		Password: cfg.Email.Password,
		From:     cfg.Email.From,
		SSL:      cfg.Email.SSL,
	})
	emailService := service.NewEmailService(emailCodeRepo, emailSender)
	emailHandler := handler.NewEmailHandler(emailService)

	userRepo := repository.NewUserRepository(db)
	userService := service.NewUserService(userRepo, emailService, tokenTTL)
	userHandler := handler.NewUserHandler(userService)

	// 定时清理过期会话（每小时一次），随根上下文退出
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = userRepo.DeleteExpiredSessions()
			}
		}
	}()

	emailRateLimit := middleware.RateLimit(redisClient, "email_code", 5, time.Minute, nil)
	loginRateLimit := middleware.RateLimit(redisClient, "login", 20, time.Minute, nil)

	// 认证路由（无需登录即可访问）
	authGroup := r.Group("/api/auth")
	{
		authGroup.POST("/email-code", emailRateLimit, emailHandler.SendEmailCode)
		authGroup.POST("/register", userHandler.Register)
		authGroup.POST("/login", loginRateLimit, userHandler.Login)
		authGroup.POST("/password/reset-code", emailRateLimit, emailHandler.SendResetCode)
		authGroup.POST("/password/reset", userHandler.ResetPassword)
	}

	// 用户路由（需要JWT认证）
	userGroup := r.Group("/api/user")
	userGroup.Use(auth.AuthMiddleware())
	{
		userGroup.GET("/profile", userHandler.GetProfile)
		userGroup.PUT("/profile", userHandler.UpdateProfile)
	}
}

// registerRoomRoutes 注册聊天室模块路由并暴露 RoomRepository 供 WS 订阅鉴权复用
func registerRoomRoutes(r *gin.Engine, db *gorm.DB) repository.RoomRepository {
	roomRepo := repository.NewRoomRepository(db)
	roomService := service.NewRoomService(roomRepo)
	roomHandler := handler.NewRoomHandler(roomService)

	roomGroup := r.Group("/api/rooms")
	roomGroup.Use(auth.AuthMiddleware())
	{
		roomGroup.POST("", roomHandler.CreateRoom)
		roomGroup.GET("", roomHandler.GetUserRooms)
		roomGroup.GET("/:id", roomHandler.GetRoom)
		roomGroup.POST("/:id/join", roomHandler.JoinRoom)
		roomGroup.POST("/:id/leave", roomHandler.LeaveRoom)
		roomGroup.GET("/:id/members", roomHandler.GetMembers)
	}
	return roomRepo
}

// registerMessageRoutes 注册消息模块路由
func registerMessageRoutes(r *gin.Engine, db *gorm.DB, hub *websocket.Hub, redisClient *redis.Client) service.MessageService {
	messageRepo := repository.NewMessageRepository(db)
	roomRepo := repository.NewRoomRepository(db)
	messageService := service.NewMessageService(messageRepo, hub, roomRepo)
	messageHandler := handler.NewMessageHandler(messageService)

	msgRateLimit := middleware.RateLimit(redisClient, "send_msg", 60, time.Minute, func(c *gin.Context) string {
		if uid := c.GetUint("user_id"); uid > 0 {
			return strconv.FormatUint(uint64(uid), 10)
		}
		return c.ClientIP()
	})

	messageGroup := r.Group("/api/messages")
	messageGroup.Use(auth.AuthMiddleware())
	{
		messageGroup.POST("", msgRateLimit, messageHandler.SendMessage)
		messageGroup.GET("", messageHandler.GetMessages)
		messageGroup.GET("/unread-count", messageHandler.GetUnreadCount)
		messageGroup.POST("/:id/read", messageHandler.MarkAsRead)
	}

	return messageService
}

// registerPresenceRoutes 注册在线状态模块路由
func registerPresenceRoutes(r *gin.Engine, db *gorm.DB, hub *websocket.Hub, redisClient *redis.Client) {
	userRepo := repository.NewUserRepository(db)
	presenceService := service.NewPresenceService(userRepo, redisClient, hub)
	presenceHandler := handler.NewPresenceHandler(presenceService)

	handler.InitPresenceService(presenceService)
	hub.OnUserDisconnect = func(userID uint) {
		_ = presenceService.SetOffline(userID)
	}
	hub.OnUserHeartbeat = func(userID uint) {
		_ = presenceService.RefreshOnline(userID)
	}

	presenceGroup := r.Group("/api/users")
	presenceGroup.Use(auth.AuthMiddleware())
	{
		presenceGroup.GET("/online", presenceHandler.GetOnlineUsers)
		presenceGroup.GET("/:id/presence", presenceHandler.GetPresence)
	}
}

// registerNotificationRoutes 注册通知模块路由
func registerNotificationRoutes(r *gin.Engine, db *gorm.DB, hub *websocket.Hub) {
	notificationRepo := repository.NewNotificationRepository(db)
	messageRepo := repository.NewMessageRepository(db)
	notificationService := service.NewNotificationService(notificationRepo, messageRepo, hub)
	notificationHandler := handler.NewNotificationHandler(notificationService)

	handler.InitNotificationService(notificationService)

	notificationGroup := r.Group("/api/notifications")
	notificationGroup.Use(auth.AuthMiddleware())
	{
		notificationGroup.GET("", notificationHandler.GetNotifications)
		notificationGroup.POST("/:id/read", notificationHandler.MarkAsRead)
	}
}

// registerUploadRoutes 注册文件上传模块路由
func registerUploadRoutes(r *gin.Engine, cfg *config.Config, messageService service.MessageService) {
	uploadHandler := handler.NewUploadHandler(cfg.Upload.Dir, cfg.Upload.URLPrefix, cfg.Upload.MaxSize, messageService)

	staticPath := strings.TrimSuffix(cfg.Upload.URLPrefix, "/") + "/*filepath"
	r.GET(staticPath, uploadHandler.ServeStatic)
	r.HEAD(staticPath, uploadHandler.ServeStatic)

	uploadGroup := r.Group("/api")
	uploadGroup.Use(auth.AuthMiddleware())
	{
		uploadGroup.POST("/upload", uploadHandler.Upload)
		uploadGroup.GET("/messages/:id/download", uploadHandler.DownloadMessageFile)
	}
}

// registerWebRoutes 托管前端静态资源
func registerWebRoutes(r *gin.Engine) {
	webFS := http.FileServer(http.Dir("./web"))

	r.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path

		if p == "/api" || strings.HasPrefix(p, "/api/") || p == "/ws" {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "接口不存在"})
			return
		}

		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Status(http.StatusMethodNotAllowed)
			return
		}

		webFS.ServeHTTP(c.Writer, c.Request)
	})
}
