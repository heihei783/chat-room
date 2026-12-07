package service

import (
	"chat-app/internal/model"
	"chat-app/pkg/websocket"
	"context"
	"errors"
	"testing"
)

type mockMessageRepo struct {
	created []*model.Message
	byID    map[uint]*model.Message
}

func (m *mockMessageRepo) Create(msg *model.Message) error {
	if msg.ID == 0 {
		msg.ID = uint(len(m.created) + 1)
	}
	m.created = append(m.created, msg)
	return nil
}

func (m *mockMessageRepo) GetByID(id uint) (*model.Message, error) {
	if msg, ok := m.byID[id]; ok {
		return msg, nil
	}
	return nil, errors.New("not found")
}

func (m *mockMessageRepo) GetMessages(userID uint, targetID *uint, roomID *uint, page, pageSize int) ([]model.Message, int64, error) {
	return nil, 0, nil
}

func (m *mockMessageRepo) MarkAsRead(messageID uint, userID uint) error {
	return nil
}

func (m *mockMessageRepo) GetUnreadCount(userID uint) (int64, error) {
	return 0, nil
}

func (m *mockMessageRepo) GetUnreadMessages(userID uint) ([]model.Message, error) {
	return nil, nil
}

type mockRoomRepo struct {
	members map[uint]map[uint]bool
}

func (m *mockRoomRepo) CreateRoom(room *model.Room) error                  { return nil }
func (m *mockRoomRepo) GetRoomByID(id uint) (*model.Room, error)          { return nil, nil }
func (m *mockRoomRepo) GetRoomsByUser(userID uint) ([]model.Room, error)  { return nil, nil }
func (m *mockRoomRepo) AddMember(member *model.RoomMember) error          { return nil }
func (m *mockRoomRepo) RemoveMember(roomID, userID uint) error            { return nil }
func (m *mockRoomRepo) GetMembers(roomID uint) ([]model.RoomMember, error) { return nil, nil }
func (m *mockRoomRepo) GetMemberCounts(roomIDs []uint) (map[uint]int64, error) {
	return nil, nil
}
func (m *mockRoomRepo) GetMemberRole(roomID, userID uint) (string, error) { return "member", nil }
func (m *mockRoomRepo) IsMember(roomID, userID uint) (bool, error) {
	return m.members[roomID][userID], nil
}

func TestMessageServiceSendAndAuth(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := websocket.NewHub()
	go hub.Run(ctx)

	roomID := uint(5)
	msgRepo := &mockMessageRepo{byID: make(map[uint]*model.Message)}
	roomRepo := &mockRoomRepo{
		members: map[uint]map[uint]bool{
			roomID: {1: true},
		},
	}

	svc := NewMessageService(msgRepo, hub, roomRepo)

	t.Run("non-member cannot send room message", func(t *testing.T) {
		err := svc.SendMessage(&model.Message{
			SenderID: 2,
			RoomID:   &roomID,
			Type:     "text",
			Content:  "hi",
		})
		if !errors.Is(err, ErrNotMember) {
			t.Fatalf("expected ErrNotMember, got %v", err)
		}
	})

	t.Run("member can send room message", func(t *testing.T) {
		err := svc.SendMessage(&model.Message{
			SenderID: 1,
			RoomID:   &roomID,
			Type:     "text",
			Content:  "hello room",
		})
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if len(msgRepo.created) != 1 {
			t.Fatalf("expected 1 persisted message, got %d", len(msgRepo.created))
		}
	})

	t.Run("non-member cannot query room messages", func(t *testing.T) {
		_, _, err := svc.GetMessages(2, nil, &roomID, 1, 20)
		if !errors.Is(err, ErrNotMember) {
			t.Fatalf("expected ErrNotMember, got %v", err)
		}
	})

	t.Run("attachment download authorization", func(t *testing.T) {
		receiverID := uint(3)
		msgRepo.byID[10] = &model.Message{
			ID:         10,
			SenderID:   1,
			ReceiverID: &receiverID,
			Type:       "file",
			Content:    "/uploads/2026/a.txt",
		}
		if _, err := svc.GetDownloadableMessage(10, 3); err != nil {
			t.Fatalf("receiver should be allowed, got %v", err)
		}
		if _, err := svc.GetDownloadableMessage(10, 99); !errors.Is(err, ErrForbiddenAccess) {
			t.Fatalf("unrelated user should get ErrForbiddenAccess, got %v", err)
		}
	})
}
