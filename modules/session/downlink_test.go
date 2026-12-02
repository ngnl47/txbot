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
