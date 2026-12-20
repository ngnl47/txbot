package control

import (
	"bufio"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/ngnl47/txbot/internal/app"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
)

type limits struct {
	lineBytes, inflight, players, outputMessages, outputBytes int
	writeTimeout                                              time.Duration
}

func defaultLimits() limits {
	return limits{lineBytes: 1 << 20, inflight: 32, players: 64, outputMessages: 128, outputBytes: 4 << 20, writeTimeout: 5 * time.Second}
}

type operation struct {
	cancel context.CancelFunc
	done   chan struct{}
}
type controller struct {
	runtime *app.Runtime
	out     *output
	limits  limits
	timeout time.Duration
	mu      sync.Mutex
	ops     map[string]*operation
	tails   map[string]chan struct{}
	players map[string]struct{}
	tickets map[string]heldTicket
	work    sync.WaitGroup
	fatal   chan error
}
type inputLine struct {
	raw []byte
	err error
}

// Run 接管输入输出并在结束时关闭。Close 必须能中断阻塞的 Read/Write（例如进程管道）。
// EOF/退出取消在途指令并关闭玩家；stdout 写出不是外部脚本的消费确认。
func Run(ctx context.Context, c player.Config, in io.ReadCloser, out io.WriteCloser) error {
	return run(ctx, c, in, out, defaultLimits())
}
func run(parent context.Context, c player.Config, in io.ReadCloser, out io.WriteCloser, l limits) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	r, err := app.NewRuntime(ctx, c)
	if err != nil {
		return errors.Join(err, in.Close(), out.Close())
	}
	o := newOutput(out, l)
	s := &controller{runtime: r, out: o, limits: l, timeout: c.Timeout, ops: make(map[string]*operation), tails: make(map[string]chan struct{}), players: make(map[string]struct{}), tickets: make(map[string]heldTicket), fatal: make(chan error, 1)}
	lines := make(chan inputLine, 1)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, min(4096, l.lineBytes+1)), l.lineBytes+1)
		for scanner.Scan() {
			raw := append([]byte(nil), scanner.Bytes()...)
			select {
			case lines <- inputLine{raw: raw}:
			case <-ctx.Done():
				return
			}
		}
		if e := scanner.Err(); e != nil {
			select {
			case lines <- inputLine{err: errors.New("控制输入读取失败或单行超过上限")}:
			case <-ctx.Done():
			}
		}
	}()
	stopRead := context.AfterFunc(ctx, func() { _ = in.Close() })
	var exit *command
loop:
	for {
		select {
		case <-parent.Done():
			err = parent.Err()
			break loop
		case <-o.failed:
			break loop
		case err = <-s.fatal:
			break loop
		case line, ok := <-lines:
			if !ok {
				break loop
			}
			if line.err != nil {
				err = line.err
				break loop
			}
			cmd, body, e := decode(line.raw)
			if e != nil {
				s.reply(cmd, nil, e)
				continue
			}
			s.mu.Lock()
			_, duplicate := s.ops[cmd.ID]
			s.mu.Unlock()
			if duplicate {
				s.reject(cmd, "duplicate_id", "该 id 仍在执行")
				continue
			}
			switch cmd.Op {
			case "exit":
				exit = &cmd
				break loop
			case "cancel":
				s.mu.Lock()
				op := s.ops[cmd.Target]
				if op != nil {
					op.cancel()
				}
				s.mu.Unlock()
				s.reply(cmd, struct {
					Canceled bool `json:"canceled"`
				}{op != nil}, nil)
			default:
				s.start(ctx, cmd, body)
			}
		}
	}
	cancel()
	_ = in.Close()
	stopRead()
	<-readDone
	closeErr := r.Close()
	s.work.Wait()
	select {
	case fatalErr := <-s.fatal:
		err = errors.Join(err, fatalErr)
	default:
	}
	if exit != nil {
		s.reply(*exit, nil, errors.Join(err, closeErr))
	}
	return errors.Join(err, closeErr, o.finish())
}
func (s *controller) start(ctx context.Context, c command, body any) {
	s.mu.Lock()
	if len(s.ops) >= s.limits.inflight {
		s.mu.Unlock()
		s.reject(c, "busy", "在途指令达到上限")
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, s.timeout)
	op := &operation{cancel: cancel, done: make(chan struct{})}
	previous := s.tails[c.Player]
	s.tails[c.Player] = op.done
	s.ops[c.ID] = op
	s.work.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.work.Done()
		defer cancel()
		// 即便排队操作取消，也等前一操作退出，避免后续生命周期操作越过它。
		if previous != nil {
			<-previous
		}
		value, err := s.execute(opCtx, c, body)
		// 异步请求入队即释放玩家顺序，原指令仍占在途名额并持有取消和期限，直至唯一终态。
		done, async := value.(chan session.Update)
		if async {
			s.mu.Lock()
			s.advance(c.Player, op)
			s.mu.Unlock()
			u := <-done
			value, err = u.Value, u.Err
		}
		s.mu.Lock()
		s.reply(c, value, err)
		delete(s.ops, c.ID)
		if !async {
			s.advance(c.Player, op)
		}
		s.mu.Unlock()
	}()
}
func (s *controller) advance(handle string, op *operation) {
	if s.tails[handle] == op.done {
		delete(s.tails, handle)
	}
	close(op.done)
}
