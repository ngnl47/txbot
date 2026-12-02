package session

import (
	"context"
	"errors"
	"sync"

	"github.com/ngnl47/txbot/modules/transport"
)

var ErrDisconnected = errors.New("session connection unavailable")

const restoreRoute int32 = 414

// attachment 是一次物理接入的身份；所有可变字段由 session.mu 保护。
type attachment struct {
	session   *Session
	conn      transport.Connection
	ready     bool
	done      chan struct{}
	err       error
	closeOnce sync.Once
	closeErr  error
}

func (a *attachment) Disconnected(err error) { a.fail(err) }
func (a *attachment) fail(err error) {
	s := a.session
	s.mu.Lock()
	defer s.mu.Unlock()
	a.failLocked(err)
}
func (a *attachment) failLocked(err error) {
	if a.err != nil {
		return
	}
	a.err = err
	a.ready = false
	close(a.done)
	for seq, p := range a.session.pending {
		if p.link == a {
			delete(a.session.pending, seq)
		}
	}
}
func (a *attachment) close() error {
	a.closeOnce.Do(func() {
		if a.conn != nil {
			a.closeErr = a.conn.Close()
		}
	})
	return a.closeErr
}
func (s *Session) Role() Role { s.mu.Lock(); defer s.mu.Unlock(); return s.role }

func (s *Session) Connect(ctx context.Context, d transport.Dialer, url, ticket string) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	existing := s.current != nil || s.role.SessionID != 0
	s.mu.Unlock()
	if existing {
		return errors.New("already connected; use Restore after disconnect")
	}
	return s.open(ctx, d, url, ticket, 0, false)
}

// Restore 仅恢复原 SID；拒绝时交给调用方决定新登录，不重投业务请求。
func (s *Session) Restore(ctx context.Context, d transport.Dialer, url string) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	role, a := s.role, s.current
	active := a != nil && a.err == nil
	s.mu.Unlock()
	if role.SessionID == 0 || role.RecoveryCredential == "" {
		return errors.New("no recovery credential")
	}
	if active {
		return errors.New("connection still active")
	}
	if a != nil {
		if err := a.close(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	ack := s.ack
	s.mu.Unlock()
	return s.open(ctx, d, url, role.RecoveryCredential, ack, true)
}
func (s *Session) open(ctx context.Context, d transport.Dialer, url, token string, ack uint64, restore bool) error {
	s.send.Lock()
	s.receive.Lock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.receive.Unlock()
		s.send.Unlock()
		return ErrClosed
	}
	a := &attachment{session: s, done: make(chan struct{})}
	s.current = a
	s.mu.Unlock()
	s.receive.Unlock()
	s.send.Unlock()
	conn, err := d.Dial(ctx, url, a)
	if err != nil {
		a.fail(err)
		return err
	}
	s.mu.Lock()
	a.conn = conn
	closed := s.closed
	failed := a.err
	s.mu.Unlock()
	if closed || failed != nil {
		a.fail(ErrClosed)
		_ = a.close()
		if failed != nil {
			return failed
		}
		return ErrClosed
	}
	route, want := accountOpen, accountReady
	if restore {
		route, want = restoreRoute, roleReady
	}
	value, err := s.control(ctx, route, want, map[string]any{"token": token, "ack": ack})
	if err == nil && restore {
		if len(value.([]byte)) != 0 {
			err = errors.New("restore Ready must be empty")
		} else {
			s.mu.Lock()
			if a.err != nil {
				err = a.err
			} else {
				a.ready = true
			}
			s.mu.Unlock()
		}
	}
	if err != nil {
		a.fail(err)
		return errors.Join(err, a.close())
	}
	select {
	case s.ackWake <- struct{}{}:
	default:
	}
	return nil
}

// Disconnect 结束当前接入，保留 SID、凭据、Ack 和递增请求序号。
func (s *Session) Disconnect() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	return s.disconnect()
}
func (s *Session) disconnect() error {
	// 先结束接入，再关闭底层连接；不能持有发送锁等待 Close 来解除 Send。
	s.receive.Lock()
	s.mu.Lock()
	a := s.current
	if a != nil {
		a.failLocked(ErrDisconnected)
	}
	s.mu.Unlock()
	s.receive.Unlock()
	var err error
	if a != nil {
		err = a.close()
	}
	// 旧发送和 Ack 返回后才允许后续 Restore 切换接入。
	s.send.Lock()
	s.send.Unlock()
	return err
}

// Close 结束整个客户端会话对象；之后不能恢复，不发送业务 Logout。
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.stop)
		s.mu.Unlock()
		s.lifecycle.Lock()
		s.closeErr = s.disconnect()
		s.lifecycle.Unlock()
		s.pump.Wait()
	})
	return s.closeErr
}
