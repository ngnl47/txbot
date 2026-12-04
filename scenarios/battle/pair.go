package battle

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/gen/data"
	core "github.com/ngnl47/txbot/modules/battle"
	"github.com/ngnl47/txbot/modules/player"
)

// PairOptions 只选择有限双玩家场景的地图和加入方阵营，不承担发流调度。
type PairOptions struct {
	MapID    int32
	PeerTeam data.EnumPvpTeam
}

// RunPair 复用玩家核心完成同房间验证。relogin 由进程资源所有者释放旧玩家并重新登录原角色。
// 冷恢复不借用旧 RoomID、帧进度或时间校准；场景只校验消息，不运行战斗模拟。
func RunPair(ctx context.Context, owner, peer *player.Client, relogin func(context.Context) (*player.Client, error), opts PairOptions) (steps []string, err error) {
	if owner.Role().RoleID == peer.Role().RoleID || relogin == nil || opts.MapID <= 0 || (opts.PeerTeam != data.EnumPvpTeam_Red && opts.PeerTeam != data.EnumPvpTeam_Blue) {
		return nil, errors.New("battle-pair: invalid players or options")
	}
	ownerRole, ownerSID, peerSID := owner.Role().RoleID, owner.Role().SessionID, peer.Role().SessionID
	// 留足人工准备窗口，再由房主提前开战；战斗时长仍使用地图配置。
	prepare, manual := int32(600), true
	created, err := owner.CreateRoom(ctx, cmd.FightRoom_Create{MapID: opts.MapID, Options: &cmd.FightRoom_Options{PrepareSeconds: &prepare, AllowOwnerStart: &manual}})
	if err != nil {
		return steps, err
	}
	id := created.State.RoomId
	if created.State.Stage != "preparing" || created.State.OwnerRoleID != ownerRole {
		return steps, errors.New("battle-pair: create did not prepare owner room")
	}
	if err = findRoom(ctx, peer, opts.MapID, id); err != nil {
		return steps, err
	}
	joined, err := peer.JoinRoom(ctx, id, opts.PeerTeam)
	if err != nil {
		return steps, err
	}
	if err = inspectMembers(joined.State, ownerRole, peer.Role().RoleID, opts.PeerTeam); err != nil {
		return steps, err
	}
	steps = append(steps, "create/list/join: owner red, peer selected team")
	for _, p := range []*player.Client{owner, peer} {
		state, e := p.EnterBattle(ctx, id, false)
		if e != nil {
			return steps, e
		}
		if state.RoomId != id || state.Stage != "preparing" {
			return steps, errors.New("battle-pair: preparation mismatch")
		}
	}
	a, _ := owner.BattleProgress()
	b, _ := peer.BattleProgress()
	if a.TimelineID != b.TimelineID {
		return steps, errors.New("battle-pair: different timelines")
	}
	timeline := a.TimelineID
	started, err := owner.StartFight(ctx, id)
	if err != nil {
		return steps, err
	}
	if started.State.Stage != "fighting" || started.State.BattleStartsAt >= started.State.PrepareEndsAt {
		return steps, errors.New("battle-pair: owner did not start early")
	}
	// 有限场景不能依赖终态通知一定到达；权威战斗结束时间限制后续帧等待。
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(started.State.BattleEndsAt))
	defer cancel()
	if err = pairRound(ctx, owner, peer); err != nil {
		return steps, err
	}
	steps = append(steps, "owner starts early; both receive identical frame payloads")
	a, _ = owner.BattleProgress()
	if err = owner.DisconnectBattle(); err != nil {
		return steps, err
	}
	// 跨过客户端实时窗口，另一方继续消费；不使用固定休眠模拟长断线。
	if err = readThrough(ctx, peer, a.ExecutedFrame+257); err != nil {
		return steps, err
	}
	if _, err = owner.EnterBattle(ctx, id, true); err != nil {
		return steps, err
	}
	a, _ = owner.BattleProgress()
	if a.TimelineID != timeline {
		return steps, errors.New("battle-pair: resumed timeline changed")
	}
	if err = consume(ctx, owner, nil); err != nil {
		return steps, err
	}
	if owner.Role().SessionID != ownerSID || peer.Role().SessionID != peerSID {
		return steps, errors.New("battle-pair: battle reconnect changed lobby SID")
	}
	if err = pairRound(ctx, owner, peer); err != nil {
		return steps, err
	}
	steps = append(steps, "peer continues beyond 256 frames; owner resumes with original SID")
	owner, err = relogin(ctx)
	if err != nil {
		return steps, err
	}
	if owner.Role().RoleID != ownerRole || owner.Role().SessionID == ownerSID {
		return steps, errors.New("battle-pair: cold login identity mismatch")
	}
	// 新玩家尚未恢复 KCP 时，另一方仍能独立完成一次操作。
	if _, err = peer.ProbeBattle(ctx); err != nil {
		return steps, err
	}
	live, err := peer.BattleInput(ctx, core.Controls{MoveY: 1, Commands: []int32{12}})
	if err != nil {
		return steps, err
	}
	if err = consume(ctx, peer, live); err != nil {
		return steps, err
	}
	state, err := owner.RecoverBattle(ctx)
	if err != nil {
		return steps, err
	}
	a, _ = owner.BattleProgress()
	if a.TimelineID != timeline {
		return steps, errors.New("battle-pair: cold timeline changed")
	}
	if state.RoomId != id || a.ExecutedFrame != 0 || a.RecoveryFrame <= 256 {
		return steps, errors.New("battle-pair: cold recovery did not start from zero")
	}
	if err = consume(ctx, owner, nil); err != nil {
		return steps, err
	}
	if err = pairRound(ctx, owner, peer); err != nil {
		return steps, err
	}
	steps = append(steps, "new login queries current room; cold catchup from E=0 and recalibration")
	if err = owner.LeaveBattle(ctx); err != nil {
		return steps, err
	}
	if _, err = peer.ProbeBattle(ctx); err != nil {
		return steps, err
	}
	input, err := peer.BattleInput(ctx, core.Controls{MoveY: 1, Commands: []int32{11}})
	if err != nil {
		return steps, err
	}
	if err = consume(ctx, peer, input); err != nil {
		return steps, err
	}
	current, err := peer.CurrentRoom(ctx)
	if err != nil {
		return steps, err
	}
	if current.RoomId != id || current.Status != "fighting" || peer.Role().SessionID != peerSID {
		return steps, errors.New("battle-pair: owner leave affected peer")
	}
	if err = peer.LeaveBattle(ctx); err != nil {
		return steps, err
	}
	for _, p := range []*player.Client{owner, peer} {
		if _, err = p.Call(ctx, "System_Ping", &cmd.System_Ping{ProbeID: 31}); err != nil {
			return steps, err
		}
		if err = p.FlushAck(); err != nil {
			return steps, err
		}
	}
	return append(steps, "owner leaves; peer still sends and consumes; both lobby sessions remain usable"), nil
}

func findRoom(ctx context.Context, p *player.Client, mapID int32, id int64) error {
	// 列表是低频发布的发现快照。有限等待只重新读取完整分页，不重投创建/加入。
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var after int64
	for {
		list, err := p.ListRooms(ctx, cmd.FightRoom_List{MapID: mapID, AfterRoomID: after, Limit: 20})
		if err != nil {
			return err
		}
		for _, r := range list.Rooms {
			if r.RoomId == id {
				return nil
			}
		}
		if list.NextRoomID == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-tick.C:
			}
			after = 0
			continue
		}
		if list.NextRoomID <= after {
			return errors.New("battle-pair: list cursor did not advance")
		}
		after = list.NextRoomID
	}
}
func inspectMembers(state cmd.FightRoom_State, owner, peer int64, team data.EnumPvpTeam) error {
	var a, b bool
	for _, m := range state.Members {
		if m.RoleID == owner {
			a = m.Team == data.EnumPvpTeam_Red && !m.Left
		}
		if m.RoleID == peer {
			b = m.Team == team && !m.Left
		}
	}
	if !a || !b {
		return errors.New("battle-pair: member teams mismatch")
	}
	return nil
}

type expectedInput struct {
	role  int64
	input *cmd.PVP_Input
}

func pairRound(ctx context.Context, a, b *player.Client) error {
	for _, p := range []*player.Client{a, b} {
		if err := consume(ctx, p, nil); err != nil {
			return err
		}
	}
	ap, _ := a.BattleProgress()
	bp, _ := b.BattleProgress()
	executed := max(ap.ExecutedFrame, bp.ExecutedFrame)
	// 先把旧进度对齐，之后只比较双方都尚未确认的共同前缀。
	for _, p := range []*player.Client{a, b} {
		if err := readThrough(ctx, p, executed); err != nil {
			return err
		}
		if _, err := p.ProbeBattle(ctx); err != nil {
			return err
		}
	}
	ai, err := a.BattleInput(ctx, core.Controls{MoveX: 1, Commands: []int32{9}})
	if err != nil {
		return err
	}
	bi, err := b.BattleInput(ctx, core.Controls{MoveY: -1, Commands: []int32{10}})
	if err != nil {
		return err
	}
	through := max(ai.TargetFrame, bi.TargetFrame)
	wants := []expectedInput{{a.Role().RoleID, ai}, {b.Role().RoleID, bi}}
	for executed < through {
		ab, err := nextBatch(ctx, a)
		if err != nil {
			return err
		}
		bb, err := nextBatch(ctx, b)
		if err != nil {
			return err
		}
		n := min(len(ab.Frames), len(bb.Frames), int(through-executed))
		ab.Frames, bb.Frames = ab.Frames[:n], bb.Frames[:n]
		for _, batch := range []core.FrameBatch{ab, bb} {
			if _, _, err = inspectBatch(batch, 0, executed, nil); err != nil {
				return err
			}
			for _, want := range wants {
				if want.input.TargetFrame > executed {
					if _, _, err = inspectBatch(batch, want.role, executed, want.input); err != nil {
						return err
					}
				}
			}
		}
		if ab.RoomID != bb.RoomID || ab.TimelineID != bb.TimelineID || !reflect.DeepEqual(ab.Frames, bb.Frames) {
			return errors.New("battle-pair: players received different frames")
		}
		// 最多各持有一个32帧批次。两边内容一致且输入检查通过后，才分别确认共同前缀。
		executed = ab.Frames[n-1].Number
		if _, err = a.ConfirmBattleFrames(ctx, ab.Generation, executed); err != nil {
			return err
		}
		if _, err = b.ConfirmBattleFrames(ctx, bb.Generation, executed); err != nil {
			return err
		}
	}
	return nil
}

// nextBatch 只在明确缺口时发起补帧；读取本身不确认消费或自动重投。
func nextBatch(ctx context.Context, p *player.Client) (core.FrameBatch, error) {
	for {
		progress, err := p.BattleProgress()
		if err != nil {
			return core.FrameBatch{}, err
		}
		if progress.ReceivedFrame < progress.RecoveryFrame {
			if _, err = p.CatchupBattle(ctx); err != nil {
				return core.FrameBatch{}, err
			}
		}
		batch, err := p.ReadBattleFrames(ctx)
		if !errors.Is(err, core.ErrFrameGap) {
			return batch, err
		}
		if _, err = p.CatchupBattle(ctx); err != nil {
			return core.FrameBatch{}, err
		}
	}
}

// readThrough 只确认到指定帧，尚未比较的后缀仍留在核心有界缓冲中。
func readThrough(ctx context.Context, p *player.Client, through int32) error {
	for {
		progress, err := p.BattleProgress()
		if err != nil {
			return err
		}
		if progress.ExecutedFrame >= through {
			return nil
		}
		batch, err := nextBatch(ctx, p)
		if err != nil {
			return err
		}
		batch.Frames = batch.Frames[:min(len(batch.Frames), int(through-progress.ExecutedFrame))]
		last, _, err := inspectBatch(batch, 0, progress.ExecutedFrame, nil)
		if err != nil {
			return err
		}
		if _, err = p.ConfirmBattleFrames(ctx, batch.Generation, last); err != nil {
			return err
		}
	}
}
