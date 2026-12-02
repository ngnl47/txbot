package traffic

import (
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/session"
	"testing"
	"time"
)

func TestProbeCountsOrderAndCutoff(t *testing.T) {
	start := time.Now()
	o := NewObserver(40, 50)
	o.Start(start, start.Add(time.Second), start.Add(11*time.Second))
	at := start.Add(time.Millisecond)
	feed := func(v any) error { return o.consume(session.Event{Value: v}, at) }
	// Probe 3 为首个正式请求，奇数应有两条通知。
	if err := feed(&cmd.System_ProbeNotify{ProbeID: 3}); err != nil {
		t.Fatal(err)
	}
	if err := feed(&cmd.System_ProbeNotify{ProbeID: 3}); err != nil {
		t.Fatal(err)
	}
	if err := feed(&cmd.System_Pong{ProbeID: 3, ServerTime: 1}); err != nil {
		t.Fatal(err)
	}
	if err := feed(&cmd.System_Pong{ProbeID: 3, ServerTime: 1}); err == nil {
		t.Fatal("重复响应未拒绝")
	}
	r := o.Snapshot()
	if r.Notifications != 2 || r.Responses != 1 || r.Invalid != 1 {
		t.Fatal(r)
	}
	other := NewObserver(40, 50)
	other.Start(start, start.Add(time.Second), start.Add(11*time.Second))
	if err := other.consume(session.Event{Value: &cmd.System_Pong{ProbeID: 3, ServerTime: 1}}, at); err == nil {
		t.Fatal("Notify 未到先收到 Pong")
	}
	late := NewObserver(40, 50)
	late.Start(start, start.Add(time.Second), start.Add(11*time.Second))
	if err := late.consume(session.Event{Value: &cmd.System_ProbeNotify{ProbeID: 3}}, start.Add(12*time.Second)); err != nil {
		t.Fatal(err)
	}
	if late.Snapshot().BeyondDeadline != 1 || late.Snapshot().Notifications != 0 {
		t.Fatal(late.Snapshot())
	}
}

func TestPongOnlyRejectsUnexpectedNotify(t *testing.T) {
	start := time.Now()
	o := NewObserver(20, 20)
	o.Start(start, start.Add(time.Second), start.Add(11*time.Second))
	if err := o.consume(session.Event{Value: &cmd.System_Pong{ProbeID: 3, ServerTime: 1}}, start.Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := o.consume(session.Event{Value: &cmd.System_ProbeNotify{ProbeID: 4}}, start.Add(time.Millisecond)); err == nil {
		t.Fatal("20/20不允许额外通知")
	}
	if v := o.Snapshot(); v.Responses != 1 || v.Notifications != 0 || v.Invalid != 1 {
		t.Fatal(v)
	}
}
