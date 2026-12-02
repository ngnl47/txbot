package report

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestLoadAccounting(t *testing.T) {
	start := time.Unix(100, 0)
	l, err := NewLoadLedger("offline", 0, 2, 4, start, start.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Skip(0, 0, 1, Missed); err != nil {
		t.Fatal(err)
	}
	if err = l.Skip(0, 0, 1, Missed); err == nil {
		t.Fatal("重复漏发被接纳")
	}
	if err = l.Skip(0, 1, 1, PendingFull); err != nil {
		t.Fatal(err)
	}
	a, _ := l.Begin(0, 2, start, start.Add(time.Millisecond))
	if err = l.Sent(a, start.Add(2*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(a, Success, start.Add(3*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(a, Success, start.Add(4*time.Millisecond)); !errors.Is(err, ErrSettled) {
		t.Fatal(err)
	}
	b, _ := l.Begin(0, 3, start, start)
	l.Finish(b, Timeout, start.Add(time.Second))
	if err = l.Finish(b, Success, start.Add(2*time.Second)); !errors.Is(err, ErrSettled) {
		t.Fatal(err)
	}
	c, _ := l.Begin(1, 0, start, start)
	l.Finish(c, SendUnknown, start)
	d, _ := l.Begin(1, 1, start, start)
	l.Finish(d, BusinessError, start)
	e, _ := l.Begin(1, 2, start, start)
	l.Sent(e, start)
	l.Finish(e, Success, start.Add(1100*time.Millisecond))
	f, _ := l.Begin(1, 3, start, start)
	l.Finalize(start.Add(2 * time.Second))
	if err = l.Finish(f, Success, start.Add(3*time.Second)); !errors.Is(err, ErrSettled) {
		t.Fatal(err)
	}
	s := l.Snapshot()
	if s.Planned != 8 || s.Attempted != 6 || s.NotSent[Missed] != 1 || s.NotSent[PendingFull] != 1 || s.Terminal[Success] != 2 || s.InWindow != 1 || s.InCleanup != 1 || s.Pending != 0 || s.DuplicateCompletion != 1 || s.LateCompletion != 2 {
		t.Fatalf("%+v", s)
	}
	raw, _ := json.MarshalIndent(s, "", "  ")
	t.Log(string(raw))
}
func TestEarlyStopRetainsDenominator(t *testing.T) {
	start := time.Unix(100, 0)
	l, _ := NewLoadLedger("stop", 0, 4, 40, start, start.Add(2*time.Second))
	a, _ := l.Begin(0, 0, start, start)
	l.Finish(a, SendFailed, start)
	_, _ = l.Begin(0, 1, start, start)
	l.Finalize(start.Add(time.Second))
	l.Finalize(start.Add(2 * time.Second))
	s := l.Snapshot()
	if s.Planned != 160 || s.Attempted != 2 || s.NotSent[Aborted] != 158 || s.Terminal[Canceled] != 1 || !s.Finalized {
		t.Fatalf("%+v", s)
	}
	if _, err := l.Begin(0, 2, start, start); err == nil {
		t.Fatal("清算后仍准入")
	}
}

func TestResponseBeforeSendReturnAndSnapshotOwnership(t *testing.T) {
	start := time.Unix(100, 0)
	l, _ := NewLoadLedger("order", 0, 1, 1, start, start.Add(time.Second))
	a, _ := l.Begin(0, 0, start, start)
	if err := l.Finish(a, Success, start.Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := l.Sent(a, start.Add(2*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := l.Sent(a, start.Add(3*time.Millisecond)); err == nil {
		t.Fatal("重复发送计数")
	}
	timing, _ := l.Times(a)
	if !timing.Completed.Before(timing.SendReturned) {
		t.Fatal("篡改原事件时间")
	}
	snapshot := l.Snapshot()
	snapshot.Terminal[Success] = 999
	if l.Snapshot().Terminal[Success] != 1 {
		t.Fatal("报告共享可写状态")
	}
}

func TestLateAndDuplicateBusinessError(t *testing.T) {
	start := time.Unix(100, 0)
	l, _ := NewLoadLedger("late-error", 0, 1, 2, start, start.Add(time.Second))
	a, _ := l.Begin(0, 0, start, start)
	l.Finish(a, Timeout, start.Add(time.Second))
	l.Finish(a, BusinessError, start.Add(2*time.Second))
	b, _ := l.Begin(0, 1, start, start)
	l.Finish(b, BusinessError, start)
	l.Finish(b, BusinessError, start.Add(time.Millisecond))
	s := l.Snapshot()
	if s.LateCompletion != 1 || s.DuplicateCompletion != 1 || s.Terminal[Timeout] != 1 || s.Terminal[BusinessError] != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestAdmissionRejectionReturnsToNotSent(t *testing.T) {
	start := time.Unix(100, 0)
	l, _ := NewLoadLedger("reject", 0, 1, 2, start, start.Add(time.Second))
	a, _ := l.Begin(0, 0, start, start)
	if err := l.Reject(a, PendingFull); err != nil {
		t.Fatal(err)
	}
	if err := l.Reject(a, PendingFull); !errors.Is(err, ErrSettled) {
		t.Fatal(err)
	}
	b, _ := l.Begin(0, 1, start, start)
	l.Sent(b, start)
	if err := l.Reject(b, Unavailable); err == nil {
		t.Fatal("已发送不能退回未发")
	}
	r := l.Snapshot()
	if r.Attempted != 1 || r.NotSent[PendingFull] != 1 || r.Pending != 1 {
		t.Fatal(r)
	}
}
