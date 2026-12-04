package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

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
	players   map[string]*playerEntry
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

func NewRuntime(ctx context.Context, c player.Config) *Runtime {
	lifetime, cancel := context.WithCancel(ctx)
	r := &Runtime{ctx: lifetime, cancel: cancel, config: c, http: &http.Client{Timeout: c.Timeout},
		// 共享网络必须晚于玩家结束，由 Close 显式关闭，不随操作取消提前销毁。
		network: transport.New(context.WithoutCancel(ctx), c.BufferBytes, c.Timeout), players: make(map[string]*playerEntry)}
	if c.BattlePublicKey != "" {
		r.battle = transport.NewKCP(context.WithoutCancel(ctx), c.BattlePublicKey, c.Timeout)
	}
	return r
}

// Login 预留本地句柄后接入；不同玩家不互相串行，重复句柄不再次认证。
func (r *Runtime) Login(ctx context.Context, handle string, opts player.LoginOptions) (*player.Client, []string, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		r.mu.Unlock()
		return nil, nil, err
	}
	if handle == "" {
		r.mu.Unlock()
		return nil, nil, fmt.Errorf("玩家句柄不能为空")
	}
	if _, ok := r.players[handle]; ok {
		r.mu.Unlock()
		return nil, nil, fmt.Errorf("玩家句柄 %q 已占用", handle)
	}
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	e := &playerEntry{cancel: cancel, ready: make(chan struct{})}
	r.players[handle] = e
	r.mu.Unlock()
	defer cancel()
	defer stop()
	p, steps, err := player.Login(op, r.http, player.Networks{Lobby: r.network, Battle: r.battleDialer()}, r.config, opts)
	r.mu.Lock()
	// 关闭或释放与登录竞争时，不将迟到成功发布为可用玩家。
	if err == nil {
		err = op.Err()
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

// Close 先拒绝新接入并等待玩家退出，再关闭共享 Due Client 和 HTTP 空闲连接。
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
