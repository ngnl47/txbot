// Package battle 编排有限建房、选帧和补帧消费；不实现真实战斗模拟。
package battle

import (
	"context"
	"errors"
	"fmt"
	"github.com/ngnl47/txbot/gen/cmd"
	core "github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/player"
	"slices"
	"time"
)

// consume 在有限验收中检查连续帧和原始操作，再显式确认；不运行战斗模拟。
func consume(ctx context.Context, p *player.Client, want *cmd.PVP_Input) error {
	for {
		progress, err := p.BattleProgress()
		if err != nil {
			return err
		}
		if want == nil && progress.InputReady {
			return nil
		}
		if progress.ReceivedFrame < progress.RecoveryFrame {
			if _, err = p.CatchupBattle(ctx); err != nil {
				return err
			}
		}
		batch, err := p.ReadBattleFrames(ctx)
		if errors.Is(err, core.ErrFrameGap) {
			if _, err = p.CatchupBattle(ctx); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		last, found, err := inspectBatch(batch, p.Role().RoleID, progress.ExecutedFrame, want)
		if err != nil {
			return err
		}
		if _, err = p.ConfirmBattleFrames(ctx, batch.Generation, last); err != nil {
			return err
		}
		if want != nil && found {
			return nil
		}
	}
}
func Run(ctx context.Context, p *player.Client) ([]string, error) {
	var steps []string
	v, err := p.CreateRoom(ctx, cmd.FightRoom_Create{MapID: 1001})
	if err != nil {
		return steps, err
	}
	id := v.State.RoomId
	steps = append(steps, "Role actor creates room")
	if _, err = p.EnterBattle(ctx, id, false); err != nil {
		return steps, err
	}
	steps = append(steps, "KCP Connect during preparation")
	started, err := p.StartFight(ctx, id)
	if err != nil {
		return steps, err
	}
	// 即便终态通知缺失，有限场景也按业务结束时间停止等待。
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(started.State.BattleEndsAt))
	defer cancel()
	if _, err = p.ProbeBattle(ctx); err != nil {
		return steps, err
	}
	steps = append(steps, "owner starts fight + calibration")
	for attempt := 0; attempt < 2; attempt++ {
		if err = consume(ctx, p, nil); err != nil {
			return steps, err
		}
		steps = append(steps, "continuous frames consumed and recovery boundary confirmed")
		timing, e := p.ProbeBattle(ctx)
		if e != nil {
			return steps, e
		}
		steps = append(steps, fmt.Sprintf("probe networkRTT=%dus serverDwell=%dus", timing.NetworkRTTMicros, timing.ServerProcessingMicros))
		input, e := p.BattleInput(ctx, core.Controls{MoveX: 1, Commands: []int32{9}})
		if e != nil {
			return steps, e
		}
		if e = consume(ctx, p, input); e != nil {
			return steps, e
		}
		steps = append(steps, "input confirmed in PVP_Frames")
		if attempt == 0 {
			if e = p.DisconnectBattle(); e != nil {
				return steps, e
			}
			if _, e = p.EnterBattle(ctx, id, true); e != nil {
				return steps, e
			}
			steps = append(steps, "new ticket + KCP Resume + recalibration")
		}
	}
	if err = p.LeaveBattle(ctx); err != nil {
		return steps, err
	}
	steps = append(steps, "Leave response before local close")
	if _, err = p.Call(ctx, "System_Ping", &cmd.System_Ping{ProbeID: 31}); err != nil {
		return steps, err
	}
	if err = p.FlushAck(); err != nil {
		return steps, err
	}
	return append(steps, "lobby SID unchanged + Ack sent"), nil
}

// inspectBatch 只验证本场景的单次输入；成功后调用方才能确认该批执行进度。
func inspectBatch(batch core.FrameBatch, roleID int64, executed int32, want *cmd.PVP_Input) (int32, bool, error) {
	last, found := executed, false
	for _, frame := range batch.Frames {
		if frame.Number != last+1 {
			return last, false, fmt.Errorf("battle: frame gap %d -> %d", last, frame.Number)
		}
		last = frame.Number
		if want == nil {
			continue
		}
		for _, input := range frame.Inputs {
			if input.RoleID != roleID {
				continue
			}
			for _, c := range input.Commands {
				for _, expected := range want.Commands {
					if c.CommandID == expected.CommandID && frame.Number != want.TargetFrame {
						return last, false, fmt.Errorf("battle: command in wrong frame %d", frame.Number)
					}
				}
			}
			if frame.Number == want.TargetFrame {
				if input.InputSeq != want.InputSeq || input.MoveX != want.MoveX || input.MoveY != want.MoveY || !slices.Equal(input.Commands, want.Commands) {
					return last, false, fmt.Errorf("battle: input payload mismatch in frame %d", frame.Number)
				}
				found = true
			}
		}
		if frame.Number >= want.TargetFrame && !found {
			return last, false, fmt.Errorf("battle: expected input missing in frame %d", want.TargetFrame)
		}
	}
	return last, found, nil
}
