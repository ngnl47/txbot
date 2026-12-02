package load

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

type testDialer struct {
	receiver transport.Receiver
	sent     chan transport.Message
	block    chan struct{}
	once     sync.Once
}

func (c *testDialer) Dial(_ context.Context, _ string, r transport.Receiver) (transport.Connection, error) {
	c.receiver = r
	return c, nil
}
func (c *testDialer) Send(m transport.Message) error {
	switch m.Route {
	case 410:
		c.receiver.Receive(transport.Message{Route: 411})
	case 412:
		c.receiver.Receive(transport.Message{Route: 415, Data: []byte(`{"roleID":1,"sessionID":9,"recoveryCredential":"test"}`)})
	case 416:
	default:
		c.sent <- m
		if c.block != nil {
			<-c.block
		}
	}
	return nil
}
func (c *testDialer) Close() error {
	c.once.Do(func() {
		if c.block != nil {
			close(c.block)
		}
	})
	return nil
}
func readySession(t *testing.T, c *testDialer) *session.Session {
	t.Helper()
	s := session.New(session.Options{MaxPending: 1, Timeout: time.Second})
	if err := s.Connect(context.Background(), c, "test", "ticket"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoginRole(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); s.Close() })
	return s
}
func waitReport(t *testing.T, l *report.LoadLedger, ready func(report.LoadResult) bool) {
	t.Helper()
	deadline := time.After(time.Second)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if ready(l.Snapshot()) {
			return
		}
		select {
		case <-deadline:
			t.Fatal(l.Snapshot())
		case <-tick.C:
		}
	}
}
func TestDispatcherIsolationAndLedger(t *testing.T) {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4)))
	ca := &testDialer{sent: make(chan transport.Message, 8), block: make(chan struct{})}
	cb := &testDialer{sent: make(chan transport.Message, 8)}
	a, b := readySession(t, ca), readySession(t, cb)
	start := time.Now()
	l, _ := report.NewLoadLedger("dispatch", 0, 2, 2, start, start.Add(time.Second))
	failures := make(chan error, 8)
	onError := func(err error) { failures <- err }
	da, db := Dispatcher{Session: a, Ledger: l, ReportError: onError}, Dispatcher{Session: b, Ledger: l, ReportError: onError}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := da.Submit(ctx, Slot{0, 0, start}, "Bag_Get", nil); err != nil {
		t.Fatal(err)
	}
	<-ca.sent
	if err := da.Submit(ctx, Slot{0, 1, start}, "Bag_Get", nil); !errors.Is(err, session.ErrPendingFull) {
		t.Fatal(err)
	}
	if err := db.Submit(context.Background(), Slot{1, 0, start}, "Bag_Get", nil); err != nil {
		t.Fatal(err)
	}
	var req transport.Message
	select {
	case req = <-cb.sent:
	case <-time.After(time.Second):
		t.Fatal("慢会话阻塞计划入口")
	}
	body, err := cmd.EncodeBONCommand("Bag_GetResp", &cmd.Bag_GetResp{})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := packet.PackMessage(req.Route, req.Seq, body)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 8+len(frame.Bytes()))
	binary.BigEndian.PutUint64(raw, 1)
	copy(raw[8:], frame.Bytes())
	frame.Release()
	cb.receiver.Receive(transport.Message{Route: 417, Data: raw})
	cancel()
	waitReport(t, l, func(r report.LoadResult) bool {
		return r.Terminal[report.Success] == 1 && r.Terminal[report.Canceled] == 1
	})
	ca.Close()
	a.Close()
	b.Close()
	l.Finalize(time.Now())
	r := l.Snapshot()
	if r.NetworkStarted != 2 || r.CapacityWaits != 1 || r.Planned != 4 || r.Attempted != 2 || r.NotSent[report.PendingFull] != 0 || r.NotSent[report.Aborted] != 2 || r.Pending != 0 {
		t.Fatal(r)
	}
	select {
	case err := <-failures:
		t.Fatal(err)
	default:
	}
}

func TestDispatchAfterWindowAccountsMissed(t *testing.T) {
	start := time.Now().Add(-2 * time.Second)
	ledger, _ := report.NewLoadLedger("ended", 0, 1, 1, start, start.Add(time.Second))
	d := Dispatcher{Ledger: ledger}
	if err := d.Submit(context.Background(), Slot{Session: 0, Ordinal: 0, At: start}, "System_Ping", nil); err != nil {
		t.Fatal(err)
	}
	if v := ledger.Snapshot(); v.NotSent[report.Missed] != 1 || v.Attempted != 0 {
		t.Fatalf("%+v", v)
	}
}
