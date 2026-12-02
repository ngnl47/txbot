package session

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

type blockedSend struct {
	entered chan transport.Message
	release chan struct{}
	once    sync.Once
}

func (c *blockedSend) Send(m transport.Message) error { c.entered <- m; <-c.release; return nil }
func (c *blockedSend) Close() error                   { c.once.Do(func() { close(c.release) }); return nil }
func awaitUpdate(t *testing.T, ch <-chan Update, phase Phase) Update {
	t.Helper()
	for {
		select {
		case e := <-ch:
			if e.Phase == phase {
				return e
			}
		case <-time.After(time.Second):
			t.Fatal("等待事件超时")
			return Update{}
		}
	}
}
func TestSubmitBlockedSendIsolationAndCancel(t *testing.T) {
	a := New(Options{MaxPending: 2, Timeout: time.Second})
	b := New(Options{MaxPending: 2, Timeout: time.Second})
	ca := &blockedSend{entered: make(chan transport.Message, 4), release: make(chan struct{})}
	cb := &fakeConn{sent: make(chan transport.Message, 8)}
	attachTest(a, ca)
	attachTest(b, cb)
	a.current.ready = true
	b.current.ready = true
	defer a.Close()
	defer b.Close()
	defer ca.Close()
	ea, eb := make(chan Update, 8), make(chan Update, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.Submit(ctx, "Bag_Get", &cmd.Bag_Get{}, func(e Update) { ea <- e }); err != nil {
		t.Fatal(err)
	}
	<-ca.entered
	if err := b.Submit(context.Background(), "Bag_Get", &cmd.Bag_Get{}, func(e Update) { eb <- e }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cb.sent:
	case <-time.After(time.Second):
		t.Fatal("A 阻塞了 B 的发送")
	}
	cancel()
	e := awaitUpdate(t, ea, Completed)
	if !errors.Is(e.Err, context.Canceled) || !e.Attempted {
		t.Fatal(e)
	}
	if err := a.Submit(context.Background(), "Bag_Get", nil, func(e Update) { ea <- e }); err != nil {
		t.Fatal(err)
	}
	if err := a.Submit(context.Background(), "Bag_Get", nil, func(e Update) { ea <- e }); err != nil {
		t.Fatal(err)
	}
	if err := a.Submit(context.Background(), "Bag_Get", nil, func(e Update) { ea <- e }); !errors.Is(err, ErrPendingFull) {
		t.Fatal(err)
	}
}

func TestSubmitOrderQueuedCancellationAndCompletion(t *testing.T) {
	s := New(Options{MaxPending: 3, Timeout: time.Second})
	c := &blockedSend{entered: make(chan transport.Message, 8), release: make(chan struct{})}
	attachTest(s, c)
	s.current.ready = true
	defer s.Close()
	defer c.Close()
	events := make(chan Update, 20)
	observe := func(e Update) { events <- e }
	if err := s.Submit(context.Background(), "Bag_Get", nil, observe); err != nil {
		t.Fatal(err)
	}
	first := <-c.entered
	ctx, cancel := context.WithCancel(context.Background())
	if err := s.Submit(ctx, "Bag_Get", nil, observe); err != nil {
		t.Fatal(err)
	}
	cancel()
	e := awaitUpdate(t, events, Completed)
	if e.Attempted || !errors.Is(e.Err, context.Canceled) {
		t.Fatal(e)
	}
	if err := s.Submit(context.Background(), "Bag_Get", nil, observe); err != nil {
		t.Fatal(err)
	}
	c.Close()
	next := <-c.entered
	if next.Seq != first.Seq+2 {
		t.Fatal("取消请求被发送或顺序错误", first, next)
	}
	// 正常响应与消费 Ack 仍经过原接收路径。
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 1, first.Route, first.Seq, "Bag_GetResp", &cmd.Bag_GetResp{})})
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, next.Route, next.Seq, "Bag_GetResp", &cmd.Bag_GetResp{})})
	for i := 0; i < 2; i++ {
		e = awaitUpdate(t, events, Completed)
		if e.Err != nil {
			t.Fatal(e)
		}
	}
	if s.Ack() != 2 {
		t.Fatal("未按消费推进 Ack")
	}
	// 重复 SID 下行不能再完成旧请求。
	s.current.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, next.Route, next.Seq, "Bag_GetResp", &cmd.Bag_GetResp{})})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for len(events) > 0 {
		if e = <-events; e.Phase == Completed {
			t.Fatal("重复完成", e)
		}
	}
}

func TestCloseInterruptsBlockedSend(t *testing.T) {
	s := New(Options{MaxPending: 1, Timeout: time.Second})
	c := &blockedSend{entered: make(chan transport.Message, 2), release: make(chan struct{})}
	attachTest(s, c)
	s.current.ready = true
	defer c.Close()
	defer s.Close()
	events := make(chan Update, 4)
	if err := s.Submit(context.Background(), "Bag_Get", nil, func(e Update) { events <- e }); err != nil {
		t.Fatal(err)
	}
	<-c.entered
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		c.Close()
		<-done
		t.Fatal("Close 等待 Send，未先关闭底层连接")
	}
	e := awaitUpdate(t, events, Completed)
	if e.Err == nil {
		t.Fatal("关闭不能算成功")
	}
	if len(s.outgoing) != 0 {
		t.Fatal("关闭后仍保留待发正文")
	}
}
