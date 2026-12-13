package session

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

type dialResult struct {
	conn     *fakeConn
	receiver transport.Receiver
}
type fakeDialer struct{ dialed chan dialResult }

func (d *fakeDialer) Dial(_ context.Context, _ string, r transport.Receiver) (transport.Connection, error) {
	c := &fakeConn{sent: make(chan transport.Message, 32)}
	d.dialed <- dialResult{c, r}
	return c, nil
}
func TestRestoreUsesLastAckAndRejectsOldCallbacks(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	defer s.Close()
	d := &fakeDialer{dialed: make(chan dialResult, 2)}
	done := make(chan error, 1)
	go func() { done <- s.Connect(context.Background(), d, "ws://gate", "ticket") }()
	old := <-d.dialed
	<-old.conn.sent
	old.receiver.Receive(transport.Message{Route: accountReady})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.RoleReady() {
		t.Fatal("账号就绪不能证明角色已在线")
	}
	go func() { _, err := s.LoginRole(context.Background(), 47); done <- err }()
	<-old.conn.sent
	old.receiver.Receive(transport.Message{Route: roleReady, Data: []byte(`{"roleID":47,"sessionID":9,"recoveryCredential":"recover"}`)})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	old.receiver.Receive(transport.Message{Route: downRoute, Data: envelope(t, 1, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	if !s.RoleReady() {
		t.Fatal("选角后角色应可操作")
	}
	if err := s.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if s.RoleReady() || s.Role().SessionID != 9 {
		t.Fatal("短断保留 SID，角色接入应失效")
	}
	go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
	next := <-d.dialed
	request := <-next.conn.sent
	var body struct {
		Token string `json:"token"`
		Ack   uint64 `json:"ack"`
	}
	_ = json.Unmarshal(request.Data, &body)
	if request.Route != 414 || body.Token != "recover" || body.Ack != 1 {
		t.Fatal(request, body)
	}
	old.receiver.Receive(transport.Message{Route: roleReady})
	old.receiver.Receive(transport.Message{Route: downRoute, Data: envelope(t, 999, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	old.receiver.Disconnected(errors.New("late old disconnect"))
	if s.Ack() != 1 {
		t.Fatal("旧 CID 回调推进了 Ack")
	}
	select {
	case err := <-done:
		t.Fatal("旧 Ready 完成新接入", err)
	default:
	}
	next.receiver.Receive(transport.Message{Route: roleReady})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	next.receiver.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{})})
	if !s.RoleReady() || s.Ack() != 2 || s.Role().SessionID != 9 {
		t.Fatal("未延续 SID/Ack")
	}
	next.receiver.Disconnected(ErrDisconnected)
	if s.RoleReady() {
		t.Fatal("远端断开后仍报告角色在线")
	}
}

func TestLateResponseAfterRestoreDoesNotCompleteNewRequest(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	defer s.Close()
	old := &fakeConn{sent: make(chan transport.Message, 32)}
	attachTest(s, old)
	s.current.ready = true
	s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "recover"}
	done := make(chan error, 1)
	go func() {
		_, err := s.Call(context.Background(), "System_Ping", &cmd.System_Ping{ProbeID: 1})
		done <- err
	}()
	first := <-old.sent
	s.current.Disconnected(ErrDisconnected)
	if err := <-done; !errors.Is(err, ErrDisconnected) {
		t.Fatal("旧请求没有结束", err)
	}
	d := &fakeDialer{dialed: make(chan dialResult, 1)}
	go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
	next := <-d.dialed
	request := <-next.conn.sent
	if request.Route != restoreRoute {
		t.Fatal("恢复重投了业务请求")
	}
	next.receiver.Receive(transport.Message{Route: roleReady})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	go func() {
		v, err := s.Call(context.Background(), "System_Ping", &cmd.System_Ping{ProbeID: 2})
		if err == nil && v.(*cmd.System_Pong).ProbeID != 2 {
			err = errors.New("wrong result")
		}
		done <- err
	}()
	second := <-next.conn.sent
	if second.Seq <= first.Seq {
		t.Fatal("跨接入复用了请求序号")
	}
	next.receiver.Receive(transport.Message{Route: downRoute, Data: envelope(t, 1, first.Route, first.Seq, "System_Pong", &cmd.System_Pong{ProbeID: 1})})
	select {
	case err := <-done:
		t.Fatal("迟到响应完成新请求", err)
	default:
	}
	next.receiver.Receive(transport.Message{Route: downRoute, Data: envelope(t, 2, second.Route, second.Seq, "System_Pong", &cmd.System_Pong{ProbeID: 2})})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.Ack() != 2 {
		t.Fatal("迟到响应未正常消费")
	}
}

func TestFailedConsumptionIsReplayedAfterRestore(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	attempts := 0
	s := New(Options{MaxPending: 8, Timeout: time.Second, Consume: func(Event) error {
		attempts++
		if attempts == 1 {
			return errors.New("consume failed")
		}
		return nil
	}})
	defer s.Close()
	old := &fakeConn{sent: make(chan transport.Message, 16)}
	attachTest(s, old)
	s.current.ready = true
	s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "recover"}
	payload := envelope(t, 1, cmd.CmdDescriptors["GlobalNotify"].RouteID, 0, "GlobalNotify", &cmd.GlobalNotify{Num: 1})
	s.current.Receive(transport.Message{Route: downRoute, Data: payload})
	if s.Ack() != 0 {
		t.Fatal("消费失败仍然确认")
	}
	d := &fakeDialer{dialed: make(chan dialResult, 1)}
	done := make(chan error, 1)
	go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
	next := <-d.dialed
	request := <-next.conn.sent
	var body struct {
		Ack uint64 `json:"ack"`
	}
	_ = json.Unmarshal(request.Data, &body)
	if body.Ack != 0 {
		t.Fatal("恢复跳过了失败消费")
	}
	next.receiver.Receive(transport.Message{Route: roleReady})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	next.receiver.Receive(transport.Message{Route: downRoute, Data: payload})
	if attempts != 2 || s.Ack() != 1 {
		t.Fatal("失败消费没有重新交付", attempts, s.Ack())
	}
}

func TestCloseDuringRestoreReleasesWait(t *testing.T) {
	s := New(Options{MaxPending: 8, Timeout: time.Second})
	old := &fakeConn{sent: make(chan transport.Message, 8)}
	attachTest(s, old)
	s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "recover"}
	s.current.Disconnected(ErrDisconnected)
	d := &fakeDialer{dialed: make(chan dialResult, 1)}
	done := make(chan error, 1)
	go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
	next := <-d.dialed
	<-next.conn.sent
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("恢复等待未释放")
	}
	next.receiver.Receive(transport.Message{Route: roleReady})
	if err := s.Restore(context.Background(), d, "ws://gate"); !errors.Is(err, ErrClosed) {
		t.Fatal("关闭后仍可恢复", err)
	}
}

// 拒绝恢复必须与超时/断网区分，不能将不可达误判为允许新登录。
func TestRestoreRejectionClosesAttachment(t *testing.T) {
	for _, tc := range []struct {
		route int32
		want  error
	}{{rejected, ErrRejected}, {ended, ErrSessionEnded}} {
		t.Run(tc.want.Error(), func(t *testing.T) {
			s := New(Options{Timeout: time.Second, MaxPending: 8})
			defer s.Close()
			s.role = Role{RoleID: 47, SessionID: 9, RecoveryCredential: "old"}
			d := &fakeDialer{dialed: make(chan dialResult, 1)}
			done := make(chan error, 1)
			go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
			next := <-d.dialed
			<-next.conn.sent
			next.receiver.Receive(transport.Message{Route: tc.route, Data: []byte(`{"error":"expired"}`)})
			if err := <-done; !errors.Is(err, tc.want) {
				t.Fatalf("需要明确拒绝，得到 %v", err)
			}
			s.mu.Lock()
			pending := len(s.pending)
			ready := s.current.ready
			s.mu.Unlock()
			if next.conn.closes.Load() != 1 {
				t.Fatal("拒绝后未关闭物理连接")
			}
			if pending != 0 || ready {
				t.Fatal("拒绝后仍有请求或可用连接")
			}
			if s.Role().SessionID != 9 {
				t.Fatal("拒绝恢复不应自动创建 SID")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if err := s.Restore(context.Background(), d, "ws://gate"); !errors.Is(err, ErrClosed) {
				t.Fatal(err)
			}

		})
	}
}

func TestLogoutConfirmationAndOfflineToken(t *testing.T) {
	for _, offline := range []bool{false, true} {
		s := New(Options{MaxPending: 4, Timeout: time.Second})
		defer s.Close()
		d := &fakeDialer{dialed: make(chan dialResult, 1)}
		old := &fakeConn{sent: make(chan transport.Message, 3)}
		attachTest(s, old)
		s.current.ready = true
		s.role = Role{RoleID: 1, SessionID: 2, RecoveryCredential: "original"}
		link := dialResult{old, s.current}
		if offline {
			if err := s.Disconnect(); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- s.Logout(context.Background(), d, "ws://gate") }()
		if offline {
			link = <-d.dialed
		}
		m := <-link.conn.sent
		var body struct{ Token string }
		if m.Route != 418 || json.Unmarshal(m.Data, &body) != nil || (offline && body.Token != "original") || (!offline && body.Token != "") {
			t.Fatal(m)
		}
		link.receiver.Receive(transport.Message{Route: 419})
		link.receiver.Disconnected(ErrDisconnected)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if link.conn.closes.Load() != 1 {
			t.Fatal("未回收连接")
		}
		go func() { done <- s.Restore(context.Background(), d, "ws://gate") }()
		retry := <-d.dialed
		if m := <-retry.conn.sent; m.Route != 414 {
			t.Fatal(m)
		}
		retry.receiver.Receive(transport.Message{Route: 421})
		if err := <-done; !errors.Is(err, ErrSessionEnded) {
			t.Fatal(err)
		}
	}
}
