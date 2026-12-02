package session

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/ngnl47/txbot/modules/transport"
)

// 使用真实 Due WS 接收远端断链；区别于客户端主动 Disconnect 的正常关闭。
func TestRemoteSocketLossRestoresOriginalSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client := transport.New(ctx, 1<<20, time.Second)
	defer client.Close()
	var connections atomic.Int32
	var handlers sync.WaitGroup
	resumed := make(chan uint64, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		number := connections.Add(1)
		send := func(route, seq int32, body []byte) error {
			buf, err := packet.PackMessage(route, seq, body)
			if err != nil {
				return err
			}
			defer buf.Release()
			return ws.WriteMessage(websocket.BinaryMessage, buf.Bytes())
		}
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
			body := append([]byte(nil), payload.Bytes()...)
			buf.Release()
			switch route {
			case accountOpen:
				err = send(accountReady, seq, nil)
			case accountRequest:
				err = send(roleReady, seq, []byte(`{"roleID":47,"sessionID":9,"recoveryCredential":"recover"}`))
			case restoreRoute:
				var input struct {
					Token string `json:"token"`
					Ack   uint64 `json:"ack"`
				}
				if json.Unmarshal(body, &input) != nil || input.Token != "recover" {
					return
				}
				resumed <- input.Ack
				err = send(roleReady, seq, nil)
			case cmd.CmdDescriptors["System_Ping"].RouteID:
				if number == 1 {
					_ = ws.UnderlyingConn().Close()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}))
	// httptest 不等待已升级的 WS Handler；退出测试前等待其停止读取全局 Packer。
	defer func() { server.Close(); handlers.Wait() }()
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	defer s.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	if err := s.Connect(ctx, client, url, "ticket"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoginRole(ctx, 47); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Call(ctx, "System_Ping", &cmd.System_Ping{ProbeID: 1}); err == nil {
		t.Fatal("断链请求不应成功")
	}
	if err := s.Restore(ctx, client, url); err != nil {
		t.Fatal("远端断链后恢复失败", err)
	}
	select {
	case ack := <-resumed:
		if ack != 0 {
			t.Fatal(ack)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if connections.Load() != 2 || s.Role().SessionID != 9 {
		t.Fatal("恢复没有沿用逻辑会话")
	}
}
