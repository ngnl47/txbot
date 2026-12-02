package load

import (
	"encoding/json"
	"github.com/ngnl47/txbot/internal/bench/report"
	"testing"
	"time"
)

func TestOfflinePlanLedger(t *testing.T) {
	start := time.Unix(100, 0)
	p, _ := NewPlan(start, 4, 20, 2*time.Second)
	l, _ := report.NewLoadLedger("t3a-offline", 0, 4, p.PerSession, start, start.Add(p.Duration))
	for id := int64(0); id < 4; id++ {
		c, _ := p.Cursor(id)
		// 迟到后从首条追赶，显式准入拒绝仍保留统计闭合断言。
		missed, slot := c.Advance(p.At(id, 3))
		if missed != 0 {
			t.Fatal(missed)
		}
		for slot != nil {
			if slot.Ordinal == 4 {
				if err := l.Skip(id, 4, 1, report.PendingFull); err != nil {
					t.Fatal(err)
				}
			} else {
				a, err := l.Begin(id, slot.Ordinal, slot.At, slot.At)
				if err != nil {
					t.Fatal(err)
				}
				if err = l.Sent(a, slot.At.Add(time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				if err = l.Finish(a, report.Success, slot.At.Add(70*time.Millisecond)); err != nil {
					t.Fatal(err)
				}
			}
			if slot.Ordinal+1 == p.PerSession {
				break
			}
			_, slot = c.Advance(p.At(id, slot.Ordinal+1))
		}
	}
	l.Finalize(start.Add(3 * time.Second))
	r := l.Snapshot()
	if r.Planned != 160 || r.Attempted != 156 || r.Terminal[report.Success] != 156 || r.NotSent[report.Missed] != 0 || r.NotSent[report.PendingFull] != 4 || r.Pending != 0 {
		t.Fatalf("%+v", r)
	}
	if r.InWindow+r.InCleanup != 156 || r.InCleanup == 0 {
		t.Fatal("丢失窗口外完成")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("LOAD_REPORT=%s", raw)
}
