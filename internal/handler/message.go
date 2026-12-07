package handler

import (
	"chat-app/internal/model"
	"chat-app/internal/service"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

type MessageRequest struct {
	ReceiverID *uint  `json:"receiver_id"`
	RoomID     *uint  `json:"room_id"`
	Content    string `json:"content" binding:"required"` // 文本正文；图片/文件消息填上传接口返回的 URL
	Type       string `json:"type" binding:"required,oneof=text image file"`

	// 附件元信息：type=image/file 时由前端把上传接口返回的 name/size 一并带回，随消息落库，
	// 这样接收方拿到历史消息也能看到原始文件名与大小（content 里只有随机文件名）
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
}

type MessageHandler struct {
	messageService service.MessageService
}

func NewMessageHandler(messageService service.MessageService) *MessageHandler {
	return &MessageHandler{messageService: messageService}
}

func (h *MessageHandler) SendMessage(c *gin.Context) {
	userID := c.GetUint("user_id")

	var req MessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "请求参数无效",
		})
		return
	}

	// 图片/文件消息的 content 必须是上传接口返回的资源地址（相对路径或 http(s) URL），
	// 拒绝 javascript:、data: 等协议，避免渲染时被当作可执行链接
	if req.Type == "image" || req.Type == "file" {
		if !isSafeAssetURL(req.Content) {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "附件地址无效，请通过 /api/upload 上传后再发送",
			})
			return
		}
		// 前端未回传文件名时兜底，保证接收方展示与下载有名字
		if strings.TrimSpace(req.FileName) == "" {
			req.FileName = path.Base(req.Content)
		}
	}

	message := &model.Message{
		SenderID:   userID,
		ReceiverID: req.ReceiverID,
		RoomID:     req.RoomID,
		Content:    req.Content,
		Type:       req.Type,
		Status:     "sent",
		FileName:   req.FileName,
		FileSize:   req.FileSize,
	}

	if err := h.messageService.SendMessage(message); err != nil {
		h.handleMessageError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "消息发送成功",
		"data":    message,
	})
}

func (h *MessageHandler) GetMessages(c *gin.Context) {
	userID := c.GetUint("user_id")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))

	var targetID *uint
	var roomID *uint

	if targetIDStr := c.Query("target_id"); targetIDStr != "" {
		if id, err := strconv.ParseUint(targetIDStr, 10, 32); err == nil {
			targetID = new(uint)
			*targetID = uint(id)
		}
	}

	if roomIDStr := c.Query("room_id"); roomIDStr != "" {
		if id, err := strconv.ParseUint(roomIDStr, 10, 32); err == nil {
			roomID = new(uint)
			*roomID = uint(id)
		}
	}

	messages, total, err := h.messageService.GetMessages(userID, targetID, roomID, page, pageSize)
	if err != nil {
		h.handleMessageError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items":     messages,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
}

func (h *MessageHandler) GetUnreadCount(c *gin.Context) {
	userID := c.GetUint("user_id")

	count, err := h.messageService.GetUnreadCount(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "获取未读消息数量失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"unread_count": count,
		},
	})
}

func (h *MessageHandler) MarkAsRead(c *gin.Context) {
	messageID, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || messageID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "消息ID无效",
		})
		return
	}

	userID := c.GetUint("user_id")
	if err := h.messageService.MarkAsRead(uint(messageID), userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "标记消息已读失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "消息已标记为已读",
	})
}

// handleMessageError 将消息服务层错误映射为对应HTTP状态码并返回统一格式的错误响应
func (h *MessageHandler) handleMessageError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrNotMember):
		// 群聊消息的成员权限校验失败：非房间成员禁止发送/查询
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "不是房间成员，无权操作"})
	default:
		// 未知错误统一返回500，避免泄露内部细节
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "服务器内部错误"})
	}
}

// isSafeAssetURL 校验附件地址是否安全：
// 仅允许站内相对路径（形如 /uploads/...）或 http(s) 绝对地址，
// 拒绝 javascript:/data:/vbscript: 等可能在渲染时被当作可执行内容的协议。
func isSafeAssetURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "//") {
		return false
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return true
	}
	return strings.HasPrefix(raw, "/")
}
