package player

import (
	"context"
	"errors"
	"fmt"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/gen/data"
)

// 房间操作只调用既有大厅协议；不在客户端复制成员目录或自动重投。
func (p *Client) CreateRoom(ctx context.Context, req cmd.FightRoom_Create) (*cmd.FightRoom_CreateResp, error) {
	v, err := p.Call(ctx, "FightRoom_Create", &req)
	if err != nil {
		return nil, err
	}
	return v.(*cmd.FightRoom_CreateResp), nil
}
func (p *Client) ListRooms(ctx context.Context, req cmd.FightRoom_List) (*cmd.FightRoom_ListResp, error) {
	v, err := p.Call(ctx, "FightRoom_List", &req)
	if err != nil {
		return nil, err
	}
	return v.(*cmd.FightRoom_ListResp), nil
}
func (p *Client) JoinRoom(ctx context.Context, id int64, team data.EnumPvpTeam) (*cmd.FightRoom_JoinResp, error) {
	v, err := p.Call(ctx, "FightRoom_Join", &cmd.FightRoom_Join{RoomId: id, Team: team})
	if err != nil {
		return nil, err
	}
	return v.(*cmd.FightRoom_JoinResp), nil
}
func (p *Client) StartFight(ctx context.Context, id int64) (*cmd.FightRoom_StartFightResp, error) {
	v, err := p.Call(ctx, "FightRoom_StartFight", &cmd.FightRoom_StartFight{RoomId: id})
	if err != nil {
		return nil, err
	}
	return v.(*cmd.FightRoom_StartFightResp), nil
}
func (p *Client) CurrentRoom(ctx context.Context) (*cmd.FightRoom_CurrentResp, error) {
	v, err := p.Call(ctx, "FightRoom_Current", &cmd.FightRoom_Current{})
	if err != nil {
		return nil, err
	}
	return v.(*cmd.FightRoom_CurrentResp), nil
}

var ErrNoCurrentRoom = errors.New("player: no current room")
var ErrRoomNotReady = errors.New("player: current room not recoverable")

// RecoverBattle 为重新登录的玩家查询原对局并冷接入，不需要缓存 RoomID。
// Connect 从 E=0 开始；调用方仍须逐批消费、确认并重新校准，不在这里模拟战斗。
func (p *Client) RecoverBattle(ctx context.Context) (*cmd.FightRoom_State, error) {
	if err := p.beginBattle(ctx); err != nil {
		return nil, err
	}
	defer p.battleBusy.Store(false)
	current, err := p.CurrentRoom(ctx)
	if err != nil {
		return nil, err
	}
	switch current.Status {
	case "none":
		return nil, ErrNoCurrentRoom
	case "preparing", "fighting":
		return p.enterBattle(ctx, current.RoomId, false)
	default:
		return nil, fmt.Errorf("%w: %s", ErrRoomNotReady, current.Status)
	}
}
