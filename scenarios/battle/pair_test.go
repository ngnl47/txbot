package battle

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/tx/protocol/bon"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/gen/data"
	core "github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

// pairWire 是协议脚本端，驱动真实 player/session/battle；不是服务端房间实现的替身证据。
// 服务端准入、阵营及生命周期另由正式 room 包断言验证。
type pairWire struct {
	batchPeer                                           bool
	listEmpty, lists                                    int
	mu                                                  sync.Mutex
	state                                               cmd.FightRoom_State
	epoch                                               time.Time
	frames                                              []cmd.PVP_Frame
	pending                                             map[int32][]cmd.PVP_FrameInput
	links                                               []*pairLink
	sid                                                 int64
	creates, joins, currents, starts, resumes, catchups int
	coldHead, resumeE                                   int32
	lastCommand                                         map[int64]int32
	left                                                []int64
	corrupt                                             bool
	badTimeline, extraInput, freeze                     bool
}
type pairLink struct {
	w                  *pairWire
	r                  transport.Receiver
	lobby, closed      bool
	role               int64
	down               uint64
	boundary, executed int32
	timeline           string
}
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func (w *pairWire) login(t *testing.T, ctx context.Context, id int64) *player.Client {
	t.Helper()
	hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"accountID":%d,"roles":[{"roleID":%d}],"ticket":"t","gateTarget":{"endpoints":{"gate.websocket":"lobby"}}}`, id, id)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	p, _, err := player.Login(ctx, hc, player.Networks{Lobby: w, Battle: w}, player.Config{LoginURL: "http://login", Timeout: time.Second, MaxPending: 8}, player.LoginOptions{Credential: strconv.FormatInt(id, 10), RoleID: id})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}
func (w *pairWire) Dial(_ context.Context, address string, r transport.Receiver) (transport.Connection, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := &pairLink{w: w, r: r, lobby: address == "ws://lobby", timeline: "room-7"}
	w.links = append(w.links, l)
	return l, nil
}
func (l *pairLink) Close() error { l.w.mu.Lock(); l.closed = true; l.w.mu.Unlock(); return nil }
func (l *pairLink) Send(m transport.Message) error {
	// 可控时钟中保留两次时间探测的严格先后，不伪造时钟样本。
	if m.Route == cmd.CmdDescriptors["PVP_Probe"].RouteID {
		time.Sleep(time.Microsecond)
	}
	w := l.w
	w.mu.Lock()
	if l.closed {
		w.mu.Unlock()
		return fmt.Errorf("closed scripted peer")
	}
	if l.lobby && m.Route == 418 {
		w.mu.Unlock()
		l.r.Receive(transport.Message{Route: 419})
		return nil
	}
	if l.lobby && (m.Route == 410 || m.Route == 412 || m.Route == 416) {
		if m.Route == 416 {
			w.mu.Unlock()
			return nil
		}
		route := int32(411)
		var value any = struct{}{}
		if m.Route == 412 {
			var req struct {
				Op     string `json:"op"`
				RoleID int64  `json:"roleID"`
			}
			_ = json.Unmarshal(m.Data, &req)
			l.role = req.RoleID
			w.sid++
			route = 415
			value = session.Role{RoleID: l.role, SessionID: w.sid, RecoveryCredential: "recovery"}
		}
		raw, _ := json.Marshal(value)
		w.mu.Unlock()
		l.r.Receive(transport.Message{Route: route, Data: raw})
		return nil
	}
	var name string
	var value any
	route := func(s string) int32 { return cmd.CmdDescriptors[s].RouteID }
	switch m.Route {
	case route("FightRoom_Create"):
		var req cmd.FightRoom_Create
		_ = bon.Unmarshal(m.Data, &req)
		w.creates++
		w.state = cmd.FightRoom_State{RoomId: 7, OwnerRoleID: l.role, Stage: "preparing", PrepareEndsAt: time.Now().Add(time.Duration(*req.Options.PrepareSeconds) * time.Second).UnixMilli(), Members: []cmd.FightRoom_Member{{RoleID: l.role, Team: data.EnumPvpTeam_Red}}}
		name = "FightRoom_CreateResp"
		value = &cmd.FightRoom_CreateResp{State: w.state}
	case route("FightRoom_List"):
		name = "FightRoom_ListResp"
		w.lists++
		if w.lists <= w.listEmpty {
			value = &cmd.FightRoom_ListResp{}
		} else {
			value = &cmd.FightRoom_ListResp{Rooms: []cmd.FightRoom_State{w.state}}
		}
	case route("FightRoom_Join"):
		var req cmd.FightRoom_Join
		_ = bon.Unmarshal(m.Data, &req)
		w.joins++
		w.state.Members = append(w.state.Members, cmd.FightRoom_Member{RoleID: l.role, Team: req.Team})
		name = "FightRoom_JoinResp"
		value = &cmd.FightRoom_JoinResp{State: w.state}
	case route("FightRoom_StartFight"):
		w.starts++
		w.state.Stage = "fighting"
		w.epoch = time.Now()
		w.state.BattleStartsAt = w.epoch.UnixMilli()
		w.state.BattleEndsAt = w.epoch.Add(time.Minute).UnixMilli()
		if w.freeze {
			w.state.BattleEndsAt = w.epoch.Add(time.Second).UnixMilli()
		}
		name = "FightRoom_StartFightResp"
		value = &cmd.FightRoom_StartFightResp{State: w.state}
	case route("FightRoom_Current"):
		w.currents++
		name = "FightRoom_CurrentResp"
		value = &cmd.FightRoom_CurrentResp{Status: w.state.Stage, RoomId: 7}
	case route("FightRoom_Access"):
		name = "FightRoom_AccessResp"
		value = &cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "battle", Ticket: strconv.FormatInt(l.role, 10)}
	case route("System_Ping"):
		var req cmd.System_Ping
		_ = bon.Unmarshal(m.Data, &req)
		name = "System_Pong"
		value = &cmd.System_Pong{ProbeID: req.ProbeID}
	case route("PVP_Connect"), route("PVP_Resume"):
		var req cmd.PVP_Resume
		_ = bon.Unmarshal(m.Data, &req)
		l.role, _ = strconv.ParseInt(req.Ticket, 10, 64)
		l.boundary = int32(len(w.frames))
		if w.badTimeline && m.Route == route("PVP_Connect") && l.boundary > 0 {
			l.timeline = "another-match"
		}
		l.executed = req.ExecutedFrame
		for _, old := range w.links {
			if old != l && !old.lobby && old.role == l.role {
				old.closed = true
			}
		}
		if m.Route == route("PVP_Resume") {
			w.resumes++
			w.resumeE = req.ExecutedFrame
			name = "PVP_ResumeResp"
			value = &cmd.PVP_ResumeResp{State: w.state, TimelineID: l.timeline, RecoveryFrame: l.boundary, CommandID: w.lastCommand[l.role]}
		} else {
			name = "PVP_ConnectResp"
			value = &cmd.PVP_ConnectResp{State: w.state, TimelineID: l.timeline, RecoveryFrame: l.boundary, CommandID: w.lastCommand[l.role]}
			if l.boundary > 0 {
				w.coldHead = l.boundary
			}
		}
	case route("PVP_Probe"):
		us := time.Since(w.epoch).Microseconds()
		name = "PVP_ProbeResp"
		value = &cmd.PVP_ProbeResp{TimelineID: l.timeline, ReceivedMicros: us, SentMicros: us, FrameMicros: 50000, SealedFrame: int32(len(w.frames)), FutureFrames: 8, EndFrame: 1200}
	case route("PVP_Input"):
		var req cmd.PVP_Input
		_ = bon.Unmarshal(m.Data, &req)
		if req.TargetFrame <= int32(len(w.frames)) {
			w.mu.Unlock()
			return fmt.Errorf("late input")
		}
		w.pending[req.TargetFrame] = append(w.pending[req.TargetFrame], cmd.PVP_FrameInput{RoleID: l.role, InputSeq: req.InputSeq, MoveX: req.MoveX, MoveY: req.MoveY, Commands: req.Commands})
		for _, c := range req.Commands {
			w.lastCommand[l.role] = max(w.lastCommand[l.role], c.CommandID)
		}
		w.mu.Unlock()
		return nil
	case route("PVP_Catchup"):
		var req cmd.PVP_Catchup
		_ = bon.Unmarshal(m.Data, &req)
		w.catchups++
		through := int32(len(w.frames))
		name = "PVP_CatchupResp"
		value = &cmd.PVP_CatchupResp{RoomId: 7, TimelineID: l.timeline, ThroughFrame: through, Frames: w.frames[req.AfterFrame:min(req.AfterFrame+32, through)]}
	case route("PVP_Progress"):
		var req cmd.PVP_Progress
		_ = bon.Unmarshal(m.Data, &req)
		l.executed = req.ExecutedFrame
		name = "PVP_ProgressResp"
		value = &cmd.PVP_ProgressResp{RoomId: 7, TimelineID: l.timeline, ReceivedFrame: req.ReceivedFrame, ExecutedFrame: req.ExecutedFrame, Ready: req.ExecutedFrame >= l.boundary}
	case route("PVP_Leave"):
		w.left = append(w.left, l.role)
		name = "PVP_LeaveResp"
		value = &cmd.PVP_LeaveResp{RoomId: 7}
	default:
		w.mu.Unlock()
		return fmt.Errorf("unexpected route %d", m.Route)
	}
	raw, err := cmd.EncodeBONCommand(name, value)
	if err != nil {
		w.mu.Unlock()
		return err
	}
	reply := transport.Message{Route: m.Route, Seq: m.Seq, Data: raw}
	if l.lobby {
		f, err := packet.PackMessage(m.Route, m.Seq, raw)
		if err != nil {
			w.mu.Unlock()
			return err
		}
		l.down++
		buf := make([]byte, 8+f.Len())
		binary.BigEndian.PutUint64(buf, l.down)
		copy(buf[8:], f.Bytes())
		f.Release()
		reply = transport.Message{Route: 417, Data: buf}
	}
	w.mu.Unlock()
	l.r.Receive(reply)
	return nil
}
func (w *pairWire) tick() {
	type delivery struct {
		r    transport.Receiver
		body []byte
	}
	var out []delivery
	w.mu.Lock()
	if w.state.Stage == "fighting" && !w.freeze {
		n := int32(len(w.frames) + 1)
		f := cmd.PVP_Frame{Number: n, Inputs: w.pending[n]}
		delete(w.pending, n)
		w.frames = append(w.frames, f)
		w.state.Frame = n
		for _, l := range w.links {
			if l.lobby || l.closed || n > l.executed+256 {
				continue
			}
			sent := f
			if w.corrupt && l.role == 2 && len(f.Inputs) > 0 {
				sent.Inputs = append([]cmd.PVP_FrameInput(nil), f.Inputs...)
				sent.Inputs[0].MoveX++
			}
			if w.extraInput && l.role == 2 {
				sent.Inputs = append(append([]cmd.PVP_FrameInput(nil), sent.Inputs...), cmd.PVP_FrameInput{RoleID: 999, MoveX: 9})
			}
			frames := []cmd.PVP_Frame{sent}
			if w.batchPeer && l.role == 2 {
				if n%32 != 0 {
					continue
				}
				frames = w.frames[n-32 : n]
			}
			raw, _ := cmd.EncodeBONCommand("PVP_Frames", &cmd.PVP_Frames{RoomId: 7, TimelineID: l.timeline, Frames: frames})
			out = append(out, delivery{l.r, raw})
		}
	}
	w.mu.Unlock()
	for _, d := range out {
		d.r.Receive(transport.Message{Route: cmd.CmdDescriptors["PVP_Frames"].RouteID, Data: d.body})
	}
}
func TestBattleSurvivesLobbyDisconnectAndLogout(t *testing.T) {
	for _, op := range []string{"disconnect", "logout"} {
		t.Run(op, func(t *testing.T) {
			packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			w := &pairWire{state: cmd.FightRoom_State{RoomId: 7, Stage: "fighting"}, epoch: time.Now(), pending: make(map[int32][]cmd.PVP_FrameInput)}
			p := w.login(t, ctx, 1)
			if _, err := p.EnterBattle(ctx, 7, false); err != nil {
				t.Fatal(err)
			}
			ack := p.Ack()
			var err error
			if op == "logout" {
				err = p.Logout(ctx)
			} else {
				err = p.Disconnect()
			}
			if err != nil {
				t.Fatal(err)
			}
			input, err := p.BattleInput(ctx, core.Controls{MoveX: 1})
			if err != nil {
				t.Fatal(err)
			}
			for range input.TargetFrame {
				w.tick()
			}
			if err := consume(ctx, p, input); err != nil {
				t.Fatal(err)
			}
			if err := p.DisconnectBattle(); err != nil {
				t.Fatal(err)
			}
			w.tick()
			if _, err := p.EnterBattle(ctx, 7, true); err != nil {
				t.Fatal(err)
			}
			if err := readThrough(ctx, p, input.TargetFrame+1); err != nil {
				t.Fatal(err)
			}
			if w.resumeE != input.TargetFrame || w.catchups != 1 || p.Ack() != ack {
				t.Fatal("大厅关闭后应沿用战斗进度补帧且不推进大厅 Ack", w.resumeE, w.catchups, p.Ack())
			}
		})
	}
}

func TestPairUsesPlayerCoreForBothTeamsResumeColdRecoveryAndLeave(t *testing.T) {
	for _, team := range []data.EnumPvpTeam{data.EnumPvpTeam_Red, data.EnumPvpTeam_Blue} {
		t.Run(fmt.Sprint(team), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				w := &pairWire{pending: make(map[int32][]cmd.PVP_FrameInput), lastCommand: make(map[int64]int32), batchPeer: team == data.EnumPvpTeam_Red}
				done := make(chan struct{})
				go func() {
					defer close(done)
					tick := time.NewTicker(50 * time.Millisecond)
					defer tick.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-tick.C:
							w.tick()
						}
					}
				}()
				defer func() { cancel(); <-done }()
				a, b := w.login(t, ctx, 1), w.login(t, ctx, 2)
				steps, err := RunPair(ctx, a, b, func(ctx context.Context) (*player.Client, error) {
					if err := a.Close(); err != nil {
						return nil, err
					}
					return w.login(t, ctx, 1), nil
				}, PairOptions{MapID: 1001, PeerTeam: team})
				if err != nil {
					t.Fatalf("steps=%v err=%v", steps, err)
				}
				w.mu.Lock()
				defer w.mu.Unlock()
				if w.creates != 1 || w.joins != 1 || w.starts != 1 || w.resumes != 1 || w.currents != 2 || w.resumeE <= 0 || w.coldHead <= 256 || w.catchups < 16 || fmt.Sprint(w.left) != "[1 2]" {
					t.Fatalf("trace create=%d join=%d start=%d current=%d resume=%d E=%d H=%d catchups=%d left=%v", w.creates, w.joins, w.starts, w.currents, w.resumes, w.resumeE, w.coldHead, w.catchups, w.left)
				}
			})
		})
	}
}
func TestPairRejectsDifferentFramePayloadBeforeGuestConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		w := &pairWire{pending: make(map[int32][]cmd.PVP_FrameInput), lastCommand: make(map[int64]int32), corrupt: true}
		done := make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					w.tick()
				}
			}
		}()
		defer func() { cancel(); <-done }()
		a, b := w.login(t, ctx, 1), w.login(t, ctx, 2)
		_, err := RunPair(ctx, a, b, func(context.Context) (*player.Client, error) { t.Fatal("不应走到重新登录"); return nil, nil }, PairOptions{MapID: 1001, PeerTeam: data.EnumPvpTeam_Blue})
		if err == nil || !strings.Contains(err.Error(), "payload mismatch") {
			t.Fatal(err)
		}
		p, _ := b.BattleProgress()
		if p.ExecutedFrame != 0 {
			t.Fatal("错误帧被消费确认", p)
		}
	})
}

// 独立审查反例：同Room不同时间线、非目标输入不一致、无终态的停止产帧。
func TestPairReviewBoundaries(t *testing.T) {
	for _, kind := range []string{"timeline", "extra_input", "frozen"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				w := &pairWire{pending: make(map[int32][]cmd.PVP_FrameInput), lastCommand: make(map[int64]int32), badTimeline: kind == "timeline", extraInput: kind == "extra_input", freeze: kind == "frozen"}
				done := make(chan struct{})
				go func() {
					defer close(done)
					tick := time.NewTicker(50 * time.Millisecond)
					defer tick.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-tick.C:
							w.tick()
						}
					}
				}()
				defer func() { cancel(); <-done }()
				a, b := w.login(t, ctx, 1), w.login(t, ctx, 2)
				var fresh *player.Client
				started := time.Now()
				_, err := RunPair(ctx, a, b, func(ctx context.Context) (*player.Client, error) {
					if err := a.Close(); err != nil {
						return nil, err
					}
					fresh = w.login(t, ctx, 1)
					return fresh, nil
				}, PairOptions{MapID: 1001, PeerTeam: data.EnumPvpTeam_Blue})
				switch kind {
				case "timeline":
					if err == nil || !strings.Contains(err.Error(), "timeline") {
						t.Fatal("未拒绝另一时间线", err)
					}
					if fresh == nil {
						t.Fatal("未进入冷恢复")
					}
					p, _ := fresh.BattleProgress()
					if p.ExecutedFrame != 0 {
						t.Fatal("已确认错误时间线", p)
					}
				case "extra_input":
					if err == nil || !strings.Contains(err.Error(), "different frames") {
						t.Fatal(err)
					}
					for _, p := range []*player.Client{a, b} {
						progress, _ := p.BattleProgress()
						if progress.ExecutedFrame != 0 {
							t.Fatal("对账前已确认", progress)
						}
					}
				case "frozen":
					if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
						t.Fatal("未按房间结束期限释放场景", time.Since(started), err)
					}
				}
			})
		})
	}
}

// 列表是低频发布的发现快照；等待可见性只重新读取，不重发创建或加入。
func TestFindRoomWaitsForPublishedSnapshotAndHonorsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
		w := &pairWire{listEmpty: 2, state: cmd.FightRoom_State{RoomId: 7}}
		p := w.login(t, t.Context(), 47)
		if err := findRoom(t.Context(), p, 1001, 7); err != nil {
			t.Fatal(err)
		}
		if w.lists != 3 || w.creates != 0 || w.joins != 0 {
			t.Fatalf("list=%d create=%d join=%d", w.lists, w.creates, w.joins)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
		defer cancel()
		w.listEmpty = 100
		if err := findRoom(ctx, p, 1001, 7); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cancel=%v", err)
		}
	})
}
