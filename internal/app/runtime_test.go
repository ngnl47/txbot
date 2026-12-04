package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngnl47/txbot/modules/player"
)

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
	r := NewRuntime(context.Background(), player.Config{LoginURL: server.URL, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8})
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
	r := NewRuntime(context.Background(), player.Config{LoginURL: server.URL, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8})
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
