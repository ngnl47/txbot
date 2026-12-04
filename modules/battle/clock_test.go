package battle

import (
	"errors"
	"github.com/ngnl47/txbot/gen/cmd"
	"testing"
)

func sample() cmd.PVP_ProbeResp {
	return cmd.PVP_ProbeResp{TimelineID: "room-a", ReceivedMicros: 5010000, SentMicros: 5040000, FrameMicros: 50000, SealedFrame: 100, FutureFrames: 8, EndFrame: 1200}
}
func TestProbeSubtractsServerDwellAndSelectsStrictDeadline(t *testing.T) {
	var c clock
	if err := c.observe(1000000, 1050000, sample()); err != nil {
		t.Fatal(err)
	}
	if c.timing.NetworkRTTMicros != 20000 || c.timing.ServerProcessingMicros != 30000 {
		t.Fatalf("时间分类: %+v", c.timing)
	}
	if got := c.serverNow(1050000); got != 5050000 {
		t.Fatalf("映射=%d", got)
	}
	f, err := targetFrame(5020000, 50000, 100, sample())
	if err != nil || f != 102 {
		t.Fatalf("严格截止应选102: %d %v", f, err)
	}
	f, err = targetFrame(5000000, 0, 100, sample())
	if err != nil || f != 101 {
		t.Fatalf("等号选下一帧: %d %v", f, err)
	}
}
func TestProbeRejectsInvalidOutlierAndStaleCalibration(t *testing.T) {
	var c clock
	r := sample()
	r.SentMicros = r.ReceivedMicros + 60000
	if c.observe(1000000, 1050000, r) == nil {
		t.Fatal("接受了负网络RTT")
	}
	if err := c.observe(1000000, 1050000, sample()); err != nil {
		t.Fatal(err)
	}
	prior := c.timing
	r = sample()
	r.ReceivedMicros += 1000000
	r.SentMicros += 1000000
	if c.observe(2000000, 2900000, r) == nil {
		t.Fatal("接受了异常RTT")
	}
	if c.timing != prior {
		t.Fatal("异常样本污染校准")
	}
	if _, err := c.selectFrame(4000000, 100); !errors.Is(err, ErrUncalibrated) {
		t.Fatalf("旧校准仍可用: %v", err)
	}
	r = sample()
	r.TimelineID = "other"
	if c.observe(1000000, 1050000, r) == nil {
		t.Fatal("同一连接替换了时间轴")
	}
}
func TestTargetWindowNeverClamps(t *testing.T) {
	r := sample()
	if _, err := targetFrame(5400000, 0, 100, r); !errors.Is(err, ErrFrameWindow) {
		t.Fatalf("超窗静默截断: %v", err)
	}
	r.EndFrame = 101
	if _, err := targetFrame(5020000, 50000, 100, r); !errors.Is(err, ErrFrameWindow) {
		t.Fatalf("超过结算帧: %v", err)
	}
}

func TestValidSamplesSmoothNetworkJitter(t *testing.T) {
	var c clock
	if err := c.observe(1000000, 1050000, sample()); err != nil {
		t.Fatal(err)
	}
	r := sample()
	r.ReceivedMicros = 5112000
	r.SentMicros = 5142000
	r.SealedFrame = 102
	if err := c.observe(1100000, 1154000, r); err != nil {
		t.Fatal(err)
	}
	if c.timing.NetworkRTTMicros != 21000 || c.timing.JitterMicros != 500 || c.timing.ServerProcessingMicros != 30000 {
		t.Fatalf("未平滑: %+v", c.timing)
	}
}

func TestExpiredCalibrationAcceptsNewStableNetworkBaseline(t *testing.T) {
	var c clock
	if err := c.observe(1000000, 1050000, sample()); err != nil {
		t.Fatal(err)
	}
	r := sample()
	r.ReceivedMicros = 8075000
	r.SentMicros = 8105000
	r.SealedFrame = 162
	if err := c.observe(4000000, 4180000, r); err != nil {
		t.Fatal("有效但改变的RTT永远无法重校准", err)
	}
	if c.timing.NetworkRTTMicros != 150000 || c.timing.JitterMicros != 0 {
		t.Fatal(c.timing)
	}
	if _, err := c.selectFrame(4180000, 162); err != nil {
		t.Fatal(err)
	}
}
