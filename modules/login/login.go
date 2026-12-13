// Package login 只负责玩家 HTTP 登录和公开 Gate 地址，不访问集群内部目录。
package login

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type Request struct {
	Credential string `json:"credential"`
	ServerID   int64  `json:"serverID"`
}
type Role struct {
	ServerID int64  `json:"serverID"`
	RoleID   int64  `json:"roleID"`
	Name     string `json:"name"`
}
type Ticket struct {
	ServerID   int64           `json:"serverID"`
	SessionID  json.RawMessage `json:"sessionID,omitempty"`
	AccountID  int64           `json:"accountID"`
	Roles      []Role          `json:"roles"`
	Ticket     string          `json:"ticket"`
	GateTarget struct {
		InstanceID string            `json:"instanceID"`
		Endpoints  map[string]string `json:"endpoints"`
	} `json:"gateTarget"`
}

func Fetch(ctx context.Context, c *http.Client, base string, input Request) (Ticket, error) {
	var ticket Ticket
	body, err := json.Marshal(input)
	if err != nil {
		return ticket, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/v1/sessions", bytes.NewReader(body))
	if err != nil {
		return ticket, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return ticket, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ticket, fmt.Errorf("login HTTP %d", resp.StatusCode)
	}
	if err = json.NewDecoder(resp.Body).Decode(&ticket); err != nil {
		return ticket, err
	}
	if len(ticket.SessionID) > 0 {
		return Ticket{}, fmt.Errorf("账号登录提前返回 SID")
	}
	if ticket.Ticket == "" || ticket.AccountID <= 0 || ticket.GateTarget.Endpoints["gate.websocket"] == "" {
		return ticket, fmt.Errorf("login response missing ticket, account or Gate endpoint")
	}
	return ticket, nil
}
func (t Ticket) Endpoint() string {
	s := t.GateTarget.Endpoints["gate.websocket"]
	if !strings.Contains(s, "://") {
		s = "ws://" + s
	}
	return s
}

// Access 仅用于连接签票指定的 Gate，令牌不进入控制输出。
type Access struct {
	Endpoint string
	Token    string `json:"-"`
}

func (t Ticket) Access() Access { return Access{Endpoint: t.Endpoint(), Token: t.Ticket} }

// ServerIDs 按 Login 返回的顺序读取开放服列表。
func ServerIDs(ctx context.Context, c *http.Client, base string) ([]int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/api/v1/login/server-list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server list HTTP %d", resp.StatusCode)
	}
	var body struct{ Servers []struct{ ID int64 } }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(body.Servers))
	for _, server := range body.Servers {
		ids = append(ids, server.ID)
	}
	return ids, nil
}
