package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/ngnl47/txbot/modules/login"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/transport"
)

var ErrClosed = errors.New("玩家运行核心已关闭")

type playerEntry struct {
	cancel    context.CancelFunc
	ready     chan struct{}
	client    *player.Client // ready 关闭后只读。
	closeOnce sync.Once
	closeErr  error
}

func (e *playerEntry) close() error {
	e.closeOnce.Do(func() {
		e.cancel()
		<-e.ready
		if e.client != nil {
			e.closeErr = e.client.Close()
		}
	})
	return e.closeErr
}

// Runtime 持有共享客户端与具名玩家；构造不登录，也不执行固定场景。
// 所有者必须调用 Close；父 context 取消只停止接入工作，不代替资源回收。
type Runtime struct {
	ctx       context.Context
	cancel    context.CancelFunc
	config    player.Config
	http      *http.Client
	network   *transport.Client
	battle    *transport.Client
	mu        sync.Mutex
	loginHTTP sync.WaitGroup // 查服与单独取票没有玩家句柄，在关闭准入前登记。
	players   map[string]*playerEntry
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

func NewRuntime(ctx context.Context, c player.Config) (*Runtime, error) {
	// 共享网络必须晚于玩家结束，由 Close 显式关闭，不随操作取消提前销毁。
	networkCtx := context.WithoutCancel(ctx)
	network, err := transport.New(networkCtx, c.BufferBytes, c.Timeout)
	if err != nil {
		return nil, err
	}
	var battle *transport.Client
	if c.BattlePublicKey != "" {
		battle, err = transport.NewKCP(networkCtx, c.BattlePublicKey, c.BufferBytes, c.Timeout)
		if err != nil {
			network.Close()
			return nil, err
		}
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &Runtime{ctx: lifetime, cancel: cancel, config: c, http: &http.Client{Timeout: c.Timeout},
		network: network, battle: battle, players: make(map[string]*playerEntry)}, nil
}

// Login 预留本地句柄后接入；不同玩家不互相串行，重复句柄不再次认证。
func (r *Runtime) Login(ctx context.Context, handle string, opts player.LoginOptions) (*player.Client, []string, error) {
	return r.acquire(ctx, handle, opts, nil)
}

// ConnectAccount 与便利登录共用句柄占用、取消和释放流程。
func (r *Runtime) ConnectAccount(ctx context.Context, handle string, access login.Access, opts player.LoginOptions) (*player.Client, error) {
	p, _, err := r.acquire(ctx, handle, opts, &access)
	return p, err
}

// beginAdmissionLocked 由调用方持锁至登记玩家或独立 HTTP 请求，和 Close 串行。
func (r *Runtime) beginAdmissionLocked(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if r.closed {
		return nil, nil, ErrClosed
	}
	if err := r.admissionErr(ctx); err != nil {
		return nil, nil, err
	}
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return op, func() { stop(); cancel() }, nil
}

// 父取消的回调异步执行，发布成功前还要直接检查运行核心的上下文。
func (r *Runtime) admissionErr(ctx context.Context) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

func (r *Runtime) acquire(ctx context.Context, handle string, opts player.LoginOptions, access *login.Access) (*player.Client, []string, error) {
	r.mu.Lock()
	op, cancel, err := r.beginAdmissionLocked(ctx)
	if err != nil {
		r.mu.Unlock()
		return nil, nil, err
	}
	defer cancel()
	if handle == "" {
		r.mu.Unlock()
		return nil, nil, fmt.Errorf("玩家句柄不能为空")
	}
	if _, ok := r.players[handle]; ok {
		r.mu.Unlock()
		return nil, nil, fmt.Errorf("玩家句柄 %q 已占用", handle)
	}
	e := &playerEntry{cancel: cancel, ready: make(chan struct{})}
	r.players[handle] = e
	r.mu.Unlock()
	networks := player.Networks{Lobby: r.network, Battle: r.battleDialer()}
	var p *player.Client
	var steps []string
	if access == nil {
		p, steps, err = player.Login(op, r.http, networks, r.config, opts)
	} else {
		p, err = player.ConnectAccount(op, networks, r.config, *access, opts)
	}
	r.mu.Lock()
	// 关闭或释放与登录竞争时，不将迟到成功发布为可用玩家。
	if err == nil {
		err = r.admissionErr(op)
		if r.closed {
			err = ErrClosed
		}
	}
	if err == nil {
		e.client = p
		close(e.ready)
		r.mu.Unlock()
		return p, steps, nil
	}
	r.mu.Unlock()
	if p != nil {
		err = errors.Join(err, p.Close())
	}
	r.mu.Lock()
	delete(r.players, handle)
	close(e.ready)
	r.mu.Unlock()
	return nil, steps, err
}

// Player 只返回已就绪的本地句柄；取得后仍可能被并发 Release/Close 关闭。
func (r *Runtime) Player(handle string) (*player.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	e, ok := r.players[handle]
	if !ok {
		return nil, fmt.Errorf("玩家句柄 %q 不存在", handle)
	}
	select {
	case <-e.ready:
		return e.client, nil
	default:
		return nil, fmt.Errorf("玩家 %q 正在登录", handle)
	}
}

// Release 取消尚未完成的接入并关闭玩家；关闭完成前不允许复用句柄。
func (r *Runtime) Release(handle string) error {
	r.mu.Lock()
	e := r.players[handle]
	r.mu.Unlock()
	if e == nil {
		return nil
	}
	err := e.close()
	r.mu.Lock()
	if r.players[handle] == e {
		delete(r.players, handle)
	}
	r.mu.Unlock()
	return err
}

// Close 先拒绝新接入，等待玩家和独立 HTTP 请求退出，再关闭共享客户端。
// 等待底层关闭实际返回；不把 context 到期当作资源已经退出。
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		entries := make([]*playerEntry, 0, len(r.players))
		for _, e := range r.players {
			entries = append(entries, e)
		}
		r.mu.Unlock()
		for _, e := range entries {
			r.closeErr = errors.Join(r.closeErr, e.close())
		}
		r.loginHTTP.Wait()
		r.mu.Lock()
		clear(r.players)
		r.mu.Unlock()
		if r.battle != nil {
			r.battle.Close()
		}
		r.network.Close()
		r.http.CloseIdleConnections()
	})
	return r.closeErr
}

// 避免把 nil 具体指针装入非 nil Dialer 接口。
func (r *Runtime) battleDialer() transport.Dialer {
	if r.battle == nil {
		return nil
	}
	return r.battle
}

// 单独查服和取票不占用玩家句柄。网络调用期间不持有运行核心的锁。
func doLoginHTTP[T any](ctx context.Context, r *Runtime, request func(context.Context) (T, error)) (T, error) {
	var zero T
	r.mu.Lock()
	op, cancel, err := r.beginAdmissionLocked(ctx)
	if err != nil {
		r.mu.Unlock()
		return zero, err
	}
	r.loginHTTP.Add(1)
	r.mu.Unlock()
	defer r.loginHTTP.Done()
	defer cancel()
	result, err := request(op)
	if err == nil {
		err = r.admissionErr(op)
	}
	if err != nil {
		return zero, err
	}
	return result, nil
}

// ServerIDs 与取票共用进程 HTTP 客户端，单次地址不改变默认 Login。
func (r *Runtime) ServerIDs(ctx context.Context, url string) ([]int64, error) {
	if url == "" {
		url = r.config.LoginURL
	}
	return doLoginHTTP(ctx, r, func(op context.Context) ([]int64, error) {
		return login.ServerIDs(op, r.http, url)
	})
}

// FetchTicket 只向 Login 取票，不创建玩家连接。
func (r *Runtime) FetchTicket(ctx context.Context, opts player.LoginOptions) (login.Ticket, error) {
	return doLoginHTTP(ctx, r, func(op context.Context) (login.Ticket, error) {
		return player.FetchTicket(op, r.http, r.config, opts)
	})
}
