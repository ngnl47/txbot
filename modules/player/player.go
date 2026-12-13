// Package player 组合玩家登录、选角和会话建立，不持有场景或压测状态。
package player

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/login"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

// Config 是客户端接入配置，不包含运行计划和统计参数。
type Config struct {
	BattlePublicKey                string
	LoginURL, Credential, RoleName string
	ServerID                       int64
	Timeout                        time.Duration
	BufferBytes, MaxPending        int
}

// LoginOptions 是一次玩家接入的身份与消费策略；RoleID 为 0 时选首个角色或建角。
// Consume 沿用 session 的短时同步消费契约，不得在回调中调用发送、恢复或关闭。
type LoginOptions struct {
	Observe       bool // 显式开启本玩家大厅协议观测。
	LoginURL      string
	ServerID      int64
	Credential    string
	RoleID        int64
	Consume       func(session.Event) error
	BattleConsume func(battle.Event) error
}

// Networks 是进程持有的两种独立接入；Battle 可不配置，大厅不依赖 KCP。
type Networks struct{ Lobby, Battle transport.Dialer }

// FetchTicket 每次只请求一次 Login。指定地址和区服仅作用于本次操作。
func FetchTicket(ctx context.Context, httpClient *http.Client, c Config, opts LoginOptions) (login.Ticket, error) {
	if opts.LoginURL != "" {
		c.LoginURL = opts.LoginURL
	}
	if opts.ServerID != 0 {
		c.ServerID = opts.ServerID
	}
	if c.ServerID < 0 {
		return login.Ticket{}, errors.New("无效服务器 ID")
	}
	return login.Fetch(ctx, httpClient, c.LoginURL, login.Request{Credential: opts.Credential, ServerID: c.ServerID})
}

// Login 完成认证和选角，成功后由调用方关闭 Client；失败会关闭半成品。
// HTTP 与 Dialer 只借用，不随玩家关闭。ctx 只约束本次登录，不是玩家的存活期限。
func Login(ctx context.Context, httpClient *http.Client, networks Networks, c Config, opts LoginOptions) (p *Client, steps []string, err error) {
	if opts.RoleID < 0 {
		return nil, steps, fmt.Errorf("RoleID 不能为负数")
	}
	ticket, err := FetchTicket(ctx, httpClient, c, opts)
	if err != nil {
		return nil, steps, err
	}
	steps = append(steps, "HTTP Login")
	roleID := opts.RoleID
	if roleID != 0 {
		found := false
		for _, role := range ticket.Roles {
			if role.RoleID == roleID {
				found = true
				break
			}
		}
		if !found {
			return nil, steps, fmt.Errorf("指定 RoleID 不属于当前账号")
		}
	} else if len(ticket.Roles) > 0 {
		roleID = ticket.Roles[0].RoleID
	}
	p, err = ConnectAccount(ctx, networks, c, ticket.Access(), opts)
	if err != nil {
		return nil, steps, err
	}
	steps = append(steps, "AccountReady")
	if roleID == 0 {
		roleID, err = p.CreateRole(ctx, c.RoleName)
		if err != nil {
			return nil, steps, errors.Join(err, p.Close())
		}
		steps = append(steps, "CreateRole")
	}
	if _, err = p.SelectRole(ctx, roleID); err != nil {
		return nil, steps, errors.Join(err, p.Close())
	}
	return p, append(steps, "Role Ready"), nil
}

// ConnectAccount 接受 Login 签发或调用方提供的票据，成功后停在账号阶段。
func ConnectAccount(ctx context.Context, networks Networks, c Config, access login.Access, opts LoginOptions) (*Client, error) {
	if access.Endpoint == "" || access.Token == "" {
		return nil, errors.New("缺少 Gate 地址或账号票据")
	}
	s := session.New(session.Options{Timeout: c.Timeout, MaxPending: c.MaxPending, Consume: opts.Consume, Observe: opts.Observe})
	if err := s.Connect(ctx, networks.Lobby, access.Endpoint, access.Token); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	p := &Client{session: s, network: networks.Lobby, endpoint: access.Endpoint}
	if networks.Battle != nil {
		p.battle = battle.New(networks.Battle, battle.Options{Timeout: c.Timeout, Consume: opts.BattleConsume})
	}
	return p, nil
}
