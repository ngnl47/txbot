// Package battle 管理 KCP 战斗会话、帧时间映射与连续消费进度，不维护大厅 SID。
package battle

import (
	"errors"
	"github.com/ngnl47/txbot/gen/cmd"
)

var (
	ErrUncalibrated = errors.New("battle: time calibration required")
	ErrFrameWindow  = errors.New("battle: target outside frame window")
)

const calibrationMicros int64 = 2_000_000

// Timing 供调用方观察校准；服务端处理时间不能当作网络 RTT。
type Timing struct {
	NetworkRTTMicros       int64  `json:"networkRTTMicros"`
	ServerProcessingMicros int64  `json:"serverProcessingMicros"`
	JitterMicros           int64  `json:"jitterMicros"`
	TimelineID             string `json:"timelineId"`
}
type clock struct {
	timing     Timing
	anchor     cmd.PVP_ProbeResp
	offset, at int64
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
func (c *clock) observe(c1, c4 int64, r cmd.PVP_ProbeResp) error {
	elapsed, dwell := c4-c1, r.SentMicros-r.ReceivedMicros
	if c4 < c1 || r.ReceivedMicros < 0 || dwell < 0 || dwell > elapsed || elapsed > 1_000_000 || r.TimelineID == "" || r.FrameMicros <= 0 || r.FutureFrames <= 0 || r.SealedFrame < 0 || r.EndFrame < r.SealedFrame {
		return errors.New("battle: invalid time sample")
	}
	rtt := elapsed - dwell
	offset := (r.ReceivedMicros - c1 + r.SentMicros - c4) / 2
	if c.timing.TimelineID != "" {
		if r.TimelineID != c.timing.TimelineID || c4 <= c.at || r.SealedFrame < c.anchor.SealedFrame || r.FrameMicros != c.anchor.FrameMicros {
			return errors.New("battle: discontinuous or outlier sample")
		}
	}
	if c.timing.TimelineID != "" && c4-c.at <= calibrationMicros {
		// 有效期内平滑与滤噪；过期后用合法新样本重新建立网络基线。
		if rtt > max(100_000, 4*c.timing.NetworkRTTMicros) || abs(offset-c.offset) > max(100_000, rtt) {
			return errors.New("battle: outlier sample")
		}
		c.timing.JitterMicros = (3*c.timing.JitterMicros + abs(rtt-c.timing.NetworkRTTMicros)/2) / 4
		c.timing.NetworkRTTMicros = (3*c.timing.NetworkRTTMicros + rtt) / 4
		c.offset = (3*c.offset + offset) / 4
	} else {
		c.offset = offset
		c.timing.NetworkRTTMicros = rtt
		c.timing.JitterMicros = 0
	}
	c.at, c.anchor = c4, r
	c.timing.TimelineID = r.TimelineID
	c.timing.ServerProcessingMicros = dwell
	return nil
}
func (c *clock) serverNow(now int64) int64 { return now + c.offset }
func (c *clock) selectFrame(now int64, sealed int32) (int32, error) {
	if c.timing.TimelineID == "" || now < c.at || now-c.at > calibrationMicros {
		return 0, ErrUncalibrated
	}
	// Q=10ms、M=2ms 为当前示例余量；RTT/2 仍只是假设链路近似对称。
	budget := c.timing.NetworkRTTMicros/2 + c.timing.JitterMicros + 10_000 + 2_000
	return targetFrame(c.serverNow(now), budget, max(sealed, c.anchor.SealedFrame), c.anchor)
}
func targetFrame(serverNow, budget int64, sealed int32, r cmd.PVP_ProbeResp) (int32, error) {
	target := max((serverNow+budget)/r.FrameMicros+1, int64(sealed)+1)
	if target > int64(sealed)+int64(r.FutureFrames) || target > int64(r.EndFrame) {
		return 0, ErrFrameWindow
	}
	return int32(target), nil
}
