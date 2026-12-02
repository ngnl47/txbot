package report

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

type NotSentReason string

const (
	Missed         NotSentReason = "missed_slot"
	PendingFull    NotSentReason = "pending_full"
	Unavailable    NotSentReason = "unavailable"
	AdmissionError NotSentReason = "admission_error"
	Aborted        NotSentReason = "aborted"
)

type Outcome string

const (
	Success       Outcome = "success"
	SendFailed    Outcome = "send_failed"
	SendUnknown   Outcome = "send_unknown"
	BusinessError Outcome = "business_error"
	Timeout       Outcome = "timeout"
	Canceled      Outcome = "canceled"
)

var ErrWindowEnded = errors.New("正式窗口已结束")

var ErrSettled = errors.New("请求已结算")

// Timing 使用本机时钟；SendReturned 仅代表本地发送返回，不证明 socket 写出。
type Timing struct{ Planned, Started, SendReturned, Completed time.Time }

// Attempt 仅存活于在途请求与其回调，不由账本永久保留。
type Attempt struct {
	ledger           *LoadLedger
	timing           Timing
	outcome          Outcome
	sent             bool
	started          bool
	session, ordinal int64
	rejected         NotSentReason
}
type LoadResult struct {
	NetworkStarted, ExpectedDown, CapacityWaits              int64
	RunID                                                    string `json:"runID"`
	First, Sessions, PerSession                              int64
	Planned, Attempted, SendAccepted, Pending                int64
	NotSent                                                  map[NotSentReason]int64
	Terminal                                                 map[Outcome]int64
	InWindow, InCleanup, DuplicateCompletion, LateCompletion int64
	Finalized                                                bool
}

// LoadLedger 每个分片独立持有，不共享跨进程或全局统计锁。
// next 仅按会话保存结算游标，pending 只保存当前在途请求。
type LoadLedger struct {
	mu         sync.Mutex
	start, end time.Time
	next       []int64
	pending    map[*Attempt]struct{}
	result     LoadResult
}

func NewLoadLedger(run string, first, sessions, perSession int64, start, end time.Time) (*LoadLedger, error) {
	if run == "" || first < 0 || sessions <= 0 || perSession <= 0 || sessions > math.MaxInt64/perSession || first > math.MaxInt64-sessions || !end.After(start) {
		return nil, fmt.Errorf("无效负载账本配置")
	}
	return &LoadLedger{start: start, end: end, next: make([]int64, sessions), pending: make(map[*Attempt]struct{}), result: LoadResult{RunID: run, First: first, Sessions: sessions, PerSession: perSession, Planned: sessions * perSession, NotSent: make(map[NotSentReason]int64), Terminal: make(map[Outcome]int64)}}, nil
}
func (l *LoadLedger) advance(session, ordinal, count int64) error {
	i := session - l.result.First
	if l.result.Finalized || i < 0 || i >= int64(len(l.next)) || count <= 0 || ordinal != l.next[i] || count > l.result.PerSession-ordinal {
		return fmt.Errorf("计划范围、顺序或运行状态不符")
	}
	l.next[i] += count
	return nil
}
func (l *LoadLedger) Skip(session, ordinal, count int64, reason NotSentReason) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch reason {
	case Missed, PendingFull, Unavailable, Aborted, AdmissionError:
	default:
		return fmt.Errorf("无效未发原因")
	}
	if err := l.advance(session, ordinal, count); err != nil {
		return err
	}
	l.result.NotSent[reason] += count
	return nil
}

// Begin 在进入发送尝试时调用；准入满拒等确定未发送的情况调用 Skip。
func (l *LoadLedger) Begin(session, ordinal int64, planned, started time.Time) (*Attempt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !started.Before(l.end) {
		return nil, ErrWindowEnded
	}
	if planned.Before(l.start) || !planned.Before(l.end) || started.Before(planned) || !started.Before(l.end) {
		return nil, fmt.Errorf("发起时间不在正式计划内")
	}
	if err := l.advance(session, ordinal, 1); err != nil {
		return nil, err
	}
	a := &Attempt{ledger: l, session: session, ordinal: ordinal, timing: Timing{Planned: planned, Started: started}}
	l.pending[a] = struct{}{}
	l.result.Attempted++
	return a, nil
}

// Sent 记录本地发送接纳。回调可能先于 Send 返回，允许补记已完成请求的过程指标。
func (l *LoadLedger) Sent(a *Attempt, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a == nil || a.ledger != l || a.sent || a.rejected != "" || l.result.Finalized || at.Before(a.timing.Started) {
		return fmt.Errorf("无效或重复发送事件")
	}
	a.sent = true
	a.timing.SendReturned = at
	l.result.SendAccepted++
	return nil
}

// Finish 仅第一次终态计入完成率；迟到成功不改写已超时/取消的结果。
func (l *LoadLedger) Finish(a *Attempt, outcome Outcome, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch outcome {
	case Success, SendFailed, SendUnknown, BusinessError, Timeout, Canceled:
	default:
		return fmt.Errorf("无效终态")
	}
	if a == nil || a.ledger != l || at.Before(a.timing.Started) {
		return fmt.Errorf("无效完成事件")
	}
	if a.outcome != "" || a.rejected != "" {
		if outcome == Success || outcome == BusinessError {
			if a.outcome == Success || a.outcome == BusinessError {
				l.result.DuplicateCompletion++
			} else {
				l.result.LateCompletion++
			}
		}
		return ErrSettled
	}
	l.finish(a, outcome, at)
	return nil
}
func (l *LoadLedger) finish(a *Attempt, outcome Outcome, at time.Time) {
	a.outcome = outcome
	a.timing.Completed = at
	delete(l.pending, a)
	l.result.Terminal[outcome]++
	if outcome == Success {
		if at.Before(l.end) {
			l.result.InWindow++
		} else {
			l.result.InCleanup++
		}
	}
}

// Finalize 停止结算新计划，保留原分母；未发计划归为中止，在途归为取消。
// 正常超时应先逐请求 Finish(Timeout)，不能靠清算把未知结果当作确定未执行。
func (l *LoadLedger) Finalize(at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.result.Finalized {
		return
	}
	for _, n := range l.next {
		l.result.NotSent[Aborted] += l.result.PerSession - n
	}
	for a := range l.pending {
		l.finish(a, Canceled, at)
	}
	l.result.Finalized = true
}
func (l *LoadLedger) Snapshot() LoadResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.result
	r.Pending = int64(len(l.pending))
	r.NotSent = make(map[NotSentReason]int64)
	r.Terminal = make(map[Outcome]int64)
	for k, v := range l.result.NotSent {
		r.NotSent[k] = v
	}
	for k, v := range l.result.Terminal {
		r.Terminal[k] = v
	}
	return r
}
func (l *LoadLedger) Times(a *Attempt) (Timing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a == nil || a.ledger != l {
		return Timing{}, fmt.Errorf("无效请求")
	}
	return a.timing, nil
}

// Reject 将已经登记但没有进入网络发送的计划归回未发；不撤销计划游标。
func (l *LoadLedger) Reject(a *Attempt, reason NotSentReason) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch reason {
	case PendingFull, Unavailable, Aborted, AdmissionError:
	default:
		return fmt.Errorf("无效准入拒绝原因")
	}
	if a == nil || a.ledger != l || a.sent {
		return fmt.Errorf("请求已发送或不属于本账本")
	}
	if a.outcome != "" || a.rejected != "" {
		return ErrSettled
	}
	a.rejected = reason
	delete(l.pending, a)
	l.result.Attempted--
	l.result.NotSent[reason]++
	return nil
}

// DeferFull 仅用于同步准入满且没有回调的请求；恢复游标，后续仍是首次发送。
func (l *LoadLedger) DeferFull(a *Attempt) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a == nil || a.ledger != l || a.sent || a.started || a.outcome != "" || a.rejected != "" || l.next[a.session-l.result.First] != a.ordinal+1 {
		return fmt.Errorf("不能延后已接纳请求")
	}
	delete(l.pending, a)
	l.next[a.session-l.result.First]--
	l.result.Attempted--
	l.result.CapacityWaits++
	a.rejected = PendingFull
	return nil
}

// Started 统计实际调用网络发送的请求，包括发送结果未知的请求。
func (l *LoadLedger) Started(a *Attempt, expectedDown int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a == nil || a.ledger != l || a.started || a.rejected != "" || expectedDown < 0 {
		return fmt.Errorf("无效发送开始事件")
	}
	a.started = true
	l.result.NetworkStarted++
	l.result.ExpectedDown += expectedDown
	return nil
}
