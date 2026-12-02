// Package player 组合玩家登录、选角和会话建立，不持有场景或压测状态。
package player

import (
	"context"
	"github.com/ngnl47/txbot/modules/login"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
	"net/http"
	"time"
)

// Config 是客户端接入配置，不包含运行计划和统计参数。
type Config struct {
	LoginURL, Credential, RoleName string
	ServerID                       int64
	Timeout                        time.Duration
	BufferBytes, MaxPending        int
}

// Login 返回的 Session 即使接入失败也由调用方关闭；HTTP 和 Due Client 由调用方共享。
func Login(ctx context.Context, httpClient *http.Client, network *transport.Client, c Config, credential string, consume func(session.Event) error) (*session.Session, string, []string, error) {
	steps := []string{}
	ticket, err := login.Fetch(ctx, httpClient, c.LoginURL, login.Request{Credential: credential, ServerID: c.ServerID})
	if err != nil {
		return nil, "", steps, err
	}
	steps = append(steps, "HTTP Login")
	s := session.New(session.Options{Timeout: c.Timeout, MaxPending: c.MaxPending, Consume: consume})
	url := ticket.Endpoint()
	if err = s.Connect(ctx, network, url, ticket.Ticket); err != nil {
		return s, url, steps, err
	}
	steps = append(steps, "AccountReady")
	var roleID int64
	if len(ticket.Roles) > 0 {
		roleID = ticket.Roles[0].RoleID
	} else {
		roleID, err = s.CreateRole(ctx, c.RoleName)
		if err != nil {
			return s, url, steps, err
		}
		steps = append(steps, "CreateRole")
	}
	if _, err = s.LoginRole(ctx, roleID); err != nil {
		return s, url, steps, err
	}
	return s, url, append(steps, "Role Ready"), nil
}
