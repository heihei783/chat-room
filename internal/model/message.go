package model

import (
	"time"
)

// Message 消息模型
type Message struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Content   string    `gorm:"type:text;not null" json:"content"` // 文本消息为正文；图片/文件消息为附件的相对URL
	Type      string    `gorm:"default:text;size:20" json:"type"`   // text, image, file
	Status    string    `gorm:"default:sent;size:20" json:"status"` // sent, delivered, read
	CreatedAt time.Time `json:"created_at"`

	// 附件元信息（type=image/file 时有效，由上传接口回传后随消息落库）
	FileName string `gorm:"size:255" json:"file_name,omitempty"` // 上传时的原始文件名（下载时还原给接收方）
	FileSize int64  `gorm:"default:0" json:"file_size,omitempty"` // 文件字节数（前端展示可读大小）

	// 外键
	SenderID   uint  `gorm:"not null;index" json:"sender_id"`
	ReceiverID *uint `gorm:"index" json:"receiver_id,omitempty"` // 私聊接收者
	RoomID     *uint `gorm:"index" json:"room_id,omitempty"`     // 群聊房间

	// 关联
	Sender   User  `gorm:"foreignKey:SenderID" json:"sender,omitempty"`
	Receiver *User `gorm:"foreignKey:ReceiverID" json:"receiver,omitempty"`
	Room     *Room `gorm:"foreignKey:RoomID" json:"room,omitempty"`
}

func (Message) TableName() string {
	return "messages"
}
