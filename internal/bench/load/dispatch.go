package load

import (
	"context"
	"errors"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/session"
)

// Dispatcher 只将已到期槽位交给现有 session；不持有第二套请求表或网络循环。
// ReportError 接收统计契约错误，必须非阻塞且支持并发；业务结果进入 Ledger。
type Dispatcher struct {
	Session interface {
		Submit(context.Context, string, any, func(session.Update)) error
	}
	Ledger       *report.LoadLedger
	ReportError  func(error)
	ExpectedDown func(Slot) int64
	Observe      func(Slot, session.Update)
}

func (d *Dispatcher) Submit(ctx context.Context, slot Slot, name string, body any) error {
	a, err := d.Ledger.Begin(slot.Session, slot.Ordinal, slot.At, time.Now())
	if errors.Is(err, report.ErrWindowEnded) {
		return d.Ledger.Skip(slot.Session, slot.Ordinal, 1, report.Missed)
	}
	if err != nil {
		return err
	}
	record := func(err error) {
		if err != nil {
			d.ReportError(err)
		}
	}
	err = d.Session.Submit(ctx, name, body, func(e session.Update) {
		if d.Observe != nil {
			d.Observe(slot, e)
		}
		if e.Phase == session.SendReturned {
			expected := int64(0)
			if d.ExpectedDown != nil {
				expected = d.ExpectedDown(slot)
			}
			record(d.Ledger.Started(a, expected))
			if e.Err == nil {
				record(d.Ledger.Sent(a, e.At))
			}
			return
		}
		if !e.Attempted {
			record(d.Ledger.Reject(a, notSent(e.Err)))
			return
		}
		outcome := report.Success
		switch {
		case e.Err == nil:
		case errors.Is(e.Err, context.DeadlineExceeded):
			outcome = report.Timeout
		case errors.Is(e.Err, context.Canceled), errors.Is(e.Err, session.ErrClosed):
			outcome = report.Canceled
		default:
			if _, ok := e.Value.(*cmd.System_Error); ok {
				outcome = report.BusinessError
			} else {
				outcome = report.SendUnknown
			}
		}
		record(d.Ledger.Finish(a, outcome, e.At))
	})
	if errors.Is(err, session.ErrPendingFull) {
		if deferErr := d.Ledger.DeferFull(a); deferErr != nil {
			return deferErr
		}
		return err
	}
	if err != nil {
		return errors.Join(err, d.Ledger.Reject(a, notSent(err)))
	}
	return nil
}
func notSent(err error) report.NotSentReason {
	switch {
	case errors.Is(err, session.ErrPendingFull):
		return report.PendingFull
	case errors.Is(err, session.ErrDisconnected), errors.Is(err, session.ErrRejected), errors.Is(err, session.ErrSessionEnded):
		return report.Unavailable
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, session.ErrClosed):
		return report.Aborted
	default:
		return report.AdmissionError
	}
}
