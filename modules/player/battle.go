package player

import (
	"context"
	"errors"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/battle"
)

var errBattleDisabled = errors.New("未配置战斗可信公钥，KCP 不可用")

// EnterBattle 首次经 Role actor 领取本局凭据，短断复用原票，直连实际 Pvp node，开战后再校准时间；不写 Gate 场景绑定。
// 连接与校准完成后，由调用方补帧、消费并确认；不隐式执行战斗。
func (p *Client) EnterBattle(ctx context.Context, roomID int64, resume bool) (*cmd.FightRoom_State, error) {
	if err := p.beginBattle(ctx); err != nil {
		return nil, err
	}
	defer p.battleBusy.Store(false)
	return p.enterBattle(ctx, roomID, resume)
}

func (p *Client) enterBattle(ctx context.Context, roomID int64, resume bool) (*cmd.FightRoom_State, error) {
	if resume {
		if p.battleAccess == nil || p.battleAccess.RoomId != roomID {
			return nil, battle.ErrFrameRecovery
		}
	} else {
		v, err := p.Call(ctx, "FightRoom_Access", &cmd.FightRoom_Access{RoomId: roomID})
		if err != nil {
			return nil, err
		}
		p.battleAccess = v.(*cmd.FightRoom_AccessResp)
	}
	state, err := p.battle.Connect(ctx, *p.battleAccess, resume)
	if err != nil {
		return nil, err
	}
	if state.Stage == "preparing" {
		return state, nil
	}
	if _, err = p.battle.Probe(ctx); err != nil {
		return nil, err
	}
	return state, nil
}
func (p *Client) ProbeBattle(ctx context.Context) (battle.Timing, error) {
	if err := p.beginBattle(ctx); err != nil {
		return battle.Timing{}, err
	}
	defer p.battleBusy.Store(false)
	return p.battle.Probe(ctx)
}
func (p *Client) BattleInput(ctx context.Context, control battle.Controls) (*cmd.PVP_Input, error) {
	if err := p.beginBattle(ctx); err != nil {
		return nil, err
	}
	defer p.battleBusy.Store(false)
	return p.battle.Input(ctx, control)
}
func (p *Client) DisconnectBattle() error {
	if err := p.beginBattle(context.Background()); err != nil {
		return err
	}
	defer p.battleBusy.Store(false)
	return p.battle.Disconnect()
}
func (p *Client) LeaveBattle(ctx context.Context) error {
	if err := p.beginBattle(ctx); err != nil {
		return err
	}
	defer p.battleBusy.Store(false)
	if err := p.battle.Leave(ctx); err != nil {
		return err
	}
	p.battleAccess = nil
	return nil
}

// beginBattle 在领取新凭据前拒绝并发进入，串行保护本局缓存与战斗操作。
// Close 不获取此准入位，仍可关闭底层会话并解除正在等待的操作。
func (p *Client) beginBattle(ctx context.Context) error {
	if p.battle == nil {
		return errBattleDisabled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.battleBusy.CompareAndSwap(false, true) {
		return battle.ErrBusy
	}
	return nil
}

// BattleProgress 是当前连接的应用进度，不代表真实战斗模拟结果。
func (p *Client) BattleProgress() (battle.FrameProgress, error) {
	if p.battle == nil {
		return battle.FrameProgress{}, errBattleDisabled
	}
	return p.battle.Progress(), nil
}
func (p *Client) ReadBattleFrames(ctx context.Context) (battle.FrameBatch, error) {
	if err := p.beginBattle(ctx); err != nil {
		return battle.FrameBatch{}, err
	}
	defer p.battleBusy.Store(false)
	return p.battle.ReadFrames(ctx)
}
func (p *Client) CatchupBattle(ctx context.Context) (battle.FrameProgress, error) {
	if err := p.beginBattle(ctx); err != nil {
		return battle.FrameProgress{}, err
	}
	defer p.battleBusy.Store(false)
	return p.battle.Catchup(ctx)
}
func (p *Client) ConfirmBattleFrames(ctx context.Context, generation uint64, executed int32) (battle.FrameProgress, error) {
	if err := p.beginBattle(context.Background()); err != nil {
		return battle.FrameProgress{}, err
	}
	defer p.battleBusy.Store(false)
	return p.battle.ConfirmFrames(ctx, generation, executed)
}
