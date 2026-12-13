package control

import (
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/player"
)

const (
	maxPageFrames = 32
	maxPageBytes  = 32 << 10
)

type framePage struct {
	Generation uint64 `json:"generation"`
	Index      int    `json:"index"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
}

// 游标以帧下标和帧内字节偏移推进。大帧可分多页读取，不依赖一次输出整份快照。
func readPage(p *player.Client, q framePage) (any, error) {
	o, err := p.ReadObservation(q.Generation, q.Index, q.Offset, q.Limit, maxPageBytes)
	if err != nil {
		return nil, err
	}
	if q.Limit == 0 {
		return map[string]any{
			"connected": o.Connected, "transportClosed": o.TransportClosed, "lastRequestSeq": o.LastRequestSeq,
			"createAttempts": o.CreateAttempts, "selectAttempts": o.SelectAttempts, "readyCount": o.ReadyCount,
			"accountRejects": o.AccountRejects, "rejections": o.Rejections, "endedCount": o.EndedCount,
			"generation": o.Generation, "paused": o.Paused, "overflow": o.Overflow, "frameCount": o.FrameCount,
			"bytes": o.Bytes, "held": o.Held, "consumed": o.Consumed, "ack": o.Ack, "ackSends": o.AckSends,
			"lastSentAck": o.LastSentAck, "restoreAttempts": o.RestoreAttempts, "restoreAck": o.RestoreAck, "upAttempts": o.UpAttempts,
		}, nil
	}
	parts := make([]map[string]any, 0, len(o.Frames))
	for _, f := range o.Frames {
		part := map[string]any{"index": q.Index, "offset": q.Offset, "sequence": f.Sequence, "requestSeq": f.RequestSeq, "commandHash": f.CommandHash, "payloadBytes": f.PayloadBytes, "rawBytes": f.RawBytes}
		if f.CommandHash == cmd.CmdDescriptors["FightRoom_AccessResp"].CommandHash {
			part["redacted"] = true
			q.Offset = f.RawBytes
		} else {
			part["raw"] = f.Raw
			q.Offset += len(f.Raw)
		}
		parts = append(parts, part)
		if q.Offset == f.RawBytes {
			q.Index++
			q.Offset = 0
		}
	}
	return map[string]any{"frames": parts, "next": q, "more": q.Index < o.FrameCount}, nil
}
