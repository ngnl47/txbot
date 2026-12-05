package battle

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

var ErrClosed = errors.New("battle: closed")
var ErrDisconnected = errors.New("battle: disconnected")
var ErrBusy = errors.New("battle: operation in progress")

// Event 是战斗连接原始业务事件；没有大厅累计 Ack，也不代表已经执行战斗帧。
type Event struct {
	Name  string
	Value any
}

// Consume 必须短时同步消费，不在回调内发送、重连或关闭会话。
type Options struct {
	Timeout time.Duration
	Consume func(Event) error
}

// Controls 的一次性操作仅提供 Code；玩家核心分配整局不复用的 CommandID。
type Controls struct {
	MoveX    int32   `json:"moveX"`
	MoveY    int32   `json:"moveY"`
	Commands []int32 `json:"commands"`
}
type response struct {
	value any
	err   error
	at    time.Time
}
type pending struct {
	seq    int32
	name   string
	result chan response
}
type attachment struct {
	s    *Session
	conn transport.Connection
	done chan struct{}
	err  error
}

// Session 每玩家只接纳一个同步战斗操作，不创建无界发送队列或逐请求后台任务。
// 大厅仍使用原有异步 session；战斗通知与请求关联复用 transport，不复制 SID 状态机。
type Session struct {
	network                          transport.Dialer
	opts                             Options
	epoch                            time.Time
	mu                               sync.Mutex
	active                           *attachment
	waiting                          *pending
	roomID                           int64
	ready, closed, busy              bool
	seq, inputSeq, commandID, sealed int32
	observedAt                       time.Time
	frames                           frameBuffer
	generation                       uint64
	established                      bool
	changed                          chan struct{}
	clock                            clock
	work                             sync.WaitGroup
	closeOnce                        sync.Once
	closeErr                         error
}

func New(n transport.Dialer, o Options) *Session {
	return &Session{network: n, opts: o, epoch: time.Now(), changed: make(chan struct{})}
}
func (s *Session) begin(ctx context.Context) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.closed {
		return nil, ErrClosed
	}
	if s.busy {
		return nil, ErrBusy
	}
	s.busy = true
	s.work.Add(1)
	return func() { s.mu.Lock(); s.busy = false; s.mu.Unlock(); s.work.Done() }, nil
}
func (a *attachment) failLocked(err error) {
	if a.err == nil {
		a.err = err
		close(a.done)
		a.s.clock = clock{}
		a.s.ready = false
		a.s.signalLocked()
	}
}
func (a *attachment) Disconnected(err error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == a {
		a.failLocked(err)
	}
}

// Connect 使用房间凭据建立新的物理连接；合并本地与服务器 CommandID 上界，清空校准和 InputSeq。
func (s *Session) Connect(ctx context.Context, access cmd.FightRoom_AccessResp, resume bool) (*cmd.FightRoom_State, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	s.mu.Lock()
	if resume && (!s.established || s.roomID != access.RoomId) {
		s.mu.Unlock()
		return nil, ErrFrameRecovery
	}
	timeline := ""
	executed := int32(0)
	if resume {
		timeline = s.frames.timeline
		executed = s.frames.executed
	}
	s.frames = newFrames(access.RoomId, timeline, executed)
	s.established = resume
	s.generation++
	old := s.active
	if old != nil {
		old.failLocked(ErrDisconnected)
	}
	s.roomID = access.RoomId
	s.ready = false
	s.clock = clock{}
	s.sealed = 0
	s.observedAt = time.Time{}
	s.inputSeq = 0
	a := &attachment{s: s, done: make(chan struct{})}
	s.active = a
	s.mu.Unlock()
	if old != nil && old.conn != nil {
		if err = old.conn.Close(); err != nil {
			return nil, err
		}
	}
	n, err := s.network.Dial(ctx, access.Endpoint, a)
	s.mu.Lock()
	if err == nil && (s.closed || a.err != nil) {
		err = ErrDisconnected
	}
	if err != nil {
		a.failLocked(err)
		s.mu.Unlock()
		if n != nil {
			_ = n.Close()
		}
		return nil, err
	}
	a.conn = n
	s.mu.Unlock()
	name := "PVP_Connect"
	var body any = &cmd.PVP_Connect{RoomId: access.RoomId, Ticket: access.Ticket}
	if resume {
		name = "PVP_Resume"
		body = &cmd.PVP_Resume{RoomId: access.RoomId, Ticket: access.Ticket, TimelineID: timeline, ExecutedFrame: executed}
	}
	rs, sentAt, err := s.request(ctx, name, body)
	if err != nil {
		a.Disconnected(err)
		_ = n.Close()
		return nil, err
	}
	var state cmd.FightRoom_State
	var recovery, commandID int32
	var responseTimeline string
	switch r := rs.value.(type) {
	case *cmd.PVP_ConnectResp:
		state = r.State
		recovery = r.RecoveryFrame
		commandID = r.CommandID
		responseTimeline = r.TimelineID
	case *cmd.PVP_ResumeResp:
		state = r.State
		recovery = r.RecoveryFrame
		commandID = r.CommandID
		responseTimeline = r.TimelineID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || a.err != nil {
		return nil, ErrDisconnected
	}
	if state.RoomId != access.RoomId || state.Ended || responseTimeline == "" || (s.frames.timeline != "" && s.frames.timeline != responseTimeline) || recovery < executed || recovery != state.Frame {
		a.failLocked(ErrDisconnected)
		return nil, ErrDisconnected
	}
	s.commandID = max(s.commandID, commandID)
	s.frames.timeline = responseTimeline
	s.frames.boundary = recovery
	s.established = true
	s.ready = true
	s.signalLocked()
	s.observeWatermark(state.Frame, sentAt, true)
	return &state, nil
}

// request 在调用原生发送前记录 c1，接收回调入口记录 c4；取消后迟到响应不参与校准。
func (s *Session) request(parent context.Context, name string, body any) (response, time.Time, error) {
	b, err := cmd.EncodeBONCommand(name, body)
	if err != nil {
		return response{}, time.Time{}, err
	}
	d := cmd.CmdDescriptors[name]
	ctx, cancel := context.WithTimeout(parent, s.opts.Timeout)
	defer cancel()
	s.mu.Lock()
	a := s.active
	if s.closed || a == nil || a.err != nil || a.conn == nil {
		s.mu.Unlock()
		return response{}, time.Time{}, ErrDisconnected
	}
	if err = ctx.Err(); err != nil {
		s.mu.Unlock()
		return response{}, time.Time{}, err
	}
	if s.seq == math.MaxInt32 {
		s.mu.Unlock()
		return response{}, time.Time{}, errors.New("battle: sequence exhausted")
	}
	s.seq++
	p := &pending{seq: s.seq, name: d.LinkedResponse, result: make(chan response, 1)}
	s.waiting = p
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.waiting == p {
			s.waiting = nil
		}
		s.mu.Unlock()
	}()
	c1 := time.Now()
	if err = a.conn.Send(transport.Message{Route: d.RouteID, Seq: p.seq, Data: b}); err != nil {
		return response{}, c1, err
	}
	select {
	case r := <-p.result:
		if deadline, _ := ctx.Deadline(); !r.at.Before(deadline) {
			return response{}, c1, context.DeadlineExceeded
		}
		if ctx.Err() != nil {
			return response{}, c1, ctx.Err()
		}
		return r, c1, r.err
	case <-ctx.Done():
		return response{}, c1, ctx.Err()
	case <-a.done:
		s.mu.Lock()
		err = a.err
		s.mu.Unlock()
		return response{}, c1, err
	}
}
func (s *Session) Probe(ctx context.Context) (Timing, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return Timing{}, err
	}
	defer end()
	s.mu.Lock()
	ready, id := s.ready, s.roomID
	s.mu.Unlock()
	if !ready {
		return Timing{}, ErrDisconnected
	}
	r, c1, err := s.request(ctx, "PVP_Probe", &cmd.PVP_Probe{RoomId: id})
	if err != nil {
		return Timing{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return Timing{}, ErrDisconnected
	}
	if r.value.(*cmd.PVP_ProbeResp).TimelineID != s.frames.timeline {
		return Timing{}, ErrFrameBuffer
	}
	err = s.clock.observe(c1.Sub(s.epoch).Microseconds(), r.at.Sub(s.epoch).Microseconds(), *r.value.(*cmd.PVP_ProbeResp))
	if err == nil {
		s.observeWatermark(s.clock.anchor.SealedFrame, c1, true)
		s.signalLocked()
	}
	return s.clock.timing, err
}

// Input 返回实际发出的正文；发送成功不等于服务端接纳，错误以战斗事件返回，不重投。
func (s *Session) Input(ctx context.Context, control Controls) (*cmd.PVP_Input, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	s.mu.Lock()
	if !s.ready || s.closed {
		s.mu.Unlock()
		return nil, ErrDisconnected
	}
	progress := s.progressLocked()
	if !progress.InputReady {
		s.mu.Unlock()
		return nil, ErrFrameRecovery
	}
	target, err := s.clock.selectFrame(time.Since(s.epoch).Microseconds(), progress.SealedFrame)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if len(control.Commands) > 8 || s.commandID > math.MaxInt32-int32(len(control.Commands)) || s.inputSeq == math.MaxInt32 || s.seq == math.MaxInt32 {
		s.mu.Unlock()
		return nil, errors.New("battle: input limit exceeded")
	}
	s.seq++
	s.inputSeq++
	input := &cmd.PVP_Input{RoomId: s.roomID, TargetFrame: target, InputSeq: s.inputSeq, MoveX: control.MoveX, MoveY: control.MoveY}
	for _, code := range control.Commands {
		s.commandID++
		input.Commands = append(input.Commands, cmd.PVP_Command{CommandID: s.commandID, Code: code})
	}
	a, seq := s.active, s.seq
	s.mu.Unlock()
	b, err := cmd.EncodeBONCommand("PVP_Input", input)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	err = a.conn.Send(transport.Message{Route: cmd.CmdDescriptors["PVP_Input"].RouteID, Seq: seq, Data: b})
	return input, err
}
func (s *Session) Leave(ctx context.Context) error {
	end, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer end()
	s.mu.Lock()
	id := s.roomID
	s.mu.Unlock()
	_, _, err = s.request(ctx, "PVP_Leave", &cmd.PVP_Leave{RoomId: id})
	if err != nil {
		return err
	}
	return s.disconnect()
}
func (s *Session) disconnect() error {
	s.mu.Lock()
	a := s.active
	if a != nil {
		a.failLocked(ErrDisconnected)
	}
	s.mu.Unlock()
	if a != nil && a.conn != nil {
		return a.conn.Close()
	}
	return nil
}
func (s *Session) Disconnect() error {
	end, err := s.begin(context.Background())
	if err != nil {
		return err
	}
	defer end()
	return s.disconnect()
}
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		a := s.active
		var n transport.Connection
		if a != nil {
			a.failLocked(ErrClosed)
			n = a.conn
		}
		s.mu.Unlock()
		if n != nil {
			s.closeErr = n.Close()
		}
		s.work.Wait()
	})
	return s.closeErr
}
func (a *attachment) Receive(m transport.Message) {
	at := time.Now()
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active != a || a.err != nil {
		return
	}
	name := cmd.ResponseNamesByRoute[m.Route]
	if name == "" {
		name = cmd.NotificationNamesByRoute[m.Route]
	}
	d, ok := cmd.CmdDescriptors[name]
	if !ok {
		a.failLocked(fmt.Errorf("battle: unknown route %d", m.Route))
		return
	}
	_, v, err := cmd.DecodeBONCommand(d.CommandHash, m.Data)
	if err != nil {
		a.failLocked(err)
		return
	}
	p := s.waiting
	if p != nil && p.seq == m.Seq {
		if e, ok := v.(*cmd.System_Error); ok {
			err = fmt.Errorf("battle: %d: %s", e.Code, e.Message)
		} else if name != p.name {
			a.failLocked(errors.New("battle: response mismatch"))
			return
		}
		select {
		case p.result <- response{v, err, at}:
		default:
		}
		return
	}
	// 迟到响应只丢弃；独立通知、无成功响应输入的错误走同一短时消费回调。
	if cmd.NotificationNamesByRoute[m.Route] != name {
		return
	}
	switch e := v.(type) {
	case *cmd.PVP_Frames:
		if e.RoomId != s.roomID {
			return
		}
		if err := s.frames.add(e.TimelineID, e.Frames); err != nil {
			a.failLocked(err)
			return
		}
		for _, f := range e.Frames {
			s.observeWatermark(f.Number, at, false)
		}
		s.signalLocked()
		return
	case *cmd.FightRoom_State:
		if e.RoomId != s.roomID {
			return
		}
		s.observeWatermark(e.Frame, at, false)
		s.signalLocked()
		if e.Ended {
			// 终态归当前连接所有，不能被已经排队的入场成功响应覆盖。
			a.failLocked(ErrDisconnected)
		}
	}
	if s.opts.Consume != nil {
		if err = s.opts.Consume(Event{Name: name, Value: v}); err != nil {
			a.failLocked(err)
		}
	}
}
