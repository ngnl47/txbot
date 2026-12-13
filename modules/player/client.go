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

// Send 提交一次大厅单向操作。房间操作通过 CurrentRoom 查询结果，拒绝时由 Consume 接收携带原请求序号的 System_Error。
func (p *Client) Send(ctx context.Context, name string, body any) (int32, error) {
	if name == "PVP_Input" {
		return 0, errors.New("战斗输入请使用 BattleInput")
	}
	return p.session.Send(ctx, name, body)
}

// Submit 复用 session 的有界发起与完成通知；成功返回不等于远端执行完成。
func (p *Client) Submit(ctx context.Context, name string, body any, update func(session.Update)) error {
	return p.session.Submit(ctx, name, body, update)
}

// Role 返回会话身份，含敏感恢复凭据，不应直接输出到日志或控制结果。
func (p *Client) Role() session.Role { return p.session.Role() }
func (p *Client) RoleReady() bool    { return p.session.RoleReady() }
func (p *Client) Ack() uint64        { return p.session.Ack() }
func (p *Client) FlushAck() error    { return p.session.FlushAck() }

// Observation 读取本玩家当前接入的协议快照。
func (p *Client) Observation() (session.Observation, error) { return p.session.Observation() }

// ReadObservation 读取指定代次的原帧分片或概要。
func (p *Client) ReadObservation(generation uint64, index, offset, limit, budget int) (session.Observation, error) {
	return p.session.ReadObservation(generation, index, offset, limit, budget)
}

// PauseConsumption 暂停大厅业务消费，保留原始帧。
func (p *Client) PauseConsumption() error { return p.session.PauseConsumption() }

// ResumeConsumption 仅恢复指定代次的消费。
func (p *Client) ResumeConsumption(ctx context.Context, generation uint64) error {
	return p.session.ResumeConsumption(ctx, generation)
}

// GateURL 返回登录发放的公开接入端点，不是 Node RPC 地址。
func (p *Client) GateURL() string { return p.endpoint }

// Disconnect 只关闭大厅物理接入，保留 SID 与累计 Ack，战斗连接独立运行。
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

// CreateRole 创建角色，仍停留在账号阶段。
func (p *Client) CreateRole(ctx context.Context, name string) (int64, error) {
	return p.session.CreateRole(ctx, name)
}

// SelectRole 经 Gate 请求选角，收到账号错误回包后可在原连接改选。
func (p *Client) SelectRole(ctx context.Context, id int64) (session.Role, error) {
	return p.session.LoginRole(ctx, id)
}

// Logout 等待大厅登出确认，保留战斗连接与本局凭据。玩家资源仍由 Close 回收。
func (p *Client) Logout(ctx context.Context) error {
	return p.session.Logout(ctx, p.network, p.endpoint)
}
