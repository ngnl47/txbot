// Package replay 用有限业务消息验证短断回放，不实现负载调度。
package replay

import (
	"context"
	"fmt"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
)

const count = 3

// Observer 只收集本专项三条通知；不是会话通用接收队列。
type Observer struct{ notifications chan session.Event }

func NewObserver() *Observer { return &Observer{notifications: make(chan session.Event, count)} }
func (o *Observer) Consume(e session.Event) error {
	if n, ok := e.Value.(*cmd.GlobalNotify); ok && n.Content == "txbot-replay" {
		select {
		case o.notifications <- e:
		default:
			return fmt.Errorf("duplicate replay notification")
		}
	}
	return nil
}
func Run(ctx context.Context, s, peer *session.Session, d transport.Dialer, url string, o *Observer) ([]string, error) {
	original := s.Role()
	last := s.Ack()
	steps := []string{}
	if err := s.Disconnect(); err != nil {
		return steps, err
	}
	steps = append(steps, "physical disconnect")
	for i := 1; i <= count; i++ {
		value, err := peer.Call(ctx, "System_PublishNotify", &cmd.System_PublishNotify{RoleId: original.RoleID, Content: "txbot-replay", Num: int32(i)})
		if err != nil {
			return steps, err
		}
		if value.(*cmd.System_PublishNotifyResp).Delivered != 1 {
			return steps, fmt.Errorf("offline publish not accepted")
		}
	}
	steps = append(steps, "3 offline notifications accepted")
	if err := s.Restore(ctx, d, url); err != nil {
		return steps, err
	}
	if s.Role() != original {
		return steps, fmt.Errorf("role/SID changed during restore")
	}
	for i := 1; i <= count; i++ {
		select {
		case e := <-o.notifications:
			n := e.Value.(*cmd.GlobalNotify)
			if n.Num != int32(i) || e.Sequence != last+uint64(i) {
				return steps, fmt.Errorf("replay sequence mismatch at %d: %d/%d", i, n.Num, e.Sequence)
			}
		case <-ctx.Done():
			return steps, ctx.Err()
		}
	}
	steps = append(steps, "same SID replay after last Ack")
	value, err := s.Call(ctx, "System_Ping", &cmd.System_Ping{ProbeID: 2})
	if err != nil {
		return steps, err
	}
	if value.(*cmd.System_Pong).ProbeID != 2 {
		return steps, fmt.Errorf("invalid post-restore Pong")
	}
	if err = s.FlushAck(); err != nil {
		return steps, err
	}
	return append(steps, "post-restore Pong", "replay Ack sent"), nil
}
