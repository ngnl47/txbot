package load

import (
	"context"
	"errors"
	"fmt"
	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/session"
	"runtime"
	"sync"
	"time"
)

// RunRange 每会话一个计划协程，Submit 不等待发送或响应；允许延后首次发送，不重投。
// 结束后由调用方等待请求收尾，再关闭会话和清算账本。
func RunRange(ctx context.Context, p Plan, first, count int64, ledger *report.LoadLedger, submit func(Slot) error) error {
	if first < 0 || count <= 0 || first > p.Sessions || count > p.Sessions-first {
		return fmt.Errorf("无效分片范围")
	}
	if delay := time.Until(p.Start); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	record := func(err error) {
		if err != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}
	}
	for id := first; id < first+count; id++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			cursor, _ := p.Cursor(id)
			next := int64(0)

			// 每轮批量追赶，不为每条消息或全局相位安排精确定时器。
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for next < p.PerSession {
				if ctx.Err() != nil {
					record(ctx.Err())
					return
				}
				blocked := false
				for batch := 0; batch < 16 && next < p.PerSession; batch++ {
					if ctx.Err() != nil {
						record(ctx.Err())
						return
					}
					missed, slot := cursor.Advance(time.Now())
					if missed > 0 {
						record(ledger.Skip(id, next, missed, report.Missed))
						next += missed
					}
					if slot == nil {
						blocked = true
						break
					}
					err := submit(*slot)
					if errors.Is(err, session.ErrPendingFull) {
						cursor.next--
						blocked = true
						break
					}
					record(err)
					next = slot.Ordinal + 1
				}
				if next == p.PerSession {
					break
				}
				if blocked {
					select {
					case <-ctx.Done():
						record(ctx.Err())
						return
					case <-ticker.C:
					}
				} else {
					runtime.Gosched()
				}
			}

		}(id)
	}
	wg.Wait()
	// 最后一条计划在窗口末尾之前，仍等到统一正式窗口终点。
	if delay := time.Until(p.Start.Add(p.Duration)); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			record(ctx.Err())
		}
	}
	return firstErr
}
