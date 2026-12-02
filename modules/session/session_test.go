package session

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngnl47/txbot/modules/transport"
)

type fakeConn struct {
	sent   chan transport.Message
	closes atomic.Int32
}

func (c *fakeConn) Send(m transport.Message) error { c.sent <- m; return nil }
func (c *fakeConn) Close() error                   { c.closes.Add(1); return nil }

func TestCanceledRequestIsNotRetried(t *testing.T) {
	c := &fakeConn{sent: make(chan transport.Message, 8)}
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	attachTest(s, c)
	s.current.ready = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Call(ctx, "Bag_Get", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(c.sent) != 0 {
		t.Fatal("已取消请求不应发送")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCloseReleasesPending(t *testing.T) {
	c := &fakeConn{sent: make(chan transport.Message, 8)}
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	attachTest(s, c)
	s.current.ready = true
	done := make(chan error, 1)
	go func() { _, err := s.Call(context.Background(), "Bag_Get", nil); done <- err }()
	<-c.sent
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("关闭应结束等待")
		}
	case <-time.After(time.Second):
		t.Fatal("未释放等待")
	}
}

func TestPendingLimitAndTimeout(t *testing.T) {
	c := &fakeConn{sent: make(chan transport.Message, 8)}
	s := New(Options{MaxPending: 1, Timeout: 30 * time.Millisecond})
	attachTest(s, c)
	s.current.ready = true
	defer s.Close()
	done := make(chan error, 1)
	go func() { _, err := s.Call(context.Background(), "Bag_Get", nil); done <- err }()
	<-c.sent
	if _, err := s.Call(context.Background(), "Bag_Get", nil); !errors.Is(err, ErrPendingFull) {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if len(c.sent) != 0 {
		t.Fatal("超时不允许重投")
	}
	s.mu.Lock()
	count := len(s.pending)
	s.mu.Unlock()
	if count != 0 {
		t.Fatal("超时未释放请求")
	}
}

func TestSessionsDoNotShareAdmission(t *testing.T) {
	a, b := New(Options{MaxPending: 1, Timeout: time.Second}), New(Options{MaxPending: 1, Timeout: time.Second})
	ca, cb := &fakeConn{sent: make(chan transport.Message, 8)}, &fakeConn{sent: make(chan transport.Message, 8)}
	attachTest(a, ca)
	attachTest(b, cb)
	a.current.ready = true
	b.current.ready = true
	done := make(chan error, 2)
	go func() { _, err := a.Call(context.Background(), "Bag_Get", nil); done <- err }()
	<-ca.sent
	go func() { _, err := b.Call(context.Background(), "Bag_Get", nil); done <- err }()
	select {
	case <-cb.sent:
	case <-time.After(time.Second):
		t.Fatal("A 的等待阻塞了 B")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	<-done
}

func TestControlOwnsBytesAndRejectionReleasesWait(t *testing.T) {
	c := &fakeConn{sent: make(chan transport.Message, 8)}
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	attachTest(s, c)
	defer s.Close()
	resultCh := make(chan result, 1)
	go func() {
		v, err := s.control(context.Background(), accountOpen, accountReady, map[string]string{"token": "ticket"})
		resultCh <- result{value: v, err: err}
	}()
	<-c.sent
	body := []byte("ready")
	s.current.Receive(transport.Message{Route: accountReady, Data: body})
	body[0] = 'X'
	r := <-resultCh
	if r.err != nil || string(r.value.([]byte)) != "ready" {
		t.Fatal("控制响应未持有独立字节", r)
	}
	go func() {
		v, err := s.control(context.Background(), accountRequest, roleReady, map[string]string{"op": "RoleLogin"})
		resultCh <- result{value: v, err: err}
	}()
	<-c.sent
	s.current.Receive(transport.Message{Route: rejected, Data: []byte("rejected")})
	select {
	case r := <-resultCh:
		if r.err == nil {
			t.Fatal("拒绝应释放请求")
		}
	case <-time.After(time.Second):
		t.Fatal("拒绝未结束等待")
	}
}

func attachTest(s *Session, c transport.Connection) {
	s.current = &attachment{session: s, conn: c, done: make(chan struct{})}
}
