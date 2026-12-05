package battle

import (
	"context"
	"errors"
	"github.com/ngnl47/tx/protocol/bon"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
	"testing"
	"testing/synctest"
	"time"
)

type wire struct {
	catchupSend    func(transport.Message)
	sentNotify     chan struct{}
	links          []*link
	silent         bool
	sent           int
	epoch          time.Time
	head           int32
	commandID      int32
	liveBeforeJoin bool
	endedAfterJoin bool
	lastResume     cmd.PVP_Resume
}
type link struct {
	w        *wire
	r        transport.Receiver
	boundary int32
}

func (w *wire) Dial(_ context.Context, _ string, r transport.Receiver) (transport.Connection, error) {
	l := &link{w: w, r: r}
	w.links = append(w.links, l)
	return l, nil
}
func (l *link) Close() error { return nil }
func (l *link) Send(m transport.Message) error {
	l.w.sent++
	if l.w.sentNotify != nil {
		select {
		case l.w.sentNotify <- struct{}{}:
		default:
		}
	}
	if l.w.catchupSend != nil && m.Route == cmd.CmdDescriptors["PVP_Catchup"].RouteID {
		l.w.catchupSend(m)
		return nil
	}
	if l.w.silent {
		return nil
	}
	var name string
	var request struct{ RoomId int64 }
	_ = bon.Unmarshal(m.Data, &request)
	var v any
	switch m.Route {
	case cmd.CmdDescriptors["PVP_Connect"].RouteID:
		name = "PVP_ConnectResp"
		l.boundary = l.w.head
		v = &cmd.PVP_ConnectResp{State: cmd.FightRoom_State{RoomId: request.RoomId, Frame: l.w.head}, TimelineID: "room", RecoveryFrame: l.w.head, CommandID: l.w.commandID}
		if l.w.liveBeforeJoin {
			l.frame(request.RoomId, l.w.head+1)
		}
	case cmd.CmdDescriptors["PVP_Resume"].RouteID:
		name = "PVP_ResumeResp"
		l.boundary = l.w.head
		_ = bon.Unmarshal(m.Data, &l.w.lastResume)
		v = &cmd.PVP_ResumeResp{State: cmd.FightRoom_State{RoomId: request.RoomId, Frame: l.w.head}, TimelineID: "room", RecoveryFrame: l.w.head, CommandID: l.w.commandID}
	case cmd.CmdDescriptors["PVP_Catchup"].RouteID:
		var req cmd.PVP_Catchup
		_ = bon.Unmarshal(m.Data, &req)
		through := l.w.head

		frames := []cmd.PVP_Frame{}
		for n := req.AfterFrame + 1; n <= through && len(frames) < 32; n++ {
			frames = append(frames, cmd.PVP_Frame{Number: n})
		}
		name = "PVP_CatchupResp"
		v = &cmd.PVP_CatchupResp{RoomId: req.RoomId, TimelineID: "room", ThroughFrame: through, Frames: frames}
	case cmd.CmdDescriptors["PVP_Progress"].RouteID:
		var req cmd.PVP_Progress
		_ = bon.Unmarshal(m.Data, &req)
		name = "PVP_ProgressResp"
		v = &cmd.PVP_ProgressResp{RoomId: req.RoomId, TimelineID: "room", ReceivedFrame: req.ReceivedFrame, ExecutedFrame: req.ExecutedFrame, Ready: req.ExecutedFrame >= l.boundary}
	case cmd.CmdDescriptors["PVP_Probe"].RouteID:
		us := time.Since(l.w.epoch).Microseconds()
		name = "PVP_ProbeResp"
		v = &cmd.PVP_ProbeResp{TimelineID: "room", ReceivedMicros: us, SentMicros: us, FrameMicros: 50000, SealedFrame: max(l.w.head, int32(us/50000)), FutureFrames: 8, EndFrame: 1200}
	case cmd.CmdDescriptors["PVP_Leave"].RouteID:
		name = "PVP_LeaveResp"
		v = &cmd.PVP_LeaveResp{RoomId: 7}
	default:
		return nil
	}
	b, _ := cmd.EncodeBONCommand(name, v)
	l.r.Receive(transport.Message{Route: m.Route, Seq: m.Seq, Data: b})
	if l.w.endedAfterJoin && (name == "PVP_ConnectResp" || name == "PVP_ResumeResp") {
		data, _ := cmd.EncodeBONCommand("FightRoom_State", &cmd.FightRoom_State{RoomId: request.RoomId, Ended: true})
		l.r.Receive(transport.Message{Route: cmd.CmdDescriptors["FightRoom_State"].RouteID, Data: data})
	}
	return nil
}
func TestReconnectRequiresNewCalibrationAndIgnoresOldPeer(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	a := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "new"}
	if _, e := s.Connect(context.Background(), a, false); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Input(context.Background(), Controls{}); !errors.Is(e, ErrUncalibrated) {
		t.Fatal(e)
	}
	if _, e := s.Probe(context.Background()); e != nil {
		t.Fatal(e)
	}
	first, e := s.Input(context.Background(), Controls{Commands: []int32{9}})
	if e != nil {
		t.Fatal(e)
	}
	if first.InputSeq != 1 || first.Commands[0].CommandID != 1 {
		t.Fatal(first)
	}
	old := w.links[0]
	if _, e = s.Connect(context.Background(), a, true); e != nil {
		t.Fatal(e)
	}
	old.r.Disconnected(errors.New("old peer"))
	stale, _ := cmd.EncodeBONCommand("PVP_Frames", &cmd.PVP_Frames{RoomId: 7, Frames: []cmd.PVP_Frame{{Number: 1000}}})
	old.r.Receive(transport.Message{Route: cmd.CmdDescriptors["PVP_Frames"].RouteID, Data: stale})
	if _, e = s.Input(context.Background(), Controls{}); !errors.Is(e, ErrUncalibrated) {
		t.Fatal("重连复用了校准", e)
	}
	if _, e = s.Probe(context.Background()); e != nil {
		t.Fatal(e)
	}
	next, e := s.Input(context.Background(), Controls{Commands: []int32{10}})
	if e != nil || next.InputSeq != 1 || next.Commands[0].CommandID != 2 {
		t.Fatal(next, e)
	}
	if e = s.Leave(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Input(context.Background(), Controls{}); e == nil {
		t.Fatal("离开后发送")
	}
}
func TestCanceledProbeIsNotRetriedOrCalibratedByLateResponse(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	_, _ = s.Connect(context.Background(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false)
	w.silent = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	before := w.sent
	if _, e := s.Probe(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if w.sent != before+1 {
		t.Fatal("重投了探测")
	}
	b, _ := cmd.EncodeBONCommand("PVP_ProbeResp", &cmd.PVP_ProbeResp{})
	w.links[0].r.Receive(transport.Message{Route: cmd.CmdDescriptors["PVP_Probe"].RouteID, Seq: 2, Data: b})
	if _, e := s.Input(context.Background(), Controls{}); !errors.Is(e, ErrUncalibrated) {
		t.Fatal(e)
	}
}

func TestCloseUnblocksProbeAndBoundsInFlight(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Hour})
	_, err := s.Connect(context.Background(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false)
	if err != nil {
		t.Fatal(err)
	}
	w.silent = true
	w.sentNotify = make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { _, err := s.Probe(context.Background()); done <- err }()
	<-w.sentNotify
	if _, err = s.Probe(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatal("并发请求未被有界拒绝", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close 未解除等待")
	}
	if _, err = s.Probe(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestCommandIDsRemainUniqueWhenReturningToRoom(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	last := int32(0)
	for _, roomID := range []int64{7, 8, 7} {
		if _, err := s.Connect(context.Background(), cmd.FightRoom_AccessResp{RoomId: roomID, Endpoint: "test", Ticket: "t"}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Probe(context.Background()); err != nil {
			t.Fatal(err)
		}
		req, err := s.Input(context.Background(), Controls{Commands: []int32{9}})
		if err != nil {
			t.Fatal(err)
		}
		if req.Commands[0].CommandID <= last {
			t.Fatalf("切房导致指令号复用: last=%d req=%+v", last, req)
		}
		last = req.Commands[0].CommandID
	}
}

func (l *link) frame(roomID int64, n int32) {
	b, _ := cmd.EncodeBONCommand("PVP_Frames", &cmd.PVP_Frames{RoomId: roomID, TimelineID: "room", Frames: []cmd.PVP_Frame{{Number: n}}})
	l.r.Receive(transport.Message{Route: cmd.CmdDescriptors["PVP_Frames"].RouteID, Data: b})
}
func TestCatchupMergesPreResponseLiveAndPreservesExecutedOnTimeout(t *testing.T) {
	w := &wire{epoch: time.Now(), head: 5, liveBeforeJoin: true}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	a := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}
	if _, err := s.Connect(t.Context(), a, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Input(t.Context(), Controls{}); !errors.Is(err, ErrFrameRecovery) {
		t.Fatal("未追帧就输入", err)
	}
	if p, err := s.Catchup(t.Context()); err != nil || p.ReceivedFrame != 6 || p.ExecutedFrame != 0 {
		t.Fatalf("补帧: %+v %v", p, err)
	}
	batch, err := s.ReadFrames(t.Context())
	if err != nil || len(batch.Frames) != 6 {
		t.Fatal(batch, err)
	}
	w.silent = true
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	before := w.sent
	if _, err = s.ConfirmFrames(ctx, batch.Generation, 6); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if w.sent != before+1 || s.Progress().ExecutedFrame != 6 {
		t.Fatal("超时重投或回滚已执行事实")
	}
	w.silent = false
	w.head = 8
	if _, err = s.Connect(t.Context(), a, true); err != nil {
		t.Fatal(err)
	}
	if w.lastResume.ExecutedFrame != 6 || w.lastResume.TimelineID != "room" {
		t.Fatal(w.lastResume)
	}
	if _, err = s.ConfirmFrames(t.Context(), batch.Generation, 6); !errors.Is(err, ErrFrameProgress) {
		t.Fatal("旧批次确认新连接", err)
	}
	w.links[0].frame(7, 200)
	if p := s.Progress(); p.ReceivedFrame != 6 || p.ExecutedFrame != 6 {
		t.Fatal(p)
	}
	if _, err = s.Catchup(t.Context()); err != nil {
		t.Fatal(err)
	}
	batch, err = s.ReadFrames(t.Context())
	if err != nil || batch.Frames[0].Number != 7 {
		t.Fatal(batch, err)
	}
	p, err := s.ConfirmFrames(t.Context(), batch.Generation, 8)
	if err != nil || !p.InputReady {
		t.Fatal(p, err)
	}
	if _, err = s.Input(t.Context(), Controls{}); !errors.Is(err, ErrUncalibrated) {
		t.Fatal("重连未重校准", err)
	}
}
func TestReadFramesCanceledAndClosed(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Second})
	_, err := s.Connect(t.Context(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.ReadFrames(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := s.ReadFrames(t.Context()); done <- err }()
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("读取未被关闭解除")
	}
}

func TestCanceledCatchupDoesNotAcceptLateBatchOrRetry(t *testing.T) {
	w := &wire{epoch: time.Now(), head: 10}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	_, err := s.Connect(t.Context(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false)
	if err != nil {
		t.Fatal(err)
	}
	w.silent = true
	before := w.sent
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	if _, err = s.Catchup(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if w.sent != before+1 {
		t.Fatal("补帧请求被重投")
	}
	data, _ := cmd.EncodeBONCommand("PVP_CatchupResp", &cmd.PVP_CatchupResp{RoomId: 7, TimelineID: "room", ThroughFrame: 10, Frames: []cmd.PVP_Frame{{Number: 1}}})
	w.links[0].r.Receive(transport.Message{Route: cmd.CmdDescriptors["PVP_Catchup"].RouteID, Seq: 2, Data: data})
	if s.Progress().ReceivedFrame != 0 {
		t.Fatal("取消后的结果仍推进进度")
	}
}

func TestConfirmPreservesExecutionBeforeDisconnectedOrCanceledReport(t *testing.T) {
	for _, disconnected := range []bool{false, true} {
		t.Run(map[bool]string{false: "canceled", true: "disconnected"}[disconnected], func(t *testing.T) {
			w := &wire{epoch: time.Now(), head: 1}
			s := New(w, Options{Timeout: time.Second})
			defer s.Close()
			access := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}
			if _, err := s.Connect(t.Context(), access, false); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Catchup(t.Context()); err != nil {
				t.Fatal(err)
			}
			batch, err := s.ReadFrames(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			expected := error(context.Canceled)
			if disconnected {
				w.links[0].r.Disconnected(ErrDisconnected)
				expected = ErrDisconnected
			} else {
				cancel()
			}
			sent := w.sent
			p, err := s.ConfirmFrames(ctx, batch.Generation, 1)
			if !errors.Is(err, expected) || p.ExecutedFrame != 1 || s.Progress().ExecutedFrame != 1 || w.sent != sent {
				t.Fatalf("本地执行事实丢失或无效上报: %+v %v sent=%d", p, err, w.sent-sent)
			}
			if _, err = s.Connect(t.Context(), access, true); err != nil {
				t.Fatal(err)
			}
			if w.lastResume.ExecutedFrame != 1 {
				t.Fatal("恢复重复执行", w.lastResume)
			}
		})
	}
}

func TestEndedAfterAdmissionResponseCannotReopenSession(t *testing.T) {
	w := &wire{epoch: time.Now(), endedAfterJoin: true}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	if _, err := s.Connect(t.Context(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false); err == nil {
		t.Fatal("结束通知被入场响应覆盖")
	}
	if s.Progress().InputReady {
		t.Fatal("结束后仍就绪")
	}
}
func TestReadReportsLiveGapAndAllowsExplicitCatchup(t *testing.T) {
	w := &wire{epoch: time.Now(), head: 10}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	_, err := s.Connect(t.Context(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Catchup(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err := s.ReadFrames(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ConfirmFrames(t.Context(), b.Generation, 10); err != nil {
		t.Fatal(err)
	}
	w.head = 12
	w.links[0].frame(7, 12)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	before := w.sent
	if _, err = s.ReadFrames(ctx); !errors.Is(err, ErrFrameGap) {
		t.Fatal("已知缺口仍等待或伪造连续", err)
	}
	if w.sent != before {
		t.Fatal("Read隐式发送补帧")
	}
	if _, err = s.Catchup(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err = s.ReadFrames(t.Context())
	if err != nil || len(b.Frames) != 2 || b.Frames[0].Number != 11 || b.Frames[1].Number != 12 {
		t.Fatal(b, err)
	}
}

func TestLongRecoveryBatchesColdStartAndCommandCeiling(t *testing.T) {
	w := &wire{epoch: time.Now(), head: 600, commandID: 99}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	access := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}
	if _, err := s.Connect(t.Context(), access, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Progress().ExecutedFrame != 0 {
		t.Fatal("新对象伪造执行进度")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	_, err := s.ReadFrames(ctx)
	cancel()
	if !errors.Is(err, ErrFrameGap) {
		t.Fatal("无实时缓存时未提示历史缺口", err)
	}
	executed := int32(0)
	for executed < 600 {
		w.head++ // 追帧期间房间继续推进。
		if _, err := s.Catchup(t.Context()); err != nil {
			t.Fatal(err)
		}
		before := w.sent
		if _, err := s.Catchup(t.Context()); err != nil {
			t.Fatal(err)
		}
		if w.sent != before {
			t.Fatal("未消费便继续拉取，挤占有界缓冲")
		}
		batch, err := s.ReadFrames(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(batch.Frames) == 0 || len(batch.Frames) > 32 {
			t.Fatal("批次无界")
		}
		for _, f := range batch.Frames {
			executed++
			if f.Number != executed {
				t.Fatal("追帧不连续", f.Number, executed)
			}
		}
		p, err := s.ConfirmFrames(t.Context(), batch.Generation, executed)
		if err != nil || p.InputReady != (w.head-executed <= maxInputLagFrames) {
			t.Fatal(p, err)
		}
		if len(s.frames.pending) > frameCapacity || s.frames.bytes > frameByteCapacity {
			t.Fatal("恢复扩大客户端缓存")
		}
	}
	if _, err := s.Input(t.Context(), Controls{Commands: []int32{1}}); !errors.Is(err, ErrFrameRecovery) {
		t.Fatal("仍落后于已知封帧时允许输入", err)
	}
	if _, err := s.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	// 实时游标已越过入场边界时，状态通知提示缺口，仍可显式接续。
	body, _ := cmd.EncodeBONCommand("FightRoom_State", &cmd.FightRoom_State{RoomId: 7, Frame: w.head})
	w.links[0].r.Receive(transport.Message{Route: cmd.CmdDescriptors["FightRoom_State"].RouteID, Data: body})
	if _, err := s.ReadFrames(t.Context()); !errors.Is(err, ErrFrameGap) {
		t.Fatal(err)
	}
	if _, err := s.Catchup(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err := s.ReadFrames(t.Context())
	if err != nil || b.Frames[0].Number != executed+1 {
		t.Fatal(b, err)
	}
	if _, err = s.ConfirmFrames(t.Context(), b.Generation, b.Frames[len(b.Frames)-1].Number); err != nil {
		t.Fatal(err)
	}
	input, err := s.Input(t.Context(), Controls{Commands: []int32{1}})
	if err != nil || input.Commands[0].CommandID != 100 || input.InputSeq != 1 {
		t.Fatalf("未恢复指令上界: %+v %v", input, err)
	}
	// 原对象长断线按真实 E 恢复；新对象仍须 E=0。
	e := s.Progress().ExecutedFrame
	w.head = e + 300
	if _, err = s.Connect(t.Context(), access, true); err != nil {
		t.Fatal(err)
	}
	if w.lastResume.ExecutedFrame != e {
		t.Fatal(w.lastResume)
	}
	if _, err = s.Catchup(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err = s.ReadFrames(t.Context())
	if err != nil || b.Frames[0].Number != e+1 {
		t.Fatal(b, err)
	}
}

func TestRoomEndUnblocksFrameReader(t *testing.T) {
	w := &wire{epoch: time.Now()}
	s := New(w, Options{Timeout: time.Second})
	defer s.Close()
	if _, err := s.Connect(t.Context(), cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := s.ReadFrames(t.Context()); result <- err }()
	body, _ := cmd.EncodeBONCommand("FightRoom_State", &cmd.FightRoom_State{RoomId: 7, Ended: true})
	w.links[0].r.Receive(transport.Message{Route: cmd.CmdDescriptors["FightRoom_State"].RouteID, Data: body})
	select {
	case err := <-result:
		if !errors.Is(err, ErrDisconnected) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("房间结束未释放等待")
	}
}

func TestInputAdmissionUsesExecutedFramesAndFreshWatermark(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := &wire{epoch: time.Now(), head: 4}
		s := New(w, Options{Timeout: time.Second})
		defer s.Close()
		ctx := t.Context()
		if _, err := s.Connect(ctx, cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}, false); err != nil {
			t.Fatal(err)
		}
		probe := func() {
			if _, err := s.Probe(ctx); err != nil {
				t.Fatal(err)
			}
		}
		input := func(allowed bool) {
			t.Helper()
			if p := s.Progress(); p.InputReady != allowed {
				t.Fatalf("准入=%v 进度=%+v", allowed, p)
			}
			before := w.sent
			_, err := s.Input(ctx, Controls{})
			if allowed && (err != nil || w.sent != before+1) || !allowed && (!errors.Is(err, ErrFrameRecovery) || w.sent != before) {
				t.Fatalf("准入=%v 发送=%d 错误=%v", allowed, w.sent-before, err)
			}
		}
		probe()
		input(true) // E=0，比入场水位低四帧也能输入。
		for n := int32(1); n <= 5; n++ {
			w.links[0].frame(7, n)
		}
		input(false) // V=5，E 仍为 0。
		b, err := s.ReadFrames(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.ConfirmFrames(ctx, b.Generation, 5); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
		input(true)
		time.Sleep(time.Nanosecond)
		input(false)
		w.links[0].frame(7, 5) // 重复广播不能续期。
		w.head = 8
		if _, err = s.Catchup(ctx); err != nil {
			t.Fatal(err)
		}
		input(false) // 历史响应即使带来新上界，也不能恢复新鲜度。
		if p := s.Progress(); p.SealedFrame != 8 || p.WatermarkFresh {
			t.Fatal(p)
		}
		w.links[0].frame(7, 6) // 低于已知历史上界的迟到广播。
		input(false)
		probe()
		input(true)
	})
}
