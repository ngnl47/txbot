// Package load 计算固定发流计划，不执行网络 I/O 或等待响应。
package load

import (
	"fmt"
	"math"
	"time"
)

// Plan 按经过时间累计应发送量。正式窗口为完整秒，槽位区间左闭右开。
type Plan struct {
	Start                      time.Time
	Sessions, Rate, PerSession int64
	Duration                   time.Duration
}
type Slot struct {
	Session, Ordinal int64
	At               time.Time
}
type Cursor struct {
	plan          Plan
	session, next int64
}

func NewPlan(start time.Time, sessions, rate int64, duration time.Duration) (Plan, error) {
	if sessions <= 0 || rate <= 0 || rate > int64(time.Second) || duration <= 0 || duration%time.Second != 0 {
		return Plan{}, fmt.Errorf("需要正会话数、每秒速率和整秒窗口")
	}
	seconds := int64(duration / time.Second)
	if rate > math.MaxInt64/seconds || sessions > math.MaxInt64/(rate*seconds) {
		return Plan{}, fmt.Errorf("计划数量溢出")
	}
	return Plan{start, sessions, rate, rate * seconds, duration}, nil
}
func (p Plan) Total() int64 { return p.Sessions * p.PerSession }

// At 仅接受本计划内的会话和槽位；调用方先由 Cursor 校验范围。
func (p Plan) At(session, ordinal int64) time.Time {
	// 相同速率共用累计到期量，不为会话人为错开相位。
	return p.Start.Add(time.Duration(ordinal/p.Rate)*time.Second + time.Duration(ordinal%p.Rate)*time.Second/time.Duration(p.Rate))
}
func (p Plan) Cursor(session int64) (*Cursor, error) {
	if session < 0 || session >= p.Sessions {
		return nil, fmt.Errorf("会话索引超出计划")
	}
	return &Cursor{plan: p, session: session}, nil
}

// Advance 仅在窗口结束时结算未发；窗口内按顺序返回最早到期槽位；调用由同一调度所有者串行执行。
func (c *Cursor) Advance(now time.Time) (int64, *Slot) {
	p := c.plan
	if !now.Before(p.Start.Add(p.Duration)) {
		miss := p.PerSession - c.next
		c.next = p.PerSession
		return miss, nil
	}
	if c.next == p.PerSession || now.Before(p.At(c.session, c.next)) {
		return 0, nil
	}
	slot := &Slot{c.session, c.next, p.At(c.session, c.next)}
	c.next++
	return 0, slot
}
