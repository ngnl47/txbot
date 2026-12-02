// Package traffic 校验大厅 20/50 与 20/20 探针，不直接操作网络或服务端状态。
package traffic

import (
	"fmt"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/session"
	"sync"
	"time"
)

// Downlink 只计正式窗口对应的唯一有效业务消息；预热与控制帧排除。
type Downlink struct{ Notifications, Responses, InWindow, InCleanup, Invalid, BeyondDeadline int64 }
type Observer struct {
	mu                   sync.Mutex
	downRate             int64
	total                int32
	current              int32
	notices              int
	pong                 bool
	start, end, deadline time.Time
	result               Downlink
}

func NewObserver(total int32, downRate int64) *Observer {
	return &Observer{total: total, downRate: downRate}
}

// ExpectedDown 返回一次探针的正文下行数，包含最后的 Pong。
func ExpectedDown(probeID int32, downRate int64) int64 {
	if downRate == 20 {
		return 1
	}
	return 2 + int64(probeID%2)
}
func (o *Observer) Start(start, end, deadline time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.start, o.end, o.deadline = start, end, deadline
}
func (o *Observer) Consume(e session.Event) error { return o.consume(e, time.Now()) }
func (o *Observer) consume(e session.Event, at time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	var id int32
	var pong bool
	switch v := e.Value.(type) {
	case *cmd.System_ProbeNotify:
		id = v.ProbeID
	case *cmd.System_Pong:
		id = v.ProbeID
		pong = true
		if v.ServerTime <= 0 {
			return o.invalid("invalid ServerTime")
		}
	default:
		return o.invalid("unexpected payload")
	}
	if id < 1 || id > o.total+2 {
		return o.invalid("unexpected ProbeID")
	}
	formal := id >= 3
	if formal && (o.start.IsZero() || at.Before(o.start)) {
		return o.invalid("formal response before start")
	}
	if formal && !at.Before(o.deadline) {
		o.result.BeyondDeadline++
		return nil
	}
	if id < o.current || id == o.current && o.pong {
		return o.invalid("duplicate or reordered probe")
	}
	if id > o.current {
		if o.current != 0 && !o.pong {
			return o.invalid("previous probe missing Pong")
		}
		o.current = id
		o.notices = 0
		o.pong = false
	}
	expected := int(ExpectedDown(id, o.downRate)) - 1
	if pong {
		if o.notices != expected {
			return o.invalid("Notify count before Pong mismatch")
		}
		o.pong = true
	} else {
		o.notices++
		if o.notices > expected {
			return o.invalid("too many Notify")
		}
	}
	if formal {
		if pong {
			o.result.Responses++
		} else {
			o.result.Notifications++
		}
		if at.Before(o.end) {
			o.result.InWindow++
		} else {
			o.result.InCleanup++
		}
	}
	return nil
}
func (o *Observer) invalid(reason string) error {
	o.result.Invalid++
	return fmt.Errorf("probe validation: %s", reason)
}
func (o *Observer) Snapshot() Downlink { o.mu.Lock(); defer o.mu.Unlock(); return o.result }
