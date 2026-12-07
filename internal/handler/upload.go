package handler

import (
	"chat-app/internal/service"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// allowedExts 允许上传的文件扩展名白名单（头像与消息附件常用类型）
var allowedExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true, ".svg": true, // 图片
	".mp4": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true, // 视频
	".mp3": true, ".wav": true, ".aac": true, ".m4a": true, ".ogg": true, ".flac": true, // 音频
	".pdf": true, ".txt": true, ".md": true, ".csv": true, ".json": true, ".log": true, ".epub": true, // 文档
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, // Office
	".odt": true, ".ods": true, ".odp": true, // LibreOffice
	".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true, // 压缩包
}

// forceDownloadExts 允许保存但不允许浏览器内联渲染的扩展名：
// html/xhtml 若以 text/html 内联返回会在同源下执行脚本，因此静态访问时强制以附件下载。
var forceDownloadExts = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true,
}

// imageExts 可判定为图片消息的扩展名集合（上传响应中返回 kind 字段供前端选择渲染方式）
var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".bmp": true, ".svg": true,
}

// UploadHandler 文件上传HTTP处理器：接收文件并保存到本地，返回可访问的URL
type UploadHandler struct {
	dir            string                 // 文件存储目录
	urlPrefix      string                 // 静态访问URL前缀
	maxSize        int64                  // 单文件大小上限（字节）
	messageService service.MessageService // 附件下载时校验消息访问权限
}

// NewUploadHandler 创建文件上传处理器
func NewUploadHandler(dir, urlPrefix string, maxSize int64, messageService service.MessageService) *UploadHandler {
	return &UploadHandler{dir: dir, urlPrefix: urlPrefix, maxSize: maxSize, messageService: messageService}
}

// Upload 处理文件上传请求：POST /api/upload（需JWT认证）
// 表单字段：file（必填）；返回文件的访问URL与原始文件名/大小，可用于头像、图片/文件消息
func (h *UploadHandler) Upload(c *gin.Context) {
	// 1. 读取上传文件（限制内存占用，超过的部分落临时文件）
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "请提供要上传的文件（字段名：file）",
		})
		return
	}

	// 2. 校验文件大小（超过上限直接拒绝）
	if file.Size > h.maxSize {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": fmt.Sprintf("文件大小超过限制（最大%dMB）", h.maxSize/1024/1024),
		})
		return
	}

	// 3. 校验文件扩展名（白名单，防止上传可执行等危险类型）
	ext := strings.ToLower(filepath.Ext(file.Filename))
	if !allowedExts[ext] {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "不支持的文件类型",
		})
		return
	}

	// 4. 按日期生成存储子目录（如 uploads/2026/10/15/），避免单目录文件过多
	dateDir := time.Now().Format("2006/01/02")
	saveDir := filepath.Join(h.dir, dateDir)
	if err := os.MkdirAll(saveDir, 0755); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "创建存储目录失败",
		})
		return
	}

	// 5. 生成唯一文件名（时间戳+随机数，不使用原始文件名，避免路径注入与重名覆盖）
	fileName := fmt.Sprintf("%d_%d%s", time.Now().UnixNano(), rand.Intn(100000), ext)
	savePath := filepath.Join(saveDir, fileName)

	// 6. 保存文件到磁盘
	if err := c.SaveUploadedFile(file, savePath); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "文件保存失败",
		})
		return
	}

	// 7. 返回文件访问URL与元信息（相对路径，前端拼接服务器地址即可访问）
	url := fmt.Sprintf("%s/%s/%s", strings.TrimSuffix(h.urlPrefix, "/"), dateDir, fileName)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "上传成功",
		"data": gin.H{
			"url":  url,
			"name": file.Filename, // 原始文件名：随消息落库，接收方下载时还原
			"size": file.Size,
			"kind": assetKind(ext), // image/file：前端据此选择图片预览或文件卡片
		},
	})
}

// ServeStatic 静态托管上传目录：GET /uploads/*filepath
// 在 http.FileServer 之前附加安全响应头：
//   - X-Content-Type-Options: nosniff 禁止浏览器嗅探类型
//   - 危险类型（svg/html/xml 等）强制 Content-Disposition: attachment，避免同源脚本执行
func (h *UploadHandler) ServeStatic(c *gin.Context) {
	name := path.Base(c.Param("filepath"))
	ext := strings.ToLower(path.Ext(name))

	c.Header("X-Content-Type-Options", "nosniff")
	if forceDownloadExts[ext] {
		c.Header("Content-Type", "application/octet-stream")
		c.Header("Content-Disposition", contentDispositionAttachment(name))
	}
	// SVG 可能内嵌脚本：作为 <img> 引用时不会执行，但用户直接打开该 URL 会。
	// 这里保留内联（头像等图片需要直接展示），并用 CSP 封死该文档内的脚本执行。
	if ext == ".svg" {
		c.Header("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'")
	}

	fs := http.StripPrefix(strings.TrimSuffix(h.urlPrefix, "/"), http.FileServer(http.Dir(h.dir)))
	fs.ServeHTTP(c.Writer, c.Request)
}

// DownloadMessageFile 按消息ID下载附件：GET /api/messages/:id/download（需JWT认证）
// 与静态访问的区别：
//  1. 必须携带 JWT，且只有发送者/私聊接收者/房间成员可以下载（不能按ID枚举他人文件）
//  2. 响应头使用原始文件名（Content-Disposition: attachment），保存下来即是聊天里看到的文件名
func (h *UploadHandler) DownloadMessageFile(c *gin.Context) {
	userID := c.GetUint("user_id")

	messageID, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || messageID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "消息ID无效"})
		return
	}

	msg, err := h.messageService.GetDownloadableMessage(uint(messageID), userID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrMessageNotFound):
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "消息不存在"})
		case errors.Is(err, service.ErrForbiddenAccess):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "无权下载该文件"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "服务器内部错误"})
		}
		return
	}

	if msg.Type != "file" && msg.Type != "image" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "该消息不含附件"})
		return
	}

	// 由消息的 content 反推磁盘路径：
	// content 既可能是相对路径（/uploads/2026/01/02/xxx.ext），也可能是历史数据里的绝对地址
	// （http://host:8080/uploads/...），统一解析出 path 部分后再剥离 URL 前缀
	relURL := strings.TrimSpace(msg.Content)
	if u, err := url.Parse(relURL); err == nil && u.Scheme != "" {
		relURL = u.Path
	}
	prefix := strings.TrimSuffix(h.urlPrefix, "/")
	if !strings.HasPrefix(relURL, prefix+"/") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "该附件不在本站存储中"})
		return
	}
	rel := strings.TrimPrefix(relURL, prefix+"/")

	fullPath := filepath.Join(h.dir, filepath.FromSlash(rel))
	// 二次校验：解析后的真实路径必须仍在存储目录内（防 ../ 路径穿越）
	if !isInsideDir(h.dir, fullPath) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "非法的附件路径"})
		return
	}

	if info, err := os.Stat(fullPath); err != nil || info.IsDir() {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "附件不存在或已被删除"})
		return
	}

	// 原始文件名（历史消息可能为空，回退为磁盘文件名）
	name := strings.TrimSpace(msg.FileName)
	if name == "" {
		name = filepath.Base(fullPath)
	}

	// 强制以附件下载，并在响应头还原原始文件名（中文名走 RFC 5987，见 contentDispositionAttachment）
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", contentDispositionAttachment(name))
	c.File(fullPath)
}

// contentDispositionAttachment 构造下载响应头，保证中文/空格文件名在各浏览器都能正确还原。
// 同时给出两个参数：
//   - filename="..."：纯 ASCII 兜底（非 ASCII 字符替换为 _），老客户端使用
//   - filename*=UTF-8''...：RFC 5987 百分号编码，现代浏览器优先使用，空格编码为 %20（不能用 +，
//     否则浏览器会把 + 当字面字符，下载名变成「冒烟测试+报告.txt」）
func contentDispositionAttachment(name string) string {
	var ascii strings.Builder
	for _, r := range name {
		if r < 128 && r != '"' && r != '\\' && r != '\r' && r != '\n' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteRune('_')
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "download"
	}
	return fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", fallback, rfc5987Escape(name))
}

// rfc5987Escape 按 RFC 5987 对属性值做百分号编码（空格 → %20）
func rfc5987Escape(s string) string {
	const safe = "!#$&+-.^_`|~"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte(safe, c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// assetKind 根据扩展名归类：图片走预览气泡，其余走文件卡片
func assetKind(ext string) string {
	if imageExts[ext] {
		return "image"
	}
	return "file"
}

// isInsideDir 判断 target 是否位于 base 目录内（含符号链接解析后的真实路径）
func isInsideDir(base, target string) bool {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	// 目录可能尚不存在时 Rel 仍可用；存在符号链接时再比较一次真实路径
	if resolved, err := filepath.EvalSymlinks(targetAbs); err == nil {
		targetAbs = resolved
	}
	if resolved, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseAbs = resolved
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
