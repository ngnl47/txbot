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
	RoleID int64  `json:"roleID"`
	Name   string `json:"name"`
}
type Ticket struct {
	AccountID  int64  `json:"accountID"`
	Roles      []Role `json:"roles"`
	Ticket     string `json:"ticket"`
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
