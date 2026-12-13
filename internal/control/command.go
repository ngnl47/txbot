// Package control 将逐行 JSON 转为玩家操作，不实现网络协议、SID 或业务流程。
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
)

type command struct {
	ID         string          `json:"id"`
	Op         string          `json:"op"`
	Player     string          `json:"player,omitempty"`
	LoginURL   string          `json:"loginURL,omitempty"`
	ServerID   int64           `json:"serverId,omitempty"`
	Observe    bool            `json:"observe,omitempty"`
	Credential string          `json:"credential,omitempty"`
	RoleID     int64           `json:"roleId,omitempty"`
	Command    string          `json:"command,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Target     string          `json:"target,omitempty"`
}
type frameConfirmation struct {
	Generation    uint64 `json:"generation"`
	ExecutedFrame int32  `json:"executedFrame"`
}

type fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type result struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	Player string `json:"player,omitempty"`
	OK     bool   `json:"ok"`
	Data   any    `json:"data,omitempty"`
	Error  *fault `json:"error,omitempty"`
}
type event struct {
	Channel    string `json:"channel"`
	Type       string `json:"type"`
	Player     string `json:"player"`
	Name       string `json:"name"`
	RequestSeq int32  `json:"requestSeq,omitempty"`
	Sequence   uint64 `json:"sequence"`
	Data       any    `json:"data"`
}

var errCommand = errors.New("命令格式或参数错误")

func strictJSON(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errCommand
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errCommand
	}
	return nil
}
func decode(raw []byte) (command, any, error) {
	var c command
	if err := strictJSON(raw, &c); err != nil {
		return c, nil, err
	}
	if c.ID == "" || (c.Op != "exit" && c.Op != "cancel" && c.Player == "") {
		return c, nil, errCommand
	}
	switch c.Op {
	case "exit":
		return c, nil, nil
	case "cancel":
		if c.Target == "" {
			return c, nil, errCommand
		}
		return c, nil, nil
	case "player.login", "player.ticket":
		if c.Credential == "" || c.RoleID < 0 || c.ServerID < 0 {
			return c, nil, errCommand
		}
	case "player.connect":
		var a ticketInput
		if strictJSON(c.Args, &a) != nil || !a.valid() {
			return c, nil, errCommand
		}
		return c, a, nil
	case "player.createRole":
		var a struct {
			Name string `json:"name"`
		}
		if strictJSON(c.Args, &a) != nil || a.Name == "" {
			return c, nil, errCommand
		}
		return c, a.Name, nil
	case "player.selectRole":
		if c.RoleID <= 0 {
			return c, nil, errCommand
		}
	case "player.frames":
		a := framePage{Limit: maxPageFrames}
		if strictJSON(c.Args, &a) != nil || a.Generation == 0 || a.Index < 0 || a.Offset < 0 || a.Limit < 1 || a.Limit > maxPageFrames {
			return c, nil, errCommand
		}
		return c, a, nil
	case "player.resume":
		var a struct {
			Generation uint64 `json:"generation"`
		}
		if strictJSON(c.Args, &a) != nil || a.Generation == 0 {
			return c, nil, errCommand
		}
		return c, a.Generation, nil
	case "battle.enter", "battle.resume":
		var args struct {
			RoomID int64 `json:"roomId"`
		}
		if strictJSON(c.Args, &args) != nil || args.RoomID <= 0 {
			return c, nil, errCommand
		}
		return c, args.RoomID, nil
	case "battle.confirm":
		var v frameConfirmation
		if strictJSON(c.Args, &v) != nil || v.Generation == 0 || v.ExecutedFrame < 0 {
			return c, nil, errCommand
		}
		return c, v, nil
	case "battle.input":
		var v battle.Controls
		if strictJSON(c.Args, &v) != nil {
			return c, nil, errCommand
		}
		return c, v, nil
	case "player.call", "player.send", "player.submit":
		return decodeBusiness(c)
	case "player.servers", "player.logout", "player.observation", "player.pause", "player.status", "player.disconnect", "player.restore", "player.release", "player.ack":
	case "battle.recover", "battle.status", "battle.frames", "battle.catchup", "battle.probe", "battle.leave", "battle.disconnect":
	default:
		return c, nil, errCommand
	}
	return c, nil, nil
}

func decodeBusiness(c command) (command, any, error) {
	// 控制入口只开放下列业务命令，是否有关联响应沿用生成声明。
	d := cmd.CmdDescriptors[c.Command]
	if (c.Op == "player.send") != (d.LinkedResponse == "") {
		return c, nil, errCommand
	}
	var v any
	switch c.Command {
	case "FightRoom_Act":
		v = new(cmd.FightRoom_Act)
	case "PVP_Act":
		v = new(cmd.PVP_Act)
	case "Bag_Get":
		v = new(cmd.Bag_Get)
	case "Bag_Claim":
		v = new(cmd.Bag_Claim)
	case "Rank_GetServerRank":
		v = new(cmd.Rank_GetServerRank)
	case "System_GetDataBundleVer":
		v = new(cmd.System_GetDataBundleVer)
	case "Role_AdvanceLevel":
		v = new(cmd.Role_AdvanceLevel)
	case "System_Ping":
		v = new(cmd.System_Ping)
	case "System_SubscribeNotify":
		v = new(cmd.System_SubscribeNotify)
	case "System_PublishNotify":
		v = new(cmd.System_PublishNotify)
	case "System_StorageProbe":
		v = new(cmd.System_StorageProbe)
	case "FightRoom_List":
		v = new(cmd.FightRoom_List)
	case "FightRoom_Join":
		v = new(cmd.FightRoom_Join)
	case "FightRoom_Current":
		v = new(cmd.FightRoom_Current)
	case "FightRoom_StartFight":
		v = new(cmd.FightRoom_StartFight)
	case "FightRoom_Create":
		v = new(cmd.FightRoom_Create)
	case "FightRoom_Enter":
		v = new(cmd.FightRoom_Enter)
	case "FightRoom_Leave":
		v = new(cmd.FightRoom_Leave)
	default:
		return c, nil, errCommand
	}
	if len(c.Args) == 0 {
		c.Args = json.RawMessage(`{}`)
	}
	if bytes.Equal(bytes.TrimSpace(c.Args), []byte("null")) {
		return c, nil, errCommand
	}
	if err := strictJSON(c.Args, v); err != nil {
		return c, nil, err
	}
	return c, v, nil
}

// 对外返回稳定错误分类，不回显服务器拒绝正文、输入凭据或恢复令牌。
func publicError(err error) *fault {
	if err == nil {
		return nil
	}
	var accountErr *session.AccountError
	code := "operation_failed"
	switch {
	case errors.Is(err, errCommand):
		code = "invalid_command"
	case errors.Is(err, context.Canceled):
		code = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		code = "deadline_exceeded"
	case errors.Is(err, player.ErrNoCurrentRoom):
		code = "no_current_room"
	case errors.Is(err, player.ErrRoomNotReady):
		code = "room_not_ready"
	case errors.Is(err, battle.ErrUncalibrated):
		code = "calibration_required"
	case errors.Is(err, battle.ErrFrameWindow):
		code = "frame_window"
	case errors.Is(err, battle.ErrFrameRecovery):
		code = "frame_recovery_required"
	case errors.Is(err, battle.ErrFrameGap):
		code = "frame_gap"
	case errors.Is(err, battle.ErrFrameBuffer):
		code = "frame_buffer"
	case errors.Is(err, battle.ErrFrameProgress):
		code = "frame_progress"
	case errors.Is(err, battle.ErrBusy):
		code = "busy"
	case errors.As(err, &accountErr):
		code = "account_rejected"
	case errors.Is(err, session.ErrObservationDisabled):
		code = "observation_disabled"
	case errors.Is(err, session.ErrObservationFull):
		code = "observation_full"
	case errors.Is(err, session.ErrObservationCursor):
		code = "invalid_cursor"
	case errors.Is(err, session.ErrSessionEnded):
		code = "session_ended"
	case errors.Is(err, session.ErrRejected):
		code = "rejected"
	case errors.Is(err, session.ErrDisconnected):
		code = "disconnected"
	case errors.Is(err, session.ErrPendingFull):
		code = "pending_full"
	case errors.Is(err, session.ErrClosed):
		code = "closed"
	}
	return &fault{Code: code, Message: "操作未成功；不自动重投"}
}
func (s *controller) reply(c command, data any, err error) {
	_ = s.out.put(result{Type: "result", ID: c.ID, Player: c.Player, OK: err == nil, Data: data, Error: publicError(err)})
}
func (s *controller) reject(c command, code, message string) {
	_ = s.out.put(result{Type: "result", ID: c.ID, Player: c.Player, Error: &fault{Code: code, Message: message}})
}
func status(p *player.Client) any {
	role := p.Role()
	return struct {
		RoleID    int64  `json:"roleId"`
		SessionID int64  `json:"sessionId"`
		Ack       uint64 `json:"ack"`
	}{role.RoleID, role.SessionID, p.Ack()}
}
func (s *controller) execute(ctx context.Context, c command, body any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch c.Op {
	case "player.servers":
		return s.runtime.ServerIDs(ctx, c.LoginURL)
	case "player.ticket":
		return s.fetchTicket(ctx, c)
	case "player.login", "player.connect":
		s.mu.Lock()
		if _, exists := s.players[c.Player]; exists {
			s.mu.Unlock()
			return nil, errors.New("玩家句柄已占用")
		}
		if len(s.players) >= s.limits.players {
			s.mu.Unlock()
			return nil, errors.New("玩家数达到上限")
		}
		s.players[c.Player] = struct{}{}
		s.mu.Unlock()
		handle := c.Player
		opts := player.LoginOptions{Credential: c.Credential, LoginURL: c.LoginURL, ServerID: c.ServerID, Observe: c.Observe, RoleID: c.RoleID, Consume: func(e session.Event) error {
			d := cmd.CmdDescriptors[e.Name]
			if cmd.NotificationNamesByRoute[d.RouteID] != e.Name {
				return nil
			}
			return s.out.put(event{Channel: "lobby", Type: "event", Player: handle, Name: e.Name, RequestSeq: e.RequestSeq, Sequence: e.Sequence, Data: e.Value})
		}, BattleConsume: func(e battle.Event) error {
			return s.out.put(event{Channel: "battle", Type: "event", Player: handle, Name: e.Name, Data: e.Value})
		}}
		var p *player.Client
		var err error
		if c.Op == "player.login" {
			p, _, err = s.runtime.Login(ctx, handle, opts)
		} else {
			access, ok := s.access(body.(ticketInput))
			if !ok {
				err = errCommand
			} else {
				p, err = s.runtime.ConnectAccount(ctx, handle, access, opts)
			}
		}
		if err != nil {
			s.mu.Lock()
			delete(s.players, c.Player)
			s.mu.Unlock()
			return nil, err
		}
		return status(p), nil
	case "player.release":
		err := s.runtime.Release(c.Player)
		s.mu.Lock()
		delete(s.tickets, c.Player)
		delete(s.players, c.Player)
		s.mu.Unlock()
		if err != nil {
			select {
			case s.fatal <- errors.New("玩家释放失败"):
			default:
			}
		}
		return nil, err
	}
	p, err := s.runtime.Player(c.Player)
	if err != nil {
		return nil, err
	}
	switch c.Op {
	case "player.createRole":
		id, err := p.CreateRole(ctx, body.(string))
		if err != nil {
			return nil, err
		}
		return map[string]int64{"roleId": id}, nil
	case "player.selectRole":
		if _, err := p.SelectRole(ctx, c.RoleID); err != nil {
			return nil, err
		}
		return status(p), nil
	case "player.logout":
		return nil, p.Logout(ctx)
	case "player.submit":
		done := make(chan session.Update, 1)
		if err := p.Submit(ctx, c.Command, body, func(u session.Update) {
			if u.Phase == session.Completed {
				done <- u
			}
		}); err != nil {
			return nil, err
		}
		return done, nil
	case "player.send":
		seq, err := p.Send(ctx, c.Command, body)
		return map[string]int32{"requestSeq": seq}, err
	case "player.observation":
		return readPage(p, framePage{})
	case "player.frames":
		return readPage(p, body.(framePage))
	case "player.pause":
		return nil, p.PauseConsumption()
	case "player.resume":
		return nil, p.ResumeConsumption(ctx, body.(uint64))
	case "battle.recover":
		return p.RecoverBattle(ctx)
	case "battle.enter", "battle.resume":
		return p.EnterBattle(ctx, body.(int64), c.Op == "battle.resume")
	case "battle.status":
		return p.BattleProgress()
	case "battle.frames":
		return p.ReadBattleFrames(ctx)
	case "battle.catchup":
		return p.CatchupBattle(ctx)
	case "battle.confirm":
		v := body.(frameConfirmation)
		return p.ConfirmBattleFrames(ctx, v.Generation, v.ExecutedFrame)
	case "battle.input":
		return p.BattleInput(ctx, body.(battle.Controls))
	case "battle.probe":
		return p.ProbeBattle(ctx)
	case "battle.leave":
		return nil, p.LeaveBattle(ctx)
	case "battle.disconnect":
		return nil, p.DisconnectBattle()
	case "player.call":
		switch v := body.(type) {
		case *cmd.FightRoom_Create:
			return p.CreateRoom(ctx, *v)
		case *cmd.FightRoom_List:
			return p.ListRooms(ctx, *v)
		case *cmd.FightRoom_Join:
			return p.JoinRoom(ctx, v.RoomId, v.Team)
		case *cmd.FightRoom_Current:
			return p.CurrentRoom(ctx)
		case *cmd.FightRoom_StartFight:
			return p.StartFight(ctx, v.RoomId)
		}
		return p.Call(ctx, c.Command, body)
	case "player.status":
		return status(p), nil
	case "player.disconnect":
		return nil, p.Disconnect()
	case "player.restore":
		err = p.Restore(ctx)
		if err != nil {
			return nil, err
		}
		return status(p), nil
	case "player.ack":
		err = p.FlushAck()
		if err != nil {
			return nil, err
		}
		return status(p), nil
	}
	return nil, errCommand
}
