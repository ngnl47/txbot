package battle

import (
	"context"
	"github.com/ngnl47/txbot/gen/cmd"
)

func (s *Session) signalLocked() { close(s.changed); s.changed = make(chan struct{}) }
func (s *Session) progressLocked() FrameProgress {
	b := &s.frames
	return FrameProgress{Generation: s.generation, RoomID: b.roomID, TimelineID: b.timeline, ReceivedFrame: b.received, ExecutedFrame: b.executed, RecoveryFrame: b.boundary, InputReady: s.ready && b.authorized}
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
		if len(s.frames.pending) > 0 || s.frames.received < max(s.sealed, s.frames.boundary) {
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

// Catchup 只请求一批缺失历史；未知结果不自动重投，实时通知由同一缓冲合并。
func (s *Session) Catchup(ctx context.Context) (FrameProgress, error) {
	end, err := s.begin(ctx)
	if err != nil {
		return FrameProgress{}, err
	}
	defer end()
	s.mu.Lock()
	if !s.ready {
		s.mu.Unlock()
		return FrameProgress{}, ErrDisconnected
	}
	b := &s.frames
	if b.received > b.executed || (!b.authorized && b.received >= b.boundary) {
		p := s.progressLocked()
		s.mu.Unlock()
		return p, nil
	}
	req := &cmd.PVP_Catchup{RoomId: b.roomID, TimelineID: b.timeline, AfterFrame: b.received}
	s.mu.Unlock()
	result, _, err := s.request(ctx, "PVP_Catchup", req)
	if err != nil {
		return s.Progress(), err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return s.progressLocked(), ErrDisconnected
	}
	v := result.value.(*cmd.PVP_CatchupResp)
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
	if err = s.frames.add(v.TimelineID, v.Frames); err != nil {
		s.active.failLocked(err)
		return s.progressLocked(), err
	}
	s.sealed = max(s.sealed, v.ThroughFrame)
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
	if p.Ready && !s.frames.authorized {
		// 长追帧可能使入场时的探测失效；恢复完成后重新建立时间基线。
		s.clock = clock{}
	}
	s.frames.authorized = p.Ready
	return s.progressLocked(), nil
}
