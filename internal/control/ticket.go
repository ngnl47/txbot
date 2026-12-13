package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/ngnl47/txbot/modules/login"
	"github.com/ngnl47/txbot/modules/player"
)

type ticketInput struct {
	ID       string `json:"ticketId"`
	Endpoint string `json:"endpoint"`
	Ticket   string `json:"ticket"`
}

func (a ticketInput) valid() bool {
	if a.ID != "" {
		return a.Endpoint == "" && a.Ticket == ""
	}
	return a.Endpoint != "" && a.Ticket != ""
}

type heldTicket struct {
	id     string
	access login.Access
}

// 每个取票句柄只保留最近一张票。摘要可以跨句柄引用和比较，明文只交给原 Gate。
func (s *controller) fetchTicket(ctx context.Context, c command) (any, error) {
	s.mu.Lock()
	_, exists := s.tickets[c.Player]
	if !exists && len(s.tickets) >= s.limits.players {
		s.mu.Unlock()
		return nil, errors.New("票据句柄达到上限")
	}
	// 同名命令已串行，先占用名额，避免超限后仍向 Login 签票。
	if !exists {
		s.tickets[c.Player] = heldTicket{}
	}
	s.mu.Unlock()
	t, err := s.runtime.FetchTicket(ctx, player.LoginOptions{Credential: c.Credential, ServerID: c.ServerID, LoginURL: c.LoginURL})
	if err != nil {
		if !exists {
			s.mu.Lock()
			delete(s.tickets, c.Player)
			s.mu.Unlock()
		}
		return nil, err
	}
	ref := fmt.Sprintf("%x", sha256.Sum256([]byte(t.Ticket)))
	s.mu.Lock()
	s.tickets[c.Player] = heldTicket{ref, t.Access()}
	s.mu.Unlock()
	return map[string]any{"accountId": t.AccountID, "serverId": t.ServerID, "roles": t.Roles, "gateId": t.GateTarget.InstanceID, "endpoint": t.Endpoint(), "ticketId": ref}, nil
}

func (s *controller) access(a ticketInput) (login.Access, bool) {
	if a.ID == "" {
		return login.Access{Endpoint: a.Endpoint, Token: a.Ticket}, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tickets {
		if t.id == a.ID {
			return t.access, true
		}
	}
	return login.Access{}, false
}
