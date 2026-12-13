package control

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngnl47/txbot/modules/player"
)

type driver struct {
	input   *io.PipeWriter
	replies chan result
	events  chan event
	done    chan error
}

func startDriver(t *testing.T, url string, l limits) *driver {
	t.Helper()
	in, input := io.Pipe()
	output, out := io.Pipe()
	d := &driver{input: input, replies: make(chan result, 100), events: make(chan event, 8), done: make(chan error, 1)}
	go func() {
		defer output.Close()
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			var r result
			if json.Unmarshal(scanner.Bytes(), &r) != nil {
				return
			}
			if r.Type == "event" {
				var e event
				if json.Unmarshal(scanner.Bytes(), &e) != nil {
					return
				}
				d.events <- e
				continue
			}
			d.replies <- r
		}
	}()
	go func() {
		d.done <- run(context.Background(), player.Config{LoginURL: url, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8}, in, out, l)
	}()
	t.Cleanup(func() { input.Close(); output.Close() })
	return d
}
func (d *driver) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(d.input, line+"\n"); err != nil {
		t.Fatal(err)
	}
}
func (d *driver) reply(t *testing.T) result {
	t.Helper()
	select {
	case r := <-d.replies:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("缺少结果")
		return result{}
	}
}
func (d *driver) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-d.done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("进程资源未退出")
		return nil
	}
}
func TestCommandsCancelDuplicateAndOtherPlayerProgress(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "slow") {
			close(entered)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	d := startDriver(t, server.URL, defaultLimits())
	d.send(t, `{"id":"a","op":"player.ticket","player":"p1","credential":"slow"}`)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("未发起登录")
	}
	d.send(t, `{"id":"a","op":"player.login","player":"p1","credential":"slow"}`)
	if r := d.reply(t); r.Error == nil || r.Error.Code != "duplicate_id" {
		t.Fatal(r)
	}
	d.send(t, `{"id":"b","op":"player.login","player":"p2","credential":"fast"}`)
	if r := d.reply(t); r.ID != "b" {
		t.Fatal("其他玩家被阻塞", r)
	}
	d.send(t, `{"id":"c","op":"cancel","target":"a"}`)
	results := map[string]result{}
	for range 2 {
		r := d.reply(t)
		results[r.ID] = r
	}
	if !results["c"].OK || results["a"].Error == nil || results["a"].Error.Code != "canceled" {
		t.Fatal(results)
	}
	// 完成后同一 ID 可以复用，无历史请求表。
	d.send(t, `{"id":"a","op":"player.status","player":"p1"}`)
	if r := d.reply(t); r.ID != "a" || r.Error.Code == "duplicate_id" {
		t.Fatal(r)
	}
	d.send(t, `{"id":"end","op":"exit"}`)
	if r := d.reply(t); r.ID != "end" || !r.OK {
		t.Fatal(r)
	}
	if err := d.wait(t); err != nil {
		t.Fatal(err)
	}
}
func TestInputLimitAndEOFCancel(t *testing.T) {
	t.Run("超长单行", func(t *testing.T) {
		l := defaultLimits()
		l.lineBytes = 64
		d := startDriver(t, "http://unused", l)
		_, _ = io.WriteString(d.input, strings.Repeat("x", 65)+"\n")
		d.input.Close()
		if err := d.wait(t); err == nil {
			t.Fatal("超长输入未失败退出")
		}
	})
	t.Run("EOF取消登录", func(t *testing.T) {
		entered := make(chan struct{})
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			close(entered)
			<-r.Context().Done()
		}))
		defer h.Close()
		d := startDriver(t, h.URL, defaultLimits())
		d.send(t, `{"id":"1","op":"player.login","player":"p1","credential":"secret"}`)
		<-entered
		d.input.Close()
		if r := d.reply(t); r.Error == nil || r.Error.Code != "canceled" {
			t.Fatal(r)
		}
		if err := d.wait(t); err != nil {
			t.Fatal(err)
		}
	})
}
func TestInflightFullStillAllowsCancel(t *testing.T) {
	entered := make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
	}))
	defer h.Close()
	l := defaultLimits()
	l.inflight = 1
	d := startDriver(t, h.URL, l)
	d.send(t, `{"id":"a","op":"player.login","player":"p1","credential":"secret"}`)
	<-entered
	d.send(t, `{"id":"b","op":"player.status","player":"p2"}`)
	if r := d.reply(t); r.Error == nil || r.Error.Code != "busy" {
		t.Fatal(r)
	}
	d.send(t, `{"id":"c","op":"cancel","target":"a"}`)
	for range 2 {
		d.reply(t)
	}
	d.input.Close()
	if err := d.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestPlayerLimitReservesPendingLogin(t *testing.T) {
	entered := make(chan struct{})
	var requests atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if requests.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer h.Close()
	l := defaultLimits()
	l.players = 1
	d := startDriver(t, h.URL, l)
	d.send(t, `{"id":"a","op":"player.login","player":"p1","credential":"secret"}`)
	<-entered
	d.send(t, `{"id":"b","op":"player.login","player":"p2","credential":"secret"}`)
	if r := d.reply(t); r.ID != "b" || r.OK {
		t.Fatal(r)
	}
	if requests.Load() != 1 {
		t.Error("正在登录的玩家未计入容量")
	}
	d.input.Close()
	d.reply(t)
	if err := d.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledQueuedCommandKeepsPlayerOrder(t *testing.T) {
	entered := make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
	}))
	defer h.Close()
	d := startDriver(t, h.URL, defaultLimits())
	d.send(t, `{"id":"login","op":"player.login","player":"p1","credential":"secret"}`)
	<-entered
	d.send(t, `{"id":"queued","op":"player.status","player":"p1"}`)
	d.send(t, `{"id":"cancel-queued","op":"cancel","target":"queued"}`)
	if r := d.reply(t); r.ID != "cancel-queued" {
		t.Fatal("排队操作越过正在登录的操作", r)
	}
	d.send(t, `{"id":"release","op":"player.release","player":"p1"}`)
	d.send(t, `{"id":"other","op":"player.status","player":"p2"}`)
	if r := d.reply(t); r.ID != "other" {
		t.Fatal("取消排队操作后，后续释放越过登录", r)
	}
	d.send(t, `{"id":"stop-login","op":"cancel","target":"login"}`)
	var order []string
	for range 4 {
		r := d.reply(t)
		if r.ID != "stop-login" {
			order = append(order, r.ID)
		}
	}
	if strings.Join(order, ",") != "login,queued,release" {
		t.Fatal(order)
	}
	d.input.Close()
	if err := d.wait(t); err != nil {
		t.Fatal(err)
	}
}
