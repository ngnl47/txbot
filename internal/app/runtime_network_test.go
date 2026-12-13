package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/gorilla/websocket"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
)

// 只应答接入控制帧，验证真实 Due Client 的资源所有权，不替代业务正式入口验收。
func TestRuntimePlayersShareNetworkButCloseIndependently(t *testing.T) {
	var opened, closed atomic.Int32
	var handlers sync.WaitGroup
	var endpoint string
	actions := make(chan int32, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sessions" {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"accountID": 1, "ticket": "ticket", "roles": []map[string]any{{"roleID": 47}, {"roleID": 48}}, "gateTarget": map[string]any{"endpoints": map[string]string{"gate.websocket": endpoint}}})
			return
		}
		handlers.Add(1)
		defer handlers.Done()
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		opened.Add(1)
		defer closed.Add(1)
		defer ws.Close()
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			_, _, buf, err := packet.Read(bytes.NewReader(raw))
			if err != nil {
				return
			}
			route, seq, payload, err := packet.UnpackMessage(buf)
			if err != nil {
				buf.Release()
				return
			}
			var body []byte
			switch route {
			case 410:
				route = 411
			case 418:
				route = 419
			case cmd.CmdDescriptors["PVP_Act"].RouteID:
				buf.Release()
				actions <- seq
				continue
			case 412:
				var q struct{ RoleID int64 }
				err = json.Unmarshal(payload.Bytes(), &q)
				body, _ = json.Marshal(session.Role{RoleID: q.RoleID, SessionID: q.RoleID + 100, RecoveryCredential: "recover"})
				route = 415
			default:
				buf.Release()
				continue // 业务请求保持在途，用于验证关闭解除等待。
			}
			buf.Release()
			if err != nil {
				return
			}
			out, err := packet.PackMessage(route, seq, body)
			if err != nil {
				return
			}
			err = ws.WriteMessage(websocket.BinaryMessage, out.Bytes())
			out.Release()
			if err != nil {
				return
			}
		}
	}))
	endpoint = "ws" + strings.TrimPrefix(server.URL, "http")
	defer func() { server.Close(); handlers.Wait() }()
	r := NewRuntime(context.Background(), player.Config{LoginURL: server.URL, Timeout: time.Second, BufferBytes: 1 << 20, MaxPending: 8})
	defer r.Close()
	loginCtx, cancel := context.WithCancel(context.Background())
	p, _, err := r.Login(loginCtx, "p1", player.LoginOptions{Credential: "alice", RoleID: 47})
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := r.FetchTicket(context.Background(), player.LoginOptions{Credential: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := r.ConnectAccount(context.Background(), "p2", ticket.Access(), player.LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if peer.Role().SessionID != 0 {
		t.Fatal("账号认证提前取得 SID")
	}
	if _, err = peer.Send(context.Background(), "PVP_Act", &cmd.PVP_Act{RoomId: 7}); err != session.ErrDisconnected {
		t.Fatal("尚未选角不可发送", err)
	}
	_, err = peer.SelectRole(context.Background(), 48)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Player("p1")
	if err != nil || got != p {
		t.Fatal("句柄未指向已登录玩家", err)
	}
	if err = p.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = r.Release("p1"); err != nil {
		t.Fatal(err)
	}
	if _, err = peer.Send(context.Background(), "PVP_Input", &cmd.PVP_Input{}); err == nil {
		t.Fatal("KCP 战斗输入误入大厅")
	}
	seq, err := peer.Send(context.Background(), "PVP_Act", &cmd.PVP_Act{RoomId: 7})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-actions:
		if got != seq || got <= 0 {
			t.Fatal("Due Client 请求序号不符", got, seq)
		}
	case <-time.After(time.Second):
		t.Fatal("回环服务未收到另一玩家的单向操作")
	}
	if _, err = r.Player("p1"); err == nil {
		t.Fatal("释放后句柄仍存在")
	}
	fresh, _, err := r.Login(context.Background(), "p1", player.LoginOptions{Credential: "alice", RoleID: 47})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan session.Update, 1)
	started := make(chan struct{}, 1)
	if err = peer.Submit(context.Background(), "System_Ping", &cmd.System_Ping{}, func(u session.Update) {
		if u.Phase == session.SendReturned {
			started <- struct{}{}
		}
		if u.Phase == session.Completed {
			done <- u
		}
	}); err != nil {
		t.Fatal("释放玩家误关共享网络", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("另一玩家没有发送")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-done:
		if u.Err == nil {
			t.Fatal("关闭伪装业务成功")
		}
	case <-time.After(time.Second):
		t.Fatal("关闭未结束在途请求")
	}
	if err = fresh.Restore(context.Background()); err == nil {
		t.Fatal("关闭后仍可恢复")
	}
	handlers.Wait()
	if opened.Load() != 3 || closed.Load() != 3 {
		t.Fatal("物理连接未全部关闭", opened.Load(), closed.Load())
	}
}
