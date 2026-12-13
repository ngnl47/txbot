package session

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

func envelope(t *testing.T, seq uint64, route, request int32, name string, value any) []byte {
	t.Helper()
	b, err := cmd.EncodeBONCommand(name, value)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := packet.PackMessage(route, request, b)
	if err != nil {
		t.Fatal(err)
	}
	defer frame.Release()
	out := make([]byte, 8+frame.Len())
	binary.BigEndian.PutUint64(out, seq)
	copy(out[8:], frame.Bytes())
	return out
}
func TestResponseCorrelationAndConsumedAck(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	count := 0
	s := New(Options{MaxPending: 8, Timeout: time.Second, Consume: func(Event) error { count++; return nil }})
	c := &fakeConn{sent: make(chan transport.Message, 16)}
	attachTest(s, c)
	s.current.ready = true
	defer s.Close()
	done := make(chan error, 1)
	go func() {
		v, err := s.Call(context.Background(), "System_Ping", &cmd.System_Ping{ProbeID: 7})
		if err == nil && v.(*cmd.System_Pong).ProbeID != 7 {
			err = errors.New("wrong Pong")
		}
		done <- err
	}()
	request := <-c.sent
	payload := envelope(t, 1, request.Route, request.Seq, "System_Pong", &cmd.System_Pong{ProbeID: 7})
	s.current.Receive(transport.Message{Route: downRoute, Data: payload})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.current.Receive(transport.Message{Route: downRoute, Data: payload})
	if count != 1 || s.Ack() != 1 {
		t.Fatal("重复下行或确认错误", count, s.Ack())
	}
	s.opts.Consume = func(Event) error { return errors.New("consumer failed") }
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	if s.Ack() != 1 {
		t.Fatal("消费失败仍确认")
	}
}

func TestDownlinkGapRejectsCorrelatedResponse(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	s := New(Options{Timeout: time.Second, MaxPending: 1, Consume: func(Event) error {
		t.Fatal("跳号响应不应交给业务")
		return nil
	}})
	defer s.Close()
	c := &fakeConn{sent: make(chan transport.Message, 4)}
	attachTest(s, c)
	s.current.ready = true
	updates := make(chan Update, 2)
	if err := s.Submit(t.Context(), "Bag_Get", &cmd.Bag_Get{}, func(e Update) { updates <- e }); err != nil {
		t.Fatal(err)
	}
	request := <-c.sent
	// 请求序号匹配，但同一 SID 的第 1 条下行尚未消费。
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, request.Route, request.Seq, "Bag_GetResp", &cmd.Bag_GetResp{})})
	if e := awaitUpdate(t, updates, Completed); e.Err == nil || e.Value != nil || s.Ack() != 0 {
		t.Fatal("跳号响应完成了请求或推进了 Ack", e, s.Ack())
	}
}

// 单向请求在本地发送返回后释放在途槽。错误携带原请求序号，不能结束其后的查询。
func TestSendOneWayAndIndependentEvents(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	var events []Event
	s := New(Options{Timeout: time.Second, MaxPending: 1, Consume: func(e Event) error {
		events = append(events, e)
		return nil
	}})
	c := &fakeConn{sent: make(chan transport.Message, 16)}
	attachTest(s, c)
	s.current.ready = true
	defer s.Close()
	ctx := context.Background()
	if _, err := s.Send(ctx, "Bag_Get", &cmd.Bag_Get{}); err == nil {
		t.Fatal("有响应的请求不能走单向发送")
	}
	if _, err := s.Call(ctx, "PVP_Act", &cmd.PVP_Act{}); err == nil {
		t.Fatal("无关联响应不能等待 Call")
	}
	first, err := s.Send(ctx, "FightRoom_Act", &cmd.FightRoom_Act{RoomId: 7})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Send(ctx, "PVP_Act", &cmd.PVP_Act{RoomId: 8})
	if err != nil {
		t.Fatal(err)
	}
	if first <= 0 || second != first+1 || len(events) != 0 || s.Ack() != 0 {
		t.Fatal(first, second, events, s.Ack())
	}
	updates := make(chan Update, 2)
	if err := s.Submit(ctx, "FightRoom_Current", &cmd.FightRoom_Current{}, func(e Update) { updates <- e }); err != nil {
		t.Fatal(err)
	}
	awaitUpdate(t, updates, SendReturned)
	for i, name := range []string{"FightRoom_Act", "PVP_Act", "FightRoom_Current"} {
		m := <-c.sent
		if m.Seq != first+int32(i) || m.Route != cmd.CmdDescriptors[name].RouteID {
			t.Fatal(name, m)
		}
	}
	down := func(seq uint64, req int32, name string, body any) {
		s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, seq, cmd.CmdDescriptors[name].RouteID, req, name, body)})
	}
	down(1, 0, "GlobalNotify", &cmd.GlobalNotify{Num: 7})
	for i := 0; i < 2; i++ {
		down(2, second, "System_Error", &cmd.System_Error{Code: 500, Message: "wrong room"})
	}
	if len(events) != 2 || s.Ack() != 2 {
		t.Fatal(events, s.Ack())
	}
	if e := events[0]; e.Name != "GlobalNotify" || e.RequestSeq != 0 || e.Value.(*cmd.GlobalNotify).Num != 7 {
		t.Fatal("独立通知被误作请求响应", e)
	}
	if e := events[1]; e.Name != "System_Error" || e.RequestSeq != second || e.Sequence != 2 || e.Value.(*cmd.System_Error).Code != 500 {
		t.Fatal("业务拒绝未保留原请求和下行序号", e)
	}
	current := &cmd.FightRoom_CurrentResp{Status: "fighting", RoomId: 7, State: &cmd.FightRoom_State{RoomId: 7, Actions: 1}}
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 3, cmd.CmdDescriptors["FightRoom_Current"].RouteID, second+1, "FightRoom_CurrentResp", current)})
	if e := awaitUpdate(t, updates, Completed); e.Err != nil || e.Value == nil {
		t.Fatal(e)
	} else if got := e.Value.(*cmd.FightRoom_CurrentResp).State; got == nil || got.RoomId != 7 || got.Actions != 1 || s.Ack() != 3 {
		t.Fatal("未从目标房间的查询响应确认操作", got, s.Ack())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for len(c.sent) > 0 {
		if m := <-c.sent; m.Route != ackRoute {
			t.Fatal("重复发送", m)
		}
	}
}

func TestOneWayErrorBeforeSendReturns(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	var event Event
	s := New(Options{Timeout: time.Second, MaxPending: 1, Consume: func(e Event) error { event = e; return nil }})
	c := &blockedSend{entered: make(chan transport.Message, 4), release: make(chan struct{})}
	attachTest(s, c)
	s.current.ready = true
	defer s.Close()
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		_, err := s.Send(context.Background(), "PVP_Act", &cmd.PVP_Act{RoomId: 7})
		done <- err
	}()
	m := <-c.entered
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 1, cmd.CmdDescriptors["System_Error"].RouteID, m.Seq, "System_Error", &cmd.System_Error{Code: 500})})
	if event.RequestSeq != m.Seq || event.Name != "System_Error" || s.Ack() != 1 {
		t.Fatal(event, s.Ack())
	}
	if _, err := s.Send(context.Background(), "PVP_Act", &cmd.PVP_Act{RoomId: 7}); !errors.Is(err, ErrPendingFull) {
		t.Fatal("独立错误不能释放正在发送的槽", err)
	}
	c.Close()
	if err := <-done; err != nil {
		t.Fatal("单向操作应独立报告本地发送结果", err)
	}
}
