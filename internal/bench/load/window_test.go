package load

import (
	"context"
	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/session"
	"testing"
	"time"
)

func TestWindowCanceledKeepsFullPlan(t *testing.T) {
	start := time.Now().Add(time.Second)
	p, _ := NewPlan(start, 4, 20, time.Second)
	l, _ := report.NewLoadLedger("test", 0, 4, 20, start, start.Add(time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = RunRange(ctx, p, 0, p.Sessions, l, func(Slot) error { t.Error("取消后不能发送"); return nil })
	l.Finalize(time.Now())
	v := l.Snapshot()
	if v.Planned != 80 || v.NotSent[report.Aborted] != 80 {
		t.Fatalf("%+v", v)
	}
}

func TestWindowOnlyRunsAssignedGlobalRange(t *testing.T) {
	start := time.Now().Add(-2 * time.Second)
	p, _ := NewPlan(start, 4, 20, time.Second)
	l, _ := report.NewLoadLedger("shard", 2, 2, 20, start, start.Add(time.Second))
	if err := RunRange(context.Background(), p, 2, 2, l, func(Slot) error { t.Fatal("过期计划不能发送"); return nil }); err != nil {
		t.Fatal(err)
	}
	l.Finalize(time.Now())
	v := l.Snapshot()
	if v.Planned != 40 || v.NotSent[report.Missed] != 40 {
		t.Fatalf("%+v", v)
	}
}

func TestWindowDefersFullWithoutAdvancing(t *testing.T) {
	start := time.Now().Add(-200 * time.Millisecond)
	p, _ := NewPlan(start, 1, 20, time.Second)
	l, _ := report.NewLoadLedger("catchup", 0, 1, 20, start, start.Add(time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	err := RunRange(ctx, p, 0, 1, l, func(s Slot) error {
		calls++
		if calls == 1 {
			if s.Ordinal != 0 {
				t.Fatal(s)
			}
			return session.ErrPendingFull
		}
		if calls == 2 && s.Ordinal != 0 {
			t.Fatal("队满丢失首条")
		}
		if calls == 5 {
			cancel()
		}
		return nil
	})
	if err == nil || calls != 5 {
		t.Fatalf("%d %v", calls, err)
	}
}
