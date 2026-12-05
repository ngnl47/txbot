package battle

import (
	"errors"
	"github.com/ngnl47/txbot/gen/cmd"
	"slices"
)

const frameCapacity = 256
const frameByteCapacity = 1 << 20
const frameBatchSize = 32

var ErrFrameGap = errors.New("battle: missing frame, explicit catchup required")
var ErrFrameRecovery = errors.New("battle: frame recovery required")
var ErrFrameBuffer = errors.New("battle: frame buffer limit or discontinuous timeline")
var ErrFrameProgress = errors.New("battle: invalid or stale frame confirmation")

// FrameBatch 是交给消费者的独立副本；Generation 防止旧连接上的处理结果确认新连接。
type FrameBatch struct {
	Generation uint64          `json:"generation"`
	RoomID     int64           `json:"roomId"`
	TimelineID string          `json:"timelineId"`
	Frames     []cmd.PVP_Frame `json:"frames"`
}

// FrameProgress 区分收到、执行和本轮恢复目标；InputReady 不代表时间校准仍有效。
type FrameProgress struct {
	Generation     uint64 `json:"generation"`
	RoomID         int64  `json:"roomId"`
	TimelineID     string `json:"timelineId"`
	ReceivedFrame  int32  `json:"receivedFrame"`
	ExecutedFrame  int32  `json:"executedFrame"`
	RecoveryFrame  int32  `json:"recoveryFrame"`
	SealedFrame    int32  `json:"sealedFrame"`
	WatermarkFresh bool   `json:"watermarkFresh"`
	InputReady     bool   `json:"inputReady"`
}

type frameBuffer struct {
	roomID                                  int64
	timeline                                string
	received, executed, delivered, boundary int32
	historyHead                             int32
	bytes                                   int
	pending                                 map[int32]cmd.PVP_Frame
}

func newFrames(roomID int64, timeline string, executed int32) frameBuffer {
	return frameBuffer{roomID: roomID, timeline: timeline, received: executed, executed: executed, delivered: executed, pending: make(map[int32]cmd.PVP_Frame)}
}
func copyFrame(f cmd.PVP_Frame) cmd.PVP_Frame {
	f.Inputs = slices.Clone(f.Inputs)
	for i := range f.Inputs {
		f.Inputs[i].Commands = slices.Clone(f.Inputs[i].Commands)
	}
	return f
}

// 按持有的结构与切片元素计费，不包含Go分配器和map额外开销；帧数上限同时限制索引。
func frameBytes(f cmd.PVP_Frame) int {
	n := 32 + 48*len(f.Inputs)
	for _, i := range f.Inputs {
		n += 8 * len(i.Commands)
	}
	return n
}
func (b *frameBuffer) add(timeline string, frames []cmd.PVP_Frame) error {
	if timeline == "" || (b.timeline != "" && timeline != b.timeline) {
		return ErrFrameBuffer
	}
	extra := make(map[int32]cmd.PVP_Frame, len(frames))
	size := 0
	for _, f := range frames {
		if f.Number <= 0 {
			return ErrFrameBuffer
		}
		if f.Number <= b.executed {
			continue
		}
		if int64(f.Number) > int64(b.executed)+frameCapacity {
			return ErrFrameBuffer
		}
		if _, exists := b.pending[f.Number]; exists {
			continue
		}
		if _, exists := extra[f.Number]; exists {
			continue
		}
		size += frameBytes(f)
		if b.bytes+size > frameByteCapacity {
			return ErrFrameBuffer
		}
		extra[f.Number] = f
	}
	b.timeline = timeline
	for n, f := range extra {
		b.pending[n] = copyFrame(f)
	}
	b.bytes += size
	for {
		if _, ok := b.pending[b.received+1]; !ok {
			break
		}
		b.received++
	}
	return nil
}
func (b *frameBuffer) read(generation uint64) FrameBatch {
	out := FrameBatch{Generation: generation, RoomID: b.roomID, TimelineID: b.timeline}
	for n := b.executed + 1; n <= b.received && len(out.Frames) < frameBatchSize; n++ {
		out.Frames = append(out.Frames, copyFrame(b.pending[n]))
		b.delivered = max(b.delivered, n)
	}
	return out
}
func (b *frameBuffer) confirm(executed int32) error {
	if executed < b.executed || executed > b.delivered {
		return ErrFrameProgress
	}
	for n := b.executed + 1; n <= executed; n++ {
		b.bytes -= frameBytes(b.pending[n])
		delete(b.pending, n)
	}
	b.executed = executed
	return nil
}
