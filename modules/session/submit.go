package session

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

type Phase string

const (
	SendReturned Phase = "send_returned"
	Completed    Phase = "completed"
)

// Update 是本地发送返回或请求终态。响应可能先于 Send 返回，两种事件不能相加为完成数。
// Attempted 仅表示已经调用 Due Push；出错/取消不证明远端未执行。
type Update struct {
	Phase                    Phase
	Seq                      int32
	Started, SendStarted, At time.Time
	Attempted                bool
	Value                    any
	Err                      error
}
type sendResult struct {
	err error
	at  time.Time
}

// Submit 编码并有界入队，不等待 Send 或响应；返回错误表示未接纳且不会回调。
// update 可由发送与完成协程并发调用，必须短时、非阻塞，不同步关闭会话。
// 成功提交恰有一次 Completed；已进入 Send 时另有一次 SendReturned，不重投。
func (s *Session) Submit(ctx context.Context, name string, body any, update func(Update)) error {
	return s.submitCommand(ctx, name, body, false, update)
}

func (s *Session) submitCommand(ctx context.Context, name string, body any, oneWay bool, update func(Update)) error {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return err
	}
	d, ok := cmd.CmdDescriptors[name]
	if !ok || d.Kind != cmd.CmdKindRequest || (d.LinkedResponse == "") != oneWay {
		if oneWay {
			return fmt.Errorf("非单向请求: %s", name)
		}
		return fmt.Errorf("not a call command: %s", name)
	}
	b, err := cmd.EncodeBONCommand(name, body)
	if err != nil {
		return err
	}
	return s.submit(ctx, transport.Message{Route: d.RouteID, Data: b}, d.RouteID, d.LinkedResponse, true, start, update)
}
func (s *Session) submit(parent context.Context, m transport.Message, want int32, name string, business bool, start time.Time, update func(Update)) error {
	if update == nil {
		return errors.New("需要完成回调")
	}
	ctx, cancel := context.WithDeadline(parent, start.Add(s.opts.Timeout))
	s.mu.Lock()
	fail := func(err error) error { s.mu.Unlock(); cancel(); return err }
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if s.closed {
		return fail(ErrClosed)
	}
	a := s.current
	if a == nil || a.conn == nil || a.err != nil || business && !a.ready {
		return fail(ErrDisconnected)
	}
	// 超时后队列仍可能持有尚未取出的记录；同时限制 pending 与物理待发送槽。
	if len(s.pending) >= s.opts.MaxPending || len(s.outgoing) >= cap(s.outgoing) {
		return fail(ErrPendingFull)
	}
	if business {
		if s.seq == math.MaxInt32 {
			return fail(errors.New("request sequence exhausted"))
		}
		s.seq++
		m.Seq = s.seq
	}
	if s.pending[m.Seq] != nil {
		return fail(errors.New("control request already pending"))
	}
	p := &pending{route: want, name: name, link: a, ctx: ctx, cancel: cancel, message: m, started: start, sent: make(chan sendResult, 1), update: update}
	// 控制请求有固定响应路由，业务请求按生成声明决定是否等待关联响应。
	if !business || name != "" {
		p.result = make(chan result, 1)
	}
	s.pending[m.Seq] = p
	s.outgoing <- p
	s.pump.Add(1)
	go s.waitRequest(p)
	s.mu.Unlock()
	return nil
}
func (s *Session) sendLoop() {
	defer s.pump.Done()
	// Close 后不让已取消的待发正文继续被会话对象引用。
	defer func() {
		for {
			select {
			case <-s.outgoing:
			default:
				return
			}
		}
	}()
	for {
		select {
		case <-s.stop:
			return
		case p := <-s.outgoing:
			s.send.Lock()
			s.mu.Lock()
			valid := !s.closed && s.pending[p.message.Seq] == p && p.ctx.Err() == nil && s.current == p.link && p.link.err == nil
			if !valid {
				s.mu.Unlock()
				s.send.Unlock()
				continue
			}
			p.attempted = true
			if o := s.observation; o != nil {
				if p.message.Seq != 0 {
					o.UpAttempts++
					o.LastRequestSeq = p.message.Seq
				} else if p.message.Route == accountRequest {
					if p.route == roleReady {
						o.SelectAttempts++
					} else {
						o.CreateAttempts++
					}
				} else if p.message.Route == restoreRoute {
					o.RestoreAttempts++
				}
			}
			p.sendStarted = time.Now()
			event := Update{Phase: SendReturned, Seq: p.message.Seq, Started: p.started, SendStarted: p.sendStarted, Attempted: true}
			s.mu.Unlock()
			err := p.link.conn.Send(p.message)
			event.At = time.Now()
			event.Err = err
			s.send.Unlock()
			p.sent <- sendResult{err, event.At}
			p.update(event)
		}
	}
}
func (s *Session) waitRequest(p *pending) {
	defer s.pump.Done()
	defer p.cancel()
	var value any
	var err error
	var at time.Time
	var received bool
wait:
	for {
		select {
		case r := <-p.result:
			value, err, at, received = r.value, r.err, r.at, true
			break wait
		case sent := <-p.sent:
			if sent.err != nil || p.result == nil {
				err, at = sent.err, sent.at
				received = sent.err == nil
				break wait
			}
		case <-p.ctx.Done():
			err = p.ctx.Err()
			break wait
		case <-p.link.done:
			// Gate 发出 LoggedOut 后随即断开，已经入队的确认优先于随后到达的断链事件。
			if p.route == loggedOutRoute {
				select {
				case r := <-p.result:
					value, err, at, received = r.value, r.err, r.at, true
					break wait
				default:
				}
			}
			s.mu.Lock()
			err = p.link.err
			s.mu.Unlock()
			break wait
		case <-s.stop:
			err = ErrClosed
			break wait
		}
	}
	if deadline, ok := p.ctx.Deadline(); ok && received && !at.Before(deadline) {
		value, err = nil, context.DeadlineExceeded
	}
	if at.IsZero() {
		at = time.Now()
	}
	s.mu.Lock()
	if s.pending[p.message.Seq] == p {
		delete(s.pending, p.message.Seq)
	}
	event := Update{Phase: Completed, Seq: p.message.Seq, Started: p.started, SendStarted: p.sendStarted, At: at, Attempted: p.attempted, Value: value, Err: err}
	s.mu.Unlock()
	p.update(event)
}
