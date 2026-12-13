package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

func restoreObserved(t *testing.T, s *Session, ack uint64) transport.Receiver {
	t.Helper()
	d := &fakeDialer{dialed: make(chan dialResult, 1)}
	done := make(chan error, 1)
	go func() { done <- s.Restore(t.Context(), d, "ws://gate") }()
	next := <-d.dialed
	m := <-next.conn.sent
	var request struct{ Ack uint64 }
	if m.Route != restoreRoute || json.Unmarshal(m.Data, &request) != nil || request.Ack != ack {
		t.Fatal("恢复未使用最后连续 Ack", request.Ack, ack)
	}
	next.receiver.Receive(transport.Message{Route: roleReady})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return next.receiver
}

func TestObservedPauseRestoreAndAck(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	var consumed []string
	s := New(Options{Observe: true, Timeout: time.Second, MaxPending: 4, Consume: func(e Event) error {
		consumed = append(consumed, e.Value.(*cmd.GlobalNotify).Content)
		return nil
	}})
	defer s.Close()
	c := &fakeConn{sent: make(chan transport.Message, 32)}
	attachTest(s, c)
	old := s.current
	old.ready = true
	s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "recover"}
	frame := func(n uint64, content string) transport.Message {
		return transport.Message{Route: downRoute, Data: envelope(t, n, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{Content: content})}
	}
	snapshot := func() Observation {
		o, err := s.Observation()
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	old.Receive(frame(1, "baseline"))
	if err := s.FlushAck(); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseConsumption(); err != nil {
		t.Fatal(err)
	}
	original := frame(2, "first")
	old.Receive(original)
	clear(original.Data)
	before := snapshot()
	if !before.Paused || before.Held != 1 || before.Consumed != 1 || before.Ack != 1 || before.LastSentAck != 1 || before.AckSends == 0 || len(before.Frames) != 2 {
		t.Fatal(before)
	}
	if err := s.Disconnect(); err != nil {
		t.Fatal(err)
	}
	next := restoreObserved(t, s, 1)
	old.Receive(frame(90, "late"))
	next.Receive(frame(2, "first"))
	next.Receive(frame(3, "second"))
	next.Receive(frame(4, "third"))
	replay := snapshot()
	if replay.Generation == before.Generation || replay.RestoreAttempts != 1 || replay.RestoreAck != 1 || replay.UpAttempts != 0 || replay.Held != 3 || len(replay.Frames) != 3 || replay.Ack != 1 || replay.LastSentAck > 1 || len(consumed) != 1 {
		t.Fatal(replay, consumed)
	}
	if !bytes.Equal(replay.Frames[0].Raw, before.Frames[1].Raw) || replay.Frames[0].CommandHash != cmd.CmdDescriptors["GlobalNotify"].CommandHash {
		t.Fatal("回放原帧不一致")
	}
	clear(replay.Frames[0].Raw)
	if err := s.ResumeConsumption(context.Background(), before.Generation); err == nil {
		t.Fatal("旧代次误恢复消费")
	}
	if err := s.ResumeConsumption(context.Background(), replay.Generation); err != nil {
		t.Fatal(err)
	}
	if err := s.FlushAck(); err != nil {
		t.Fatal(err)
	}
	after := snapshot()
	if after.Held != 0 || after.Paused || after.Consumed != 3 || after.LastSentAck != 4 || after.Ack != 4 || len(after.Frames) != 3 ||
		len(consumed) != 4 || consumed[1] != "first" || consumed[2] != "second" || consumed[3] != "third" {
		t.Fatal(after, consumed)
	}
}

func TestPausedGapRestoresFromLastConsumedAck(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	var seen []uint64
	s := New(Options{Observe: true, Timeout: time.Second, MaxPending: 1, Consume: func(e Event) error {
		seen = append(seen, e.Sequence)
		return nil
	}})
	defer s.Close()
	attachTest(s, &fakeConn{sent: make(chan transport.Message, 8)})
	old := s.current
	old.ready = true
	s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "recover"}
	frame := func(seq uint64) transport.Message {
		return transport.Message{Route: downRoute, Data: envelope(t, seq, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})}
	}
	if err := s.PauseConsumption(); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []uint64{1, 3, 2} {
		old.Receive(frame(seq))
	}
	before, _ := s.Observation()
	if before.Held != 3 || before.Ack != 0 || len(seen) != 0 {
		t.Fatal("暂停期间只允许收帧", before, seen)
	}
	if err := s.ResumeConsumption(t.Context(), before.Generation); err == nil {
		t.Fatal("恢复消费跳过了缺失的第 2 条下行", seen, s.Ack())
	}
	failed, _ := s.Observation()
	if failed.Connected || failed.Ack != 1 || failed.Consumed != 1 || failed.FrameCount != 3 || len(seen) != 1 {
		t.Fatal("遇缺口应保留原帧和连续消费位置", failed, seen)
	}

	next := restoreObserved(t, s, 1)
	old.Receive(frame(2))
	for _, seq := range []uint64{1, 2, 2, 3} {
		next.Receive(frame(seq))
	}
	replay, _ := s.Observation()
	if replay.Held != 4 || replay.Ack != 1 || len(seen) != 1 {
		t.Fatal("旧连接或重复回放提前推进消费", replay, seen)
	}
	if err := s.ResumeConsumption(t.Context(), replay.Generation); err != nil || s.Ack() != 3 || !slices.Equal(seen, []uint64{1, 2, 3}) {
		t.Fatal("原 SID 回放未连续去重消费", err, seen, s.Ack())
	}
}

func TestObservationDisabled(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	if _, err := s.Observation(); !errors.Is(err, ErrObservationDisabled) || !errors.Is(s.PauseConsumption(), ErrObservationDisabled) {
		t.Fatal("普通玩家意外开启观测")
	}
}

func TestObservedLimitsAndConsumptionFailure(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	msg := func(seq uint64) transport.Message {
		return transport.Message{Route: downRoute, Data: envelope(t, seq, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})}
	}
	for _, limit := range []string{"条数", "字节"} {
		t.Run(limit, func(t *testing.T) {
			s := New(Options{Observe: true})
			defer s.Close()
			attachTest(s, &fakeConn{sent: make(chan transport.Message, 4)})
			if err := s.PauseConsumption(); err != nil {
				t.Fatal(err)
			}
			// 直接预置临界计数，只发送边界两条。
			first := msg(1)
			if limit == "条数" {
				s.observation.Frames = make([]ObservedFrame, maxObservedFrames-1)
			} else {
				s.observation.Bytes = maxObservedBytes - len(first.Data)
			}
			s.current.Receive(first)
			if s.observation.Held != 1 || s.observation.Overflow {
				t.Fatal("恰好到达边界时应接纳")
			}
			s.current.Receive(msg(2))
			o, err := s.Observation()
			if err != nil || !o.Overflow || !errors.Is(s.current.err, ErrObservationFull) || o.Bytes > maxObservedBytes || len(o.Frames) > maxObservedFrames || o.Ack != 0 || o.Consumed != 0 {
				t.Fatal("超限误消费或未显式失败", err)
			}
		})
	}
	failed := errors.New("消费失败")
	s := New(Options{Observe: true, Consume: func(e Event) error {
		if e.Sequence == 2 {
			return failed
		}
		return nil
	}})
	defer s.Close()
	attachTest(s, &fakeConn{sent: make(chan transport.Message, 8)})
	if err := s.PauseConsumption(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint64{1, 1, 2, 3} {
		s.current.Receive(msg(n))
	}
	before, _ := s.Observation()
	if err := s.ResumeConsumption(context.Background(), before.Generation); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	o, _ := s.Observation()
	if len(o.Frames) != 4 || o.Consumed != 1 || o.Ack != 1 || o.Held != 0 {
		t.Fatal("消费失败后越过缺口或重复消费", o)
	}
}

func TestObservedAckSendFailure(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	s := New(Options{Observe: true})
	defer s.Close()
	failed := errors.New("发送失败")
	attachTest(s, &fakeConn{sent: make(chan transport.Message, 4), sendErr: failed})
	s.current.ready = true
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 1, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	select {
	case <-s.current.done:
	case <-time.After(time.Second):
		t.Fatal("自动 Ack 未尝试发送")
	}
	o, _ := s.Observation()
	if !errors.Is(s.current.err, failed) || o.Ack != 1 || o.AckSends != 0 || o.LastSentAck != 0 {
		t.Fatal(o, s.current.err)
	}
}

func TestCancelResumeRetainsOnlyRemainingFrames(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New(Options{Observe: true, Consume: func(e Event) error { cancel(); return nil }})
	defer s.Close()
	attachTest(s, &fakeConn{sent: make(chan transport.Message, 4)})
	if err := s.PauseConsumption(); err != nil {
		t.Fatal(err)
	}
	for n := uint64(1); n <= 2; n++ {
		s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, n, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	}
	o, _ := s.Observation()
	if err := s.ResumeConsumption(ctx, o.Generation); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	o, _ = s.Observation()
	if !o.Paused || o.Held != 1 || o.Ack != 1 || o.Consumed != 1 {
		t.Fatal(o)
	}
	if err := s.ResumeConsumption(context.Background(), o.Generation); err != nil || s.Ack() != 2 {
		t.Fatal(err, s.Ack())
	}
}

func TestObservedDisconnectSource(t *testing.T) {
	for _, source := range []string{"transport", "rejected", "local", "old"} {
		t.Run(source, func(t *testing.T) {
			s := New(Options{Observe: true, Timeout: time.Second, MaxPending: 2})
			defer s.Close()
			attachTest(s, &fakeConn{})
			link := s.current
			switch source {
			case "rejected":
				link.Receive(transport.Message{Route: rejected})
			case "local":
				if err := s.Disconnect(); err != nil {
					t.Fatal(err)
				}
			case "old":
				attachTest(s, &fakeConn{})
				link.Receive(transport.Message{Route: rejected})
			}
			link.Disconnected(ErrDisconnected)
			o, err := s.Observation()
			if err != nil || o.TransportClosed != (source == "transport") || (o.Rejections == 1) != (source == "rejected") || o.Connected != (source == "old") {
				t.Fatal(o, err)
			}
		})
	}
}
