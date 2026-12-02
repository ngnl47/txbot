package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
	"github.com/ngnl47/txbot/scenarios/lobby"
)

// 仅由本地编排设置环境；重启进程权限留在 Python 工具，不进入客户端运行层。
func TestGateRestartRelogin(t *testing.T) {
	dir := os.Getenv("TXBOT_RESTART_DIR")
	if dir == "" {
		t.Skip("需要正式本地入口与 Gate 重启编排")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := player.Config{LoginURL: os.Getenv("TXBOT_LOGIN_URL"), Credential: "debug:txbot-t1c", RoleName: "txbot", ServerID: 1001, Timeout: 10 * time.Second, MaxPending: 8, BufferBytes: 1 << 20}
	h := &http.Client{Timeout: c.Timeout}
	defer h.CloseIdleConnections()
	network := transport.New(ctx, c.BufferBytes, c.Timeout)
	defer network.Close()
	observer := &lobby.Observer{}
	old, url, _, err := player.Login(ctx, h, network, c, c.Credential, observer.Consume)
	if old != nil {
		defer old.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lobby.Run(ctx, old, old.Role().RoleID, observer); err != nil {
		t.Fatal(err)
	}
	snapshot, err := old.Call(ctx, "Bag_Get", &cmd.Bag_Get{})
	if err != nil {
		t.Fatal(err)
	}
	previous := old.Role()
	if err = old.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "restart-ready"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err = os.Stat(filepath.Join(dir, "restart-done"))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	// 新登录之前检查，防止顶号导致旧凭据失效而误判重启语义。
	if err = old.Restore(ctx, network, url); !errors.Is(err, session.ErrSessionEnded) {
		t.Fatalf("旧 SID 必须明确拒绝，得到 %v", err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	freshObserver := &lobby.Observer{}
	fresh, _, steps, err := player.Login(ctx, h, network, c, c.Credential, freshObserver.Consume)
	if fresh != nil {
		defer fresh.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range steps {
		if step == "CreateRole" {
			t.Fatal("重登重复建角")
		}
	}
	current := fresh.Role()
	if current.RoleID != previous.RoleID || current.SessionID == previous.SessionID {
		t.Fatal("重登未保持角色或未分配新 SID")
	}
	restored, err := fresh.Call(ctx, "Bag_Get", &cmd.Bag_Get{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot, restored) {
		t.Fatal("重登后背包快照不一致")
	}
	// 新 SID 重新订阅后再次收到 Notify→Pong；不继承旧 SID 的订阅或请求。
	if _, err = lobby.Run(ctx, fresh, current.RoleID, freshObserver); err != nil {
		t.Fatal(err)
	}
	if err = fresh.Close(); err != nil {
		t.Fatal(err)
	}
	t.Log("旧 SID 明确拒绝；新登录保持 RoleID、取得新 SID；Bag 快照一致；重新订阅及 Notify→Pong 通过；会话关闭完成")
}
