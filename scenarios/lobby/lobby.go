// Package lobby 编排有限大厅验收，不直接访问网络或编解码器。
package lobby

import (
	"context"
	"fmt"
	"sync"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
)

// Observer 在消费回调记录少量验收状态，不保留无界消息历史。
type Observer struct {
	mu     sync.Mutex
	notify bool
	pong   bool
}

func (o *Observer) Consume(e session.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch v := e.Value.(type) {
	case *cmd.GlobalNotify:
		if v.Content == "txbot-t1" && v.Num == 1 {
			o.notify = true
		}
	case *cmd.System_Pong:
		if v.ProbeID == 1 {
			if !o.notify {
				return fmt.Errorf("Pong preceded Notify")
			}
			o.pong = true
		}
	}
	return nil
}
func Run(ctx context.Context, s *player.Client, o *Observer) ([]string, error) {
	roleID := s.Role().RoleID
	steps := []string{}
	topic := fmt.Sprintf("txbot-t1-%d", roleID)
	for _, r := range []struct {
		name string
		body any
	}{
		{"Bag_Get", &cmd.Bag_Get{}}, {"Rank_GetServerRank", &cmd.Rank_GetServerRank{}},
		{"System_SubscribeNotify", &cmd.System_SubscribeNotify{RoleId: roleID, Topic: topic}},
		{"System_PublishNotify", &cmd.System_PublishNotify{RoleId: roleID, Topic: topic, Content: "txbot-t1", Num: 1}},
		{"System_Ping", &cmd.System_Ping{ProbeID: 1}},
	} {
		value, err := s.Call(ctx, r.name, r.body)
		if err != nil {
			return steps, fmt.Errorf("%s: %w", r.name, err)
		}
		switch v := value.(type) {
		case *cmd.Bag_GetResp:
			if v.Items == nil {
				return steps, fmt.Errorf("Bag_Get missing items")
			}
		case *cmd.System_PublishNotifyResp:
			if v.Delivered < 1 {
				return steps, fmt.Errorf("Notify not accepted")
			}
		case *cmd.System_Pong:
			if v.ProbeID != 1 || v.ServerTime <= 0 {
				return steps, fmt.Errorf("invalid Pong")
			}
		}
		steps = append(steps, r.name)
	}
	o.mu.Lock()
	ok := o.notify && o.pong
	o.mu.Unlock()
	if !ok {
		return steps, fmt.Errorf("missing Notify/Pong")
	}
	if err := s.FlushAck(); err != nil {
		return steps, err
	}
	return append(steps, "Notify→Pong", "Ack sent"), nil
}
