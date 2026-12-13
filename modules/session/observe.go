package session

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
)

// 单代上限为容量用例的 1024 条、1 MiB 留出前置操作和 SID 信封空间。
const (
	maxObservedFrames = 2048
	maxObservedBytes  = 4 << 20
)

// 句柄释放后同名玩家也不能复用旧游标。
var observationGeneration atomic.Uint64
var ErrObservationCursor = errors.New("观测游标无效或已换代")
var ErrObservationDisabled = errors.New("玩家未开启协议观测")
var ErrObservationFull = errors.New("玩家协议观测达到上限")

// ObservedFrame.Raw 保存 417 的完整正文（8 字节 SID 序号和原始 Due 帧），末尾为 BON。
type ObservedFrame struct {
	Sequence     uint64
	RequestSeq   int32
	CommandHash  uint32
	PayloadBytes int
	RawBytes     int
	Raw          []byte
}

// Observation 只描述本机事实。除累计 Ack 和暂停设置外，计数与原帧按物理接入换代。
// AckSends 仅统计本机发送成功的 416，无法证明 Gate 已经裁剪邮箱。
type Observation struct {
	CreateAttempts, SelectAttempts, ReadyCount, AccountRejects, Rejections, EndedCount uint64
	Connected, TransportClosed                                                         bool
	LastRequestSeq                                                                     int32
	Generation                                                                         uint64
	Paused, Overflow                                                                   bool
	Frames                                                                             []ObservedFrame
	FrameCount, Bytes, Held, Consumed                                                  int
	Ack, LastSentAck, AckSends                                                         uint64
	RestoreAck, RestoreAttempts, UpAttempts                                            uint64
}

// Observation 返回独立快照，调用方修改原帧不会影响待消费数据。
func (s *Session) Observation() (Observation, error) {
	return s.readObservation(0, 0, 0, maxObservedFrames, maxObservedBytes)
}

// ReadObservation 只复制本页所需的字节。limit 为零时仅读取统计，跨帧时 offset 归零。
func (s *Session) ReadObservation(generation uint64, index, offset, limit, budget int) (Observation, error) {
	if limit > 0 && generation == 0 {
		return Observation{}, ErrObservationCursor
	}
	return s.readObservation(generation, index, offset, limit, budget)
}

func (s *Session) readObservation(generation uint64, index, offset, limit, budget int) (Observation, error) {
	if s.observation == nil {
		return Observation{}, ErrObservationDisabled
	}
	s.mu.Lock()
	out := *s.observation
	out.Ack = s.ack
	out.Connected = s.current != nil && s.current.conn != nil && s.current.err == nil
	s.mu.Unlock()
	// 已入库帧只读，后续追加不会覆盖快照范围。
	frames := out.Frames
	out.FrameCount = len(frames)
	out.Frames = nil
	if generation != 0 && generation != out.Generation || index < 0 || index > len(frames) || offset < 0 || limit < 0 || budget <= 0 ||
		offset != 0 && (index == len(frames) || offset >= len(frames[index].Raw)) {
		return Observation{}, ErrObservationCursor
	}
	for _, f := range frames[index : index+min(limit, len(frames)-index)] {
		size := min(budget, len(f.Raw)-offset)
		f.Raw = bytes.Clone(f.Raw[offset : offset+size])
		out.Frames = append(out.Frames, f)
		budget -= size
		if budget == 0 {
			break
		}
		offset = 0
	}
	return out, nil
}

// PauseConsumption 仅暂停 SID 业务消费，不阻塞接入控制帧。暂停设置跨恢复保留。
func (s *Session) PauseConsumption() error {
	s.receive.Lock()
	defer s.receive.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observation == nil {
		return ErrObservationDisabled
	}
	if s.closed {
		return ErrClosed
	}
	s.observation.Paused = true
	return nil
}

// ResumeConsumption 按到达顺序消费当前代次积压帧，旧指令不得解除新连接的暂停。
func (s *Session) ResumeConsumption(ctx context.Context, generation uint64) error {
	s.receive.Lock()
	defer s.receive.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		o, a := s.observation, s.current
		if o == nil {
			s.mu.Unlock()
			return ErrObservationDisabled
		}
		if o.Generation != generation {
			s.mu.Unlock()
			return ErrObservationCursor
		}
		if s.closed || a == nil || a.err != nil {
			s.mu.Unlock()
			return ErrDisconnected
		}
		if o.Held == 0 {
			o.Paused = false
			s.mu.Unlock()
			return nil
		}
		data := o.Frames[len(o.Frames)-o.Held].Raw
		o.Held--
		s.mu.Unlock()
		if err := s.receiveDown(a, data, false); err != nil {
			a.fail(err)
			return err
		}
	}
}

// capture 在会话锁内执行。已消费帧也计入证据上限，不静默覆盖旧记录。
func (o *Observation) capture(frame ObservedFrame) error {
	if len(o.Frames) >= maxObservedFrames || len(frame.Raw) > maxObservedBytes-o.Bytes {
		o.Overflow = true
		return ErrObservationFull
	}
	frame.RawBytes = len(frame.Raw)
	frame.Raw = bytes.Clone(frame.Raw)
	o.Bytes += len(frame.Raw)
	o.Frames = append(o.Frames, frame)
	if o.Paused {
		o.Held++
	}
	return nil
}
