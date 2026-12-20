package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ngnl47/txbot/modules/player"
)

// 模拟已经收到取消信号，但还在收尾、最终返回有效响应的 HTTP 传输。
type heldLoginHTTP struct {
	entered chan context.Context
	release chan struct{}
}

func (h heldLoginHTTP) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	h.entered <- req.Context()
	<-h.release
	body := `{"servers":[{"id":1}]}`
	if req.Method == http.MethodPost {
		body = `{"accountID":1,"ticket":"late","gateTarget":{"endpoints":{"gate.websocket":"localhost"}}}`
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestRuntimeCloseDrainsLoginHTTP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := NewRuntime(t.Context(), player.Config{LoginURL: "http://login", BufferBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		h := heldLoginHTTP{make(chan context.Context, 2), make(chan struct{})}
		r.http.Transport = h
		results := make(chan error, 2)
		go func() { _, err := r.ServerIDs(t.Context(), ""); results <- err }()
		go func() { _, err := r.FetchTicket(t.Context(), player.LoginOptions{}); results <- err }()
		first, second := <-h.entered, <-h.entered
		closed := make(chan error, 1)
		go func() { closed <- r.Close() }()
		synctest.Wait()
		if first.Err() == nil || second.Err() == nil || len(closed) != 0 {
			t.Error("关闭必须取消两项 HTTP 接入并等待实际返回")
		}
		close(h.release)
		for range 2 {
			if err := <-results; !errors.Is(err, context.Canceled) {
				t.Error("取消后不能发布迟到响应", err)
			}
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if _, err := r.FetchTicket(t.Context(), player.LoginOptions{}); !errors.Is(err, ErrClosed) || len(h.entered) != 0 {
			t.Fatal("关闭后仍发起取票", err)
		}
	})
}

func TestRuntimeParentCancelsLoginHTTP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		r, err := NewRuntime(parent, player.Config{LoginURL: "http://login", BufferBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		h := heldLoginHTTP{make(chan context.Context, 1), make(chan struct{})}
		r.http.Transport = h
		done := make(chan error, 1)
		go func() { _, err := r.FetchTicket(t.Context(), player.LoginOptions{}); done <- err }()
		active := <-h.entered
		cancel()
		synctest.Wait()
		if active.Err() == nil {
			t.Error("父上下文取消未传给取票请求")
		}
		close(h.release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error("父上下文取消后仍返回票据", err)
		}
		if _, err := r.ServerIDs(t.Context(), ""); !errors.Is(err, context.Canceled) || len(h.entered) != 0 {
			t.Fatal("父上下文取消后仍读取服务器列表", err)
		}
	})
}

func TestRuntimeIdleAndCloseCancelsLogin(t *testing.T) {
	var requests atomic.Int32
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		requests.Add(1)
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()
	r, err := NewRuntime(context.Background(), player.Config{LoginURL: server.URL, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if requests.Load() != 0 {
		t.Fatal("创建运行核心隐式登录")
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := r.Login(context.Background(), "p1", player.LoginOptions{Credential: "alice"})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("登录未开始")
	}
	if _, _, err := r.Login(context.Background(), "p1", player.LoginOptions{Credential: "alice"}); err == nil {
		t.Fatal("重复句柄未拒绝")
	}
	if _, err := r.Player("p1"); err == nil {
		t.Fatal("暴露未就绪玩家")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := r.Login(context.Background(), "p2", player.LoginOptions{}); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("重复接入")
	}
}

func TestRuntimeReleasePendingLoginAndReuseHandle(t *testing.T) {
	entered := make(chan struct{})
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if count.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	r, err := NewRuntime(context.Background(), player.Config{LoginURL: server.URL, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := r.Login(context.Background(), "p1", player.LoginOptions{Credential: "alice"})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("登录未开始")
	}
	if err := r.Release("p1"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := r.Player("p1"); err == nil {
		t.Fatal("已释放句柄仍可见")
	}
	if _, _, err := r.Login(context.Background(), "p1", player.LoginOptions{Credential: "alice"}); err == nil {
		t.Fatal("认证失败未透传")
	}
	if count.Load() != 2 {
		t.Fatal("释放后未重新认证")
	}
}
