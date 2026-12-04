package player

import (
	"context"
	"errors"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/battle"
	"sync/atomic"

	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

// Client 持有一个玩家会话及其恢复目标，借用进程共享的物理客户端。
// 不暴露底层 Session，避免场景重新连接、选角或自行维护 SID 状态。
type Client struct {
	battleBusy   atomic.Bool               // 完整玩家操作的准入，覆盖领取凭据到首次校准。
	battleAccess *cmd.FightRoom_AccessResp // 仅由持有 battleBusy 的玩家操作访问。
	battle       *battle.Session
	session      *session.Session
	network      transport.Dialer
	endpoint     string
}

// Call 使用生成的命令名和 Go 结构，等待业务响应；失败不重投。
func (p *Client) Call(ctx context.Context, name string, body any) (any, error) {
	return p.session.Call(ctx, name, body)
}

// Submit 复用 session 的有界发起与完成通知；成功返回不等于远端执行完成。
func (p *Client) Submit(ctx context.Context, name string, body any, update func(session.Update)) error {
	return p.session.Submit(ctx, name, body, update)
}

// Role 返回会话身份，含敏感恢复凭据，不应直接输出到日志或控制结果。
func (p *Client) Role() session.Role { return p.session.Role() }
func (p *Client) Ack() uint64        { return p.session.Ack() }
func (p *Client) FlushAck() error    { return p.session.FlushAck() }

// GateURL 返回登录发放的公开接入端点，不是 Node RPC 地址。
func (p *Client) GateURL() string { return p.endpoint }

// Disconnect 只关闭物理接入，保留 SID 与累计 Ack。
func (p *Client) Disconnect() error { return p.session.Disconnect() }

// Restore 在原 Gate 恢复原 SID，不重新登录，不重投未完成业务。
func (p *Client) Restore(ctx context.Context) error {
	return p.session.Restore(ctx, p.network, p.endpoint)
}

// Close 等待本玩家会话结束，不关闭共享客户端，也不发送业务 Logout。
func (p *Client) Close() error {
	var err error
	if p.battle != nil {
		err = p.battle.Close()
	}
	return errors.Join(err, p.session.Close())
}
