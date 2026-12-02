package load

import (
	"testing"
	"time"
)

func TestPlanSlotsAndShards(t *testing.T) {
	start := time.Unix(100, 0)
	p, err := NewPlan(start, 4, 20, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for id := int64(0); id < 4; id++ {
		c, err := p.Cursor(id)
		if err != nil {
			t.Fatal(err)
		}
		for n := int64(0); n < 40; n++ {
			at := p.At(id, n)
			if n == 0 && at.Sub(start) != 0 {
				t.Fatal(at)
			}
			skipped, slot := c.Advance(at)
			if skipped != 0 || slot == nil || slot.Ordinal != n {
				t.Fatal(skipped, slot)
			}
			if k, s := c.Advance(at); k != 0 || s != nil {
				t.Fatal("重复时钟重复发起")
			}
			total++
		}
		if k, s := c.Advance(start.Add(2 * time.Second)); k != 0 || s != nil {
			t.Fatal(k, s)
		}
	}
	if total != p.Total() || total != 160 {
		t.Fatal(total)
	}
	// 分片使用全局身份，累计计划与单机一致。
	for _, ids := range [][]int64{{0, 1}, {2, 3}} {
		for _, id := range ids {
			c, _ := p.Cursor(id)
			_, s := c.Advance(p.At(id, 0))
			if s == nil || s.Session != id {
				t.Fatal(s)
			}
		}
	}
}
func TestJumpCatchesUpInOrder(t *testing.T) {
	start := time.Unix(100, 0)
	p, _ := NewPlan(start, 4, 20, 2*time.Second)
	c, _ := p.Cursor(0)
	if k, s := c.Advance(start.Add(-time.Second)); k != 0 || s != nil {
		t.Fatal("预热进入计划")
	}
	k, s := c.Advance(start.Add(175 * time.Millisecond))
	if k != 0 || s == nil || s.Ordinal != 0 {
		t.Fatal(k, s)
	}
	k, s = c.Advance(start.Add(2 * time.Second))
	if k != 39 || s != nil {
		t.Fatal(k, s)
	}
	if k, s = c.Advance(start.Add(3 * time.Second)); k != 0 || s != nil {
		t.Fatal("截止重复计数")
	}
	if p.Total() != 160 {
		t.Fatal("缩小分母")
	}
}

func TestShardTotalsAndFractionalPeriod(t *testing.T) {
	p, err := NewPlan(time.Unix(100, 0), 7, 3, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, bounds := range [][2]int64{{0, 2}, {2, 7}} {
		for id := bounds[0]; id < bounds[1]; id++ {
			c, _ := p.Cursor(id)
			for n := int64(0); n < p.PerSession; n++ {
				missed, s := c.Advance(p.At(id, n))
				if missed != 0 || s == nil || s.Ordinal != n || !s.At.Before(p.Start.Add(p.Duration)) {
					t.Fatal(missed, s)
				}
				sum++
			}
		}
	}
	if sum != p.Total() || sum != 42 {
		t.Fatal(sum)
	}
}

func TestCatchUpPreservesOriginalTime(t *testing.T) {
	start := time.Unix(100, 0)
	p, _ := NewPlan(start, 1, 20, time.Second)
	c, _ := p.Cursor(0)
	for n := int64(0); n < 4; n++ {
		missed, s := c.Advance(start.Add(175 * time.Millisecond))
		if missed != 0 || s == nil || s.Ordinal != n || !s.At.Equal(start.Add(time.Duration(n)*50*time.Millisecond)) {
			t.Fatalf("%d %+v", missed, s)
		}
	}
	if _, s := c.Advance(start.Add(175 * time.Millisecond)); s != nil {
		t.Fatal("不能提前发送")
	}
}
