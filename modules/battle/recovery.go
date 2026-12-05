package battle

import (
	"context"
	"errors"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
)

// 当前 50ms 战斗示例的操作容忍范围，独立于服务端目标帧窗口。
const maxInputLagFrames = 4
const maxWatermarkAge = 250 * time.Millisecond

// 通知仅在水位推进时续期；本次请求关联的快照可确认同一水位，按发送时刻保守估算年龄。
func (s *Session) observeWatermark(frame int32, at time.Time, solicited bool) {
	if frame < max(s.sealed, s.frames.historyHead) || (frame == s.sealed && !solicited) {
		return
	}
	s.sealed = frame
	if at.After(s.observedAt) {
		s.observedAt = at
	}
}

func (s *Session) signalLocked() { close(s.changed); s.changed = make(chan struct{}) }
func (s *Session) progressLocked() FrameProgress {
	b := &s.frames
	head := max(s.sealed, b.historyHead)
	fresh := s.ready && !s.observedAt.IsZero() && time.Since(s.observedAt) <= maxWatermarkAge
	return FrameProgress{
		Generation: s.generation, RoomID: b.roomID, TimelineID: b.timeline,
		ReceivedFrame: b.received, ExecutedFrame: b.executed, RecoveryFrame: b.boundary,
		SealedFrame: head, WatermarkFresh: fresh, InputReady: fresh && head-b.executed <= maxInputLagFrames,
	}
}
func (s *Session) Progress() FrameProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progressLocked()
}

// ReadFrames 等待连续批次，返回独立副本；重复读取不会推进执行进度。
func (s *Session) ReadFrames(ctx context.Context) (FrameBatch, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return FrameBatch{}, err
	}
	defer end()
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return FrameBatch{}, ErrClosed
		}
		if !s.ready {
			s.mu.Unlock()
			return FrameBatch{}, ErrDisconnected
		}
		if s.frames.received > s.frames.executed {
			v := s.frames.read(s.generation)
			s.mu.Unlock()
			return v, nil
		}
		if len(s.frames.pending) > 0 || s.frames.received < max(s.sealed, s.frames.historyHead) {
			// 入场边界、状态通知或较晚帧已证明缺口，交还准入位供显式补帧。
			s.mu.Unlock()
			return FrameBatch{}, ErrFrameGap
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return FrameBatch{}, ctx.Err()
		case <-changed:
		}
	}
}

// Catchup 读取一批连续历史。只有只读查询超时且缺口仍在时，才在本轮期限内重新取数。
func (s *Session) Catchup(ctx context.Context) (FrameProgress, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return FrameProgress{}, err
	}
	defer end()
	deadline, ok := ctx.Deadline()
	if !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.opts.Timeout)
		defer cancel()
		deadline, _ = ctx.Deadline()
	}
	// 为重查和退避留出预算；所有尝试共用外层截止时间。
	attemptLimit := min(s.opts.Timeout, time.Until(deadline)/2)
	var retryAt time.Time
	for {
		s.mu.Lock()
		p := s.progressLocked()
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return p, err
		}
		if !s.ready {
			s.mu.Unlock()
			return p, ErrDisconnected
		}
		if p.ReceivedFrame > p.ExecutedFrame {
			s.mu.Unlock()
			return p, nil
		}
		if !retryAt.IsZero() && p.ReceivedFrame >= p.SealedFrame {
			s.mu.Unlock()
			return p, context.DeadlineExceeded
		}
		if delay := time.Until(retryAt); delay > 0 {
			changed := s.changed
			s.mu.Unlock()
			timer := time.NewTimer(delay)
			select {
			case <-changed:
			case <-ctx.Done():
			case <-timer.C:
			}
			timer.Stop()
			continue
		}
		req := &cmd.PVP_Catchup{RoomId: p.RoomID, TimelineID: p.TimelineID, AfterFrame: p.ReceivedFrame}
		s.mu.Unlock()
		attempt, cancel := context.WithTimeout(ctx, attemptLimit)
		result, _, err := s.request(attempt, "PVP_Catchup", req)
		cancel()
		if err == nil {
			return s.acceptCatchup(req, result.value.(*cmd.PVP_CatchupResp))
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return s.Progress(), err
		}
		retryAt = time.Now().Add(50 * time.Millisecond)
	}
}

func (s *Session) acceptCatchup(req *cmd.PVP_Catchup, v *cmd.PVP_CatchupResp) (FrameProgress, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return s.progressLocked(), ErrDisconnected
	}
	if v.RoomId != req.RoomId || v.TimelineID != req.TimelineID || v.ThroughFrame < req.AfterFrame || len(v.Frames) > frameBatchSize {
		return s.progressLocked(), ErrFrameBuffer
	}
	for i, f := range v.Frames {
		if f.Number != req.AfterFrame+int32(i)+1 || f.Number > v.ThroughFrame {
			return s.progressLocked(), ErrFrameBuffer
		}
	}
	if len(v.Frames) == 0 && v.ThroughFrame > req.AfterFrame {
		return s.progressLocked(), ErrFrameBuffer
	}
	if err := s.frames.add(v.TimelineID, v.Frames); err != nil {
		s.active.failLocked(err)
		return s.progressLocked(), err
	}
	s.frames.historyHead = max(s.frames.historyHead, v.ThroughFrame)
	s.signalLocked()
	return s.progressLocked(), nil
}

// ConfirmFrames 先记录消费者已执行的事实；响应丢失不回滚E，也不重投上行。
func (s *Session) ConfirmFrames(ctx context.Context, generation uint64, executed int32) (FrameProgress, error) {
	end, err := s.begin(context.Background())
	if err != nil {
		return FrameProgress{}, err
	}
	defer end()
	s.mu.Lock()
	if generation != s.generation {
		s.mu.Unlock()
		return FrameProgress{}, ErrFrameProgress
	}
	if err = s.frames.confirm(executed); err != nil {
		s.mu.Unlock()
		return FrameProgress{}, err
	}
	// 消费已经发生；取消或断连只取消上报，不能回滚本地E。
	if err = ctx.Err(); err != nil {
		p := s.progressLocked()
		s.mu.Unlock()
		return p, err
	}
	if !s.ready {
		p := s.progressLocked()
		s.mu.Unlock()
		return p, ErrDisconnected
	}
	req := &cmd.PVP_Progress{RoomId: s.frames.roomID, TimelineID: s.frames.timeline, ReceivedFrame: s.frames.received, ExecutedFrame: s.frames.executed}
	s.mu.Unlock()
	result, _, err := s.request(ctx, "PVP_Progress", req)
	if err != nil {
		return s.Progress(), err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return s.progressLocked(), ErrDisconnected
	}
	p := result.value.(*cmd.PVP_ProgressResp)
	if p.RoomId != req.RoomId || p.TimelineID != req.TimelineID || p.ExecutedFrame != req.ExecutedFrame || p.ReceivedFrame != req.ReceivedFrame || p.Ready != (req.ExecutedFrame >= s.frames.boundary) {
		return s.progressLocked(), ErrFrameProgress
	}
	return s.progressLocked(), nil
}
