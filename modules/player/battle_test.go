package player

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/tx/protocol/bon"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

// 准备期连接已经认证，但玩家入口不能自动发起尚无时间轴的 Probe。
type preparationWire struct {
	lobby          *playerWire
	battleRequests int
	current        string
	queries        int
	failCurrent    bool
	denyAccess     bool
	dropResume     bool
	access         int
}
type preparationLink struct {
	wire     *preparationWire
	receiver transport.Receiver
	lobby    transport.Connection
}

func (w *preparationWire) Dial(ctx context.Context, url string, r transport.Receiver) (transport.Connection, error) {
	l := &preparationLink{wire: w, receiver: r}
	if url == "lobby" {
		var err error
		l.lobby, err = w.lobby.Dial(ctx, url, r)
		if err != nil {
			return nil, err
		}
	}
	return l, nil
}
func (l *preparationLink) Close() error {
	if l.lobby != nil {
		return l.lobby.Close()
	}
	return nil
}
func (l *preparationLink) Send(m transport.Message) error {
	var name string
	var value any
	if l.lobby != nil {
		if m.Route == cmd.CmdDescriptors["FightRoom_Current"].RouteID {
			l.wire.queries++
			if l.wire.failCurrent {
				return errors.New("查询失败")
			}
			name = "FightRoom_CurrentResp"
			value = &cmd.FightRoom_CurrentResp{Status: l.wire.current, RoomId: 7}
		} else if m.Route != cmd.CmdDescriptors["FightRoom_Access"].RouteID {
			return l.lobby.Send(m)
		}
		if value == nil {
			l.wire.access++
			if l.wire.denyAccess {
				return errors.New("access失败")
			}
			name = "FightRoom_AccessResp"
			value = &cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "battle", Ticket: "ticket"}
		}
	} else {
		l.wire.battleRequests++
		if m.Route == cmd.CmdDescriptors["PVP_Resume"].RouteID {
			var req cmd.PVP_Resume
			if err := bon.Unmarshal(m.Data, &req); err != nil || req.Ticket != "ticket" || req.TimelineID != "room-7" {
				return errors.New("恢复未使用同局原凭据与时间轴")
			}
			if l.wire.dropResume {
				l.receiver.Disconnected(battle.ErrDisconnected)
				return nil
			}
			name = "PVP_ResumeResp"
			value = &cmd.PVP_ResumeResp{State: cmd.FightRoom_State{RoomId: 7, Stage: "preparing"}, TimelineID: "room-7"}
		} else if m.Route != cmd.CmdDescriptors["PVP_Connect"].RouteID {
			return errors.New("准备期不应自动探测")
		} else {
			name = "PVP_ConnectResp"
			value = &cmd.PVP_ConnectResp{State: cmd.FightRoom_State{RoomId: 7, Stage: "preparing"}, TimelineID: "room-7"}
		}
	}
	b, err := cmd.EncodeBONCommand(name, value)
	if err != nil {
		return err
	}
	if l.lobby != nil {
		frame, err := packet.PackMessage(m.Route, m.Seq, b)
		if err != nil {
			return err
		}
		defer frame.Release()
		body := make([]byte, 8+frame.Len())
		l.wire.lobby.mu.Lock()
		l.wire.lobby.links[0].down++
		binary.BigEndian.PutUint64(body, l.wire.lobby.links[0].down)
		l.wire.lobby.mu.Unlock()
		copy(body[8:], frame.Bytes())
		l.receiver.Receive(transport.Message{Route: 417, Data: body})
	} else {
		l.receiver.Receive(transport.Message{Route: m.Route, Seq: m.Seq, Data: b})
	}
	return nil
}
func TestPreparingEnterKeepsConnectionWithoutAutomaticProbe(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	w := &preparationWire{lobby: &playerWire{}}
	s := session.New(session.Options{Timeout: time.Second, MaxPending: 8})
	if err := s.Connect(t.Context(), w, "lobby", "ticket"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoginRole(t.Context(), 47); err != nil {
		t.Fatal(err)
	}
	p := &Client{session: s, battle: battle.New(w, battle.Options{Timeout: time.Second})}
	defer p.Close()
	state, err := p.EnterBattle(t.Context(), 7, false)
	if err != nil || state.Stage != "preparing" || w.battleRequests != 1 {
		t.Fatal(state, err, w.battleRequests)
	}
	if _, err = p.BattleInput(t.Context(), battle.Controls{}); !errors.Is(err, battle.ErrUncalibrated) {
		t.Fatal("未开战就产生输入", err)
	}
	if w.battleRequests != 1 || p.Ack() != 1 {
		t.Fatal("战斗准备影响大厅Ack或发送了额外请求")
	}
	w.denyAccess = true
	if err := p.DisconnectBattle(); err != nil {
		t.Fatal(err)
	}
	w.dropResume = true
	if _, err := p.EnterBattle(t.Context(), 7, true); !errors.Is(err, battle.ErrDisconnected) {
		t.Fatal("B 断开应返回调用方", err)
	}
	w.dropResume = false
	if _, err := p.EnterBattle(t.Context(), 7, true); err != nil {
		t.Fatal("C 未能持原票恢复", err)
	}
	if w.access != 1 || w.battleRequests != 3 {
		t.Fatal("换代应只取一次大厅凭据", w.access, w.battleRequests)
	}
}

func TestColdRecoveryQueriesCurrentBeforeAccessAndNeverCreates(t *testing.T) {
	for _, status := range []string{"preparing", "none", "pending", "unavailable", "query_error", "access_error"} {
		t.Run(status, func(t *testing.T) {
			packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
			w := &preparationWire{lobby: &playerWire{}, current: status, failCurrent: status == "query_error", denyAccess: status == "access_error"}
			if w.denyAccess {
				w.current = "preparing"
			}
			s := session.New(session.Options{Timeout: time.Second, MaxPending: 8})
			if err := s.Connect(t.Context(), w, "lobby", "ticket"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.LoginRole(t.Context(), 47); err != nil {
				t.Fatal(err)
			}
			p := &Client{session: s, battle: battle.New(w, battle.Options{Timeout: time.Second})}
			defer p.Close()
			sid := p.Role().SessionID
			state, err := p.RecoverBattle(t.Context())
			if status == "preparing" {
				if err != nil || state.RoomId != 7 || w.queries != 1 || w.access != 1 || w.battleRequests != 1 {
					t.Fatal(state, err, w)
				}
				if progress, _ := p.BattleProgress(); progress.ExecutedFrame != 0 {
					t.Fatal("冷恢复伪造E", progress)
				}
			} else {
				if err == nil || w.battleRequests != 0 || w.queries != 1 {
					t.Fatal("失败仍连接或重投", err, w)
				}
				if status != "access_error" && w.access != 0 {
					t.Fatal("不确定状态取得凭据")
				}
			}
			if w.lobby.creates != 0 || p.Role().SessionID != sid {
				t.Fatal("查询改变角色或SID")
			}
		})
	}
}
