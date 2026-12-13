// Package session 管理一名玩家的逻辑会话；不承担负载调度和业务流程。
package session

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

const (
	accountOpen    int32 = 410
	accountReady   int32 = 411
	accountRequest int32 = 412
	accountResult  int32 = 413
	roleReady      int32 = 415
	ackRoute       int32 = 416
	downRoute      int32 = 417
	logoutRoute    int32 = 418
	loggedOutRoute int32 = 419
	rejected       int32 = 420
	ended          int32 = 421
)

// ErrRejected 表示 Gate 明确拒绝接入，不等同于网络失败或等待超时。
var ErrRejected = errors.New("Gate rejected attachment")

// ErrSessionEnded 表示 Gate 明确通知原逻辑会话已结束。
var ErrSessionEnded = errors.New("Gate session ended")

var ErrClosed = errors.New("session closed")
var ErrPendingFull = errors.New("session pending limit reached")

type Role struct {
	RoleID             int64  `json:"roleID"`
	SessionID          int64  `json:"sessionID"`
	RecoveryCredential string `json:"recoveryCredential"`
}
type Event struct {
	Name       string
	Value      any
	Sequence   uint64 // SID 累计确认序号。
	RequestSeq int32  // 原请求序号；独立广播通常为零。
}

// Consume 必须是短时同步消费，成功后才累计确认。
// 回调中不得调用会话的发送、关闭或恢复方法；需要中止时返回错误。
type Options struct {
	Observe    bool
	Timeout    time.Duration
	MaxPending int
	Consume    func(Event) error
}
type result struct {
	value any
	err   error
	at    time.Time
}
type pending struct {
	route                int32
	name                 string
	result               chan result
	link                 *attachment
	ctx                  context.Context
	cancel               context.CancelFunc
	message              transport.Message
	started, sendStarted time.Time
	attempted            bool
	sent                 chan sendResult
	update               func(Update)
}
type Session struct {
	observation *Observation // 仅显式开启时分配，由 mu 保护。
	opts        Options
	mu          sync.Mutex
	send        sync.Mutex
	receive     sync.Mutex // 接入切换与消费串行，防止旧回调跨代提交 Ack。
	lifecycle   sync.Mutex
	current     *attachment
	role        Role
	seq         int32
	ack         uint64
	pending     map[int32]*pending
	outgoing    chan *pending
	closed      bool
	stop        chan struct{}
	ackWake     chan struct{}
	pump        sync.WaitGroup
	closeOnce   sync.Once
	closeErr    error
}

func New(opts Options) *Session {
	s := &Session{opts: opts, pending: make(map[int32]*pending), outgoing: make(chan *pending, opts.MaxPending), stop: make(chan struct{}), ackWake: make(chan struct{}, 1)}
	if opts.Observe {
		s.observation = &Observation{}
	}
	s.pump.Add(2)
	go s.ackLoop()
	go s.sendLoop()
	return s
}

// AccountError 表示收到账号错误回包，原账号连接可继续使用。具体原因可能是业务拒绝或下游调用失败。
type AccountError struct{ Message string }

func (e *AccountError) Error() string { return e.Message }

func (s *Session) CreateRole(ctx context.Context, name string) (int64, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.Role().SessionID != 0 {
		return 0, errors.New("已进入角色会话")
	}
	v, err := s.control(ctx, accountRequest, accountResult, map[string]any{"op": "CreateRole", "name": name})
	if err != nil {
		return 0, err
	}
	var r struct {
		RoleID int64 `json:"roleID"`
	}
	err = json.Unmarshal(v.([]byte), &r)
	if err == nil && r.RoleID <= 0 {
		err = errors.New("invalid created RoleID")
	}
	return r.RoleID, err
}
func (s *Session) LoginRole(ctx context.Context, id int64) (Role, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if id <= 0 || s.Role().SessionID != 0 {
		return Role{}, errors.New("角色 ID 无效或已进入角色会话")
	}
	v, err := s.control(ctx, accountRequest, roleReady, map[string]any{"op": "RoleLogin", "roleID": id})
	if err != nil {
		return Role{}, err
	}
	var r Role
	if err = json.Unmarshal(v.([]byte), &r); err != nil {
		return r, err
	}
	if r.RoleID != id || r.SessionID <= 0 || r.RecoveryCredential == "" {
		return r, errors.New("invalid role Ready")
	}
	s.mu.Lock()
	s.role = r
	if s.current == nil || s.current.err != nil {
		s.mu.Unlock()
		return r, ErrDisconnected
	}
	s.current.ready = true
	s.mu.Unlock()
	return r, nil
}
func (s *Session) control(ctx context.Context, route, want int32, body any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	value, err := s.exchange(ctx, transport.Message{Route: route, Data: b}, want, "", false)
	// 账号控制帧共用 Seq 0。请求结果未知时关闭该连接，防止迟到响应被下一次操作认领。
	if route == accountRequest && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		err = errors.Join(err, s.disconnect())
	}
	return value, err
}
func (s *Session) Call(ctx context.Context, name string, body any) (any, error) {
	e := s.command(ctx, name, body, false)
	return e.Value, e.Err
}

// Send 只等待本地发送结果。返回的请求序号用于识别独立错误，不能证明业务执行成功。
func (s *Session) Send(ctx context.Context, name string, body any) (int32, error) {
	e := s.command(ctx, name, body, true)
	return e.Seq, e.Err
}

func (s *Session) command(ctx context.Context, name string, body any, oneWay bool) Update {
	done := make(chan Update, 1)
	if err := s.submitCommand(ctx, name, body, oneWay, func(e Update) {
		if e.Phase == Completed {
			done <- e
		}
	}); err != nil {
		return Update{Err: err}
	}
	return <-done
}
func (s *Session) exchange(parent context.Context, m transport.Message, want int32, name string, business bool) (any, error) {
	done := make(chan Update, 1)
	if err := s.submit(parent, m, want, name, business, time.Now(), func(e Update) {
		if e.Phase == Completed {
			done <- e
		}
	}); err != nil {
		return nil, err
	}
	e := <-done
	return e.Value, e.Err
}

// 每条物理连接只持有自己的 attachment，不直接回调 Session。
func (a *attachment) Receive(m transport.Message) {
	s := a.session
	s.receive.Lock()
	defer s.receive.Unlock()
	s.mu.Lock()
	active := s.current == a && !s.closed && a.err == nil
	if o := s.observation; active && o != nil {
		switch m.Route {
		case roleReady:
			o.ReadyCount++
		case rejected:
			o.Rejections++
		case ended:
			o.EndedCount++
		}
	}
	s.mu.Unlock()
	if !active {
		return
	}
	if m.Route == rejected {
		a.fail(fmt.Errorf("%w: %s", ErrRejected, m.Data))
		return
	}
	if m.Route == ended {
		a.fail(fmt.Errorf("%w: %s", ErrSessionEnded, m.Data))
		return
	}
	if m.Route != downRoute {
		s.mu.Lock()
		p := s.pending[0]
		if p != nil && p.link == a && (p.route == m.Route || (p.message.Route == accountRequest && m.Route == accountResult)) {
			reply := result{value: append([]byte(nil), m.Data...), at: time.Now()}
			if m.Route == accountResult {
				var body struct{ Error string }
				if err := json.Unmarshal(m.Data, &body); err != nil {
					reply.err = err
				} else if body.Error != "" {
					if s.observation != nil {
						s.observation.AccountRejects++
					}
					reply.err = &AccountError{Message: body.Error}
				} else if p.route != accountResult {
					reply.err = errors.New("选角缺少 Ready")
				}
			}
			select {
			case p.result <- reply:
			default:
			}
		}
		s.mu.Unlock()
		return
	}
	if err := s.receiveDown(a, m.Data, true); err != nil {
		a.fail(err)
	}
}
func (s *Session) receiveDown(a *attachment, data []byte, capture bool) error {
	if len(data) < 8 {
		return errors.New("short SID envelope")
	}
	seq := binary.BigEndian.Uint64(data[:8])
	s.mu.Lock()
	last := s.ack
	s.mu.Unlock()
	if seq == 0 {
		return errors.New("invalid SID sequence")
	}
	if seq <= last && (!capture || s.observation == nil) {
		return nil
	}
	reader := bytes.NewReader(data[8:])
	_, _, buf, err := packet.Read(reader)
	if err != nil {
		return err
	}
	defer buf.Release()
	if reader.Len() != 0 {
		return errors.New("trailing SID frame")
	}
	route, requestSeq, payload, err := packet.UnpackMessage(buf)
	if err != nil {
		return err
	}
	name, ok := cmd.ResponseNamesByRoute[route]
	if !ok {
		name = cmd.NotificationNamesByRoute[route]
	}
	d, ok := cmd.CmdDescriptors[name]
	if !ok {
		return fmt.Errorf("unknown downlink route %d", route)
	}
	if capture && s.observation != nil {
		s.mu.Lock()
		err := s.observation.capture(ObservedFrame{Sequence: seq, RequestSeq: requestSeq, CommandHash: d.CommandHash, PayloadBytes: payload.Len(), Raw: data})
		paused := s.observation.Paused
		s.mu.Unlock()
		if err != nil || paused || seq <= last {
			return err
		}
	}
	// 暂停时可以预收多帧，实际消费只能从同一 SID 的连续进度继续。
	if seq != last+1 {
		return fmt.Errorf("SID 下行序号不连续，期望 %d，收到 %d", last+1, seq)
	}
	_, value, err := cmd.DecodeBONCommand(d.CommandHash, payload.Bytes())
	if err != nil {
		return err
	}
	if s.opts.Consume != nil {
		if err = s.opts.Consume(Event{Name: name, Value: value, Sequence: seq, RequestSeq: requestSeq}); err != nil {
			return err
		}
	}
	s.mu.Lock()
	p := s.pending[requestSeq]
	if p != nil && p.link == a && requestSeq != 0 && p.result != nil {
		var replyErr error
		if e, ok := value.(*cmd.System_Error); ok {
			replyErr = fmt.Errorf("business error %d: %s", e.Code, e.Message)
		} else if p.route != route || p.name != name {
			s.mu.Unlock()
			return errors.New("response does not match request")
		}
		select {
		case p.result <- result{value: value, err: replyErr, at: time.Now()}:
		default:
		}
	}
	s.ack = seq
	if s.observation != nil {
		s.observation.Consumed++
	}
	s.mu.Unlock()
	select {
	case s.ackWake <- struct{}{}:
	default:
	}
	return nil
}
func (s *Session) Ack() uint64 { s.mu.Lock(); defer s.mu.Unlock(); return s.ack }
func (s *Session) FlushAck() error {
	s.send.Lock()
	defer s.send.Unlock()
	s.mu.Lock()
	a, ack, closed := s.current, s.ack, s.closed
	s.mu.Unlock()
	if closed {
		return ErrClosed
	}
	s.mu.Lock()
	active := a != nil && a.err == nil && a.ready && a.conn != nil
	s.mu.Unlock()
	if !active {
		return ErrDisconnected
	}
	if ack == 0 {
		return nil
	}
	b, _ := json.Marshal(struct {
		Ack uint64 `json:"ack"`
	}{ack})
	if err := a.conn.Send(transport.Message{Route: ackRoute, Data: b}); err != nil {
		a.fail(err)
		return err
	}
	if s.observation != nil {
		s.mu.Lock()
		s.observation.AckSends++
		s.observation.LastSentAck = ack
		s.mu.Unlock()
	}
	return nil
}
func (s *Session) ackLoop() {
	defer s.pump.Done()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-s.ackWake:
		case <-ticker.C:
		}
		_ = s.FlushAck()
	}
}
