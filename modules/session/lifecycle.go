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

func (a *attachment) Disconnected(err error) {
	s := a.session
	s.mu.Lock()
	defer s.mu.Unlock()
	// 本地关闭和协议拒绝先使接入失效，不能计为准备期间的传输断链。
	if s.current == a && !s.closed && a.err == nil && s.observation != nil {
		s.observation.TransportClosed = true
	}
	a.failLocked(errors.Join(ErrDisconnected, err))
}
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
	if s := a.session; s.current == a && s.observation != nil {
		s.observation.Held = 0
	}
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

// RoleReady 只报告本地当前接入是否可用。短断后保留的 SID 不代表角色仍在线。
func (s *Session) RoleReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.current != nil && s.current.ready
}

func (s *Session) Connect(ctx context.Context, d transport.Dialer, url, ticket string) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	existing := s.current != nil || s.role.SessionID != 0
	s.mu.Unlock()
	if existing {
		return errors.New("already connected; use Restore after disconnect")
	}
	return s.open(ctx, d, url, ticket, false)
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
	return s.open(ctx, d, url, role.RecoveryCredential, true)
}

// Logout 在线时使用当前连接，离线时仅携原凭据登出。保留原身份供验证服务端撤销结果。
func (s *Session) Logout(ctx context.Context, d transport.Dialer, url string) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	a, role := s.current, s.role
	online := a != nil && a.err == nil && a.ready
	if online {
		// 登出期间停止接纳新的业务上行与自动 Ack。
		a.ready = false
	}
	s.mu.Unlock()
	if role.SessionID == 0 {
		return errors.New("尚未进入角色会话")
	}
	body := map[string]string{}
	if !online {
		if err := s.disconnect(); err != nil {
			return err
		}
		if err := s.dial(ctx, d, url); err != nil {
			return err
		}
		body["token"] = role.RecoveryCredential
	}
	_, err := s.control(ctx, logoutRoute, loggedOutRoute, body)
	return errors.Join(err, s.disconnect())
}

func (s *Session) dial(ctx context.Context, d transport.Dialer, url string) error {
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
	if o := s.observation; o != nil {
		*o = Observation{Generation: observationGeneration.Add(1), Paused: o.Paused}
	}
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
	return nil
}

func (s *Session) open(ctx context.Context, d transport.Dialer, url, token string, restore bool) error {
	if err := s.dial(ctx, d, url); err != nil {
		return err
	}
	a := s.current
	route, want := accountOpen, accountReady
	var ack uint64
	if restore {
		route, want = restoreRoute, roleReady
		// dial 已等旧连接的消费退出，此时再取最后成功提交的 Ack。
		s.mu.Lock()
		ack = s.ack
		if s.observation != nil {
			s.observation.RestoreAck = ack
		}
		s.mu.Unlock()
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
