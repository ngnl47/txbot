package player

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/login"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

// 此夹具只验证玩家 API 的接线；SID 故障矩阵仍由 session 测试负责。
type playerWire struct {
	token          string
	accessStarted  chan struct{}
	accessCalls    int
	mu             sync.Mutex
	links          []*playerLink
	creates, calls int
	restoreAck     uint64
	closeErr       error
}
type playerLink struct {
	wire     *playerWire
	receiver transport.Receiver
	closed   bool
	down     uint64
}

func (w *playerWire) Dial(_ context.Context, _ string, r transport.Receiver) (transport.Connection, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := &playerLink{wire: w, receiver: r}
	w.links = append(w.links, l)
	return l, nil
}
func (l *playerLink) Close() error {
	l.wire.mu.Lock()
	defer l.wire.mu.Unlock()
	l.closed = true
	return l.wire.closeErr
}
func (l *playerLink) Send(m transport.Message) error {
	w := l.wire
	w.mu.Lock()
	defer w.mu.Unlock()
	switch m.Route {
	case 410:
		var auth struct{ Token string }
		if err := json.Unmarshal(m.Data, &auth); err != nil {
			return err
		}
		w.token = auth.Token
		l.receiver.Receive(transport.Message{Route: 411})
	case 412:
		var q struct {
			Op     string
			RoleID int64
		}
		if err := json.Unmarshal(m.Data, &q); err != nil {
			return err
		}
		if q.Op == "CreateRole" {
			w.creates++
			l.receiver.Receive(transport.Message{Route: 413, Data: []byte(`{"roleID":47}`)})
			break
		}
		b, _ := json.Marshal(session.Role{RoleID: q.RoleID, SessionID: q.RoleID + 100, RecoveryCredential: "recover"})
		l.receiver.Receive(transport.Message{Route: 415, Data: b})
	case 414:
		var q struct{ Ack uint64 }
		if err := json.Unmarshal(m.Data, &q); err != nil {
			return err
		}
		w.restoreAck = q.Ack
		l.down = q.Ack
		l.receiver.Receive(transport.Message{Route: 415})
	case cmd.CmdDescriptors["FightRoom_Access"].RouteID:
		w.accessCalls++
		if w.accessStarted != nil {
			w.accessStarted <- struct{}{}
		}
	case cmd.CmdDescriptors["System_Ping"].RouteID:
		w.calls++
		l.down++
		b, err := cmd.EncodeBONCommand("System_Pong", &cmd.System_Pong{ProbeID: 7})
		if err != nil {
			return err
		}
		frame, err := packet.PackMessage(m.Route, m.Seq, b)
		if err != nil {
			return err
		}
		defer frame.Release()
		body := make([]byte, 8+frame.Len())
		binary.BigEndian.PutUint64(body, l.down)
		copy(body[8:], frame.Bytes())
		l.receiver.Receive(transport.Message{Route: 417, Data: body})
	}
	return nil
}
func playerLoginServer(t *testing.T, roles string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accountID":1,"ticket":"ticket","roles":` + roles + `,"gateTarget":{"endpoints":{"gate.websocket":"ws://gate"}}}`))
	}))
	t.Cleanup(s.Close)
	return s
}
func TestPlayerOperationsKeepSessionAndRestore(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	h := playerLoginServer(t, `[{"roleID":47},{"roleID":48}]`)
	w := &playerWire{}
	c := Config{LoginURL: h.URL, Timeout: time.Second, MaxPending: 8}
	p, _, err := Login(context.Background(), h.Client(), Networks{Lobby: w}, c, LoginOptions{Credential: "alice", RoleID: 48, Observe: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	peer, _, err := Login(context.Background(), h.Client(), Networks{Lobby: w}, c, LoginOptions{Credential: "bob", RoleID: 47})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	original := p.Role()
	for i := 0; i < 2; i++ {
		if _, err = p.Call(context.Background(), "System_Ping", &cmd.System_Ping{ProbeID: 7}); err != nil {
			t.Fatal(err)
		}
	}
	if p.Ack() != 2 || peer.Ack() != 0 || p.Role().RoleID != 48 {
		t.Fatal("玩家状态未独立保留")
	}
	o, err := p.Observation()
	if err != nil || o.UpAttempts != 2 || o.Consumed != 2 || len(o.Frames) != 2 {
		t.Fatal(o, err)
	}
	if err = p.PauseConsumption(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(peer.PauseConsumption(), session.ErrObservationDisabled) {
		t.Fatal("其他玩家意外开启观测")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = p.Call(canceled, "System_Ping", &cmd.System_Ping{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = p.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if err = p.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p.Role() != original || p.Ack() != 2 {
		t.Fatal("恢复未沿用 SID/Ack")
	}
	if _, err = peer.Call(context.Background(), "System_Ping", &cmd.System_Ping{ProbeID: 7}); err != nil {
		t.Fatal(err)
	}
	next, err := p.Observation()
	if err != nil || !next.Paused || next.Generation == o.Generation || next.UpAttempts != 0 || next.RestoreAck != 2 || len(next.Frames) != 0 {
		t.Fatal(next, err)
	}
	if err = p.ResumeConsumption(context.Background(), next.Generation); err != nil {
		t.Fatal(err)
	}
	if err = p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Call(context.Background(), "System_Ping", &cmd.System_Ping{}); !errors.Is(err, session.ErrClosed) {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.links) != 3 || w.calls != 3 || w.creates != 0 || w.restoreAck != 2 || w.links[1].closed {
		t.Fatal("重复发送、额外建角或误关其他玩家", w)
	}
}
func TestPlayerRoleSelectionAndFailureOwnership(t *testing.T) {
	for _, tt := range []struct {
		name, roles           string
		role                  int64
		wantCreate, wantError bool
	}{
		{"指定角色不属于账号", `[{"roleID":47}]`, 99, false, true},
		{"负数角色", `[]`, -1, false, true},
		{"默认选择首个角色", `[{"roleID":47}]`, 0, false, false},
		{"无角色时创建", `[]`, 0, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := playerLoginServer(t, tt.roles)
			w := &playerWire{}
			p, _, err := Login(context.Background(), h.Client(), Networks{Lobby: w}, Config{LoginURL: h.URL, Timeout: time.Second, MaxPending: 8}, LoginOptions{Credential: "alice", RoleID: tt.role})
			if (err != nil) != tt.wantError {
				t.Fatal(err)
			}
			if tt.wantError {
				if p != nil || len(w.links) != 0 {
					t.Fatal("无效选角不应拨号或返回半成品")
				}
				return
			}
			if err = p.Close(); err != nil {
				t.Fatal(err)
			}
			if (w.creates == 1) != tt.wantCreate || p.Role().RoleID != 47 {
				t.Fatal("选角错误")
			}
		})
	}
}

func TestPlayerFailedLoginClosesPartialClient(t *testing.T) {
	h := playerLoginServer(t, `[{"roleID":47}]`)
	closeErr := errors.New("close failed")
	w := &playerWire{closeErr: closeErr}
	ctx, cancel := context.WithCancel(context.Background())
	p, _, err := Login(ctx, h.Client(), Networks{Lobby: cancelAfterDial{wire: w, cancel: cancel}}, Config{LoginURL: h.URL, Timeout: time.Second, MaxPending: 8}, LoginOptions{Credential: "alice"})
	if p != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, closeErr) {
		t.Fatal("失败清理及错误传回错误", p, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.links) != 1 || !w.links[0].closed {
		t.Fatal("半成品未关闭")
	}
}

type cancelAfterDial struct {
	wire   *playerWire
	cancel context.CancelFunc
}

func (d cancelAfterDial) Dial(ctx context.Context, url string, r transport.Receiver) (transport.Connection, error) {
	c, err := d.wire.Dial(ctx, url, r)
	d.cancel()
	return c, err
}

func TestConcurrentEnterDoesNotIssueSecondCredential(t *testing.T) {
	w := &playerWire{accessStarted: make(chan struct{}, 2)}
	s := session.New(session.Options{Timeout: time.Second, MaxPending: 8})
	if err := s.Connect(context.Background(), w, "ws://test", "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoginRole(context.Background(), 47); err != nil {
		t.Fatal(err)
	}
	p := &Client{session: s, battle: battle.New(nil, battle.Options{Timeout: time.Second})}
	defer p.Close()
	done := make(chan error, 1)
	go func() { _, err := p.EnterBattle(context.Background(), 7, false); done <- err }()
	<-w.accessStarted
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := p.EnterBattle(ctx, 7, false); !errors.Is(err, battle.ErrBusy) {
		t.Errorf("第二次进入未在领取凭据前拒绝: %v", err)
	}
	if _, err := p.ProbeBattle(ctx); !errors.Is(err, battle.ErrBusy) {
		t.Errorf("探测穿插进入链: %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	w.mu.Lock()
	count := w.accessCalls
	w.mu.Unlock()
	if count != 1 {
		t.Fatalf("发出了 %d 次 Grant", count)
	}
}

func TestAccountStepsWithIssuedTicket(t *testing.T) {
	ctx := context.Background()
	wire := &playerWire{}
	p, err := ConnectAccount(ctx, Networks{Lobby: wire}, Config{Timeout: time.Second, MaxPending: 4}, login.Access{Endpoint: "ws://selected", Token: "borrow"}, LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	id, err := p.CreateRole(ctx, "new")
	if err != nil || id != 47 || p.Role().SessionID != 0 {
		t.Fatal(id, err)
	}
	role, err := p.SelectRole(ctx, id)
	if err != nil || role.SessionID != 147 || p.GateURL() != "ws://selected" {
		t.Fatal(role, err)
	}
	if _, err = p.CreateRole(ctx, "again"); err == nil {
		t.Fatal("选角后仍可建角")
	}
	if _, err = p.SelectRole(ctx, id); err == nil {
		t.Fatal("重复选角")
	}
	wire.mu.Lock()
	defer wire.mu.Unlock()
	if wire.creates != 1 || len(wire.links) != 1 || wire.token != "borrow" {
		t.Fatal("票据或请求次数不符")
	}
}

func TestLoginTargetAndRoleOrigin(t *testing.T) {
	ctx := context.Background()
	var issued int
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/login/server-list" {
			w.Write([]byte(`{"servers":[{"id":1},{"id":2},{"id":1001}]}`))
			return
		}
		var req login.Request
		if r.URL.Path != "/v1/sessions" || json.NewDecoder(r.Body).Decode(&req) != nil || req.ServerID != 1 || req.Credential != "alice" {
			t.Error("未使用指定服或凭据")
			w.WriteHeader(400)
			return
		}
		issued++
		w.Write([]byte(`{"ticket":"ticket-a","accountID":3,"serverID":1,"roles":[{"roleID":47,"serverID":2}],"gateTarget":{"instanceID":"gate-a","endpoints":{"gate.websocket":"gate:123"}}}`))
	}))
	defer h.Close()
	ids, err := login.ServerIDs(ctx, h.Client(), h.URL)
	if err != nil || len(ids) != 3 || ids[2] != 1001 {
		t.Fatal(ids, err)
	}
	cfg := Config{LoginURL: "http://unused.invalid", ServerID: 1001, MaxPending: 4, Timeout: time.Second}
	opts := LoginOptions{Credential: "alice", LoginURL: h.URL, ServerID: 1}
	ticket, err := FetchTicket(ctx, h.Client(), cfg, opts)
	if err != nil || ticket.ServerID != 1 || len(ticket.Roles) != 1 || ticket.Roles[0].ServerID != 2 || ticket.GateTarget.InstanceID != "gate-a" {
		t.Fatal("取票或出生服错误", err)
	}
	wire := &playerWire{}
	p, _, err := Login(ctx, h.Client(), Networks{Lobby: wire}, cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.GateURL() != "ws://gate:123" || p.Role().RoleID != 47 || issued != 2 || wire.creates != 0 {
		t.Fatal("一键登录重复取票或建角")
	}
}
