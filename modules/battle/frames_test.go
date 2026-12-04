package battle

import (
	"github.com/ngnl47/txbot/gen/cmd"
	"testing"
)

func TestFrameBufferMergesLiveHistoryAndConfirmsExplicitly(t *testing.T) {
	b := newFrames(7, "room", 100)
	if err := b.add("room", []cmd.PVP_Frame{{Number: 103}, {Number: 104}}); err != nil {
		t.Fatal(err)
	}
	if b.received != 100 {
		t.Fatal("较大帧号被当成连续进度")
	}
	input := []cmd.PVP_Frame{{Number: 101, Inputs: []cmd.PVP_FrameInput{{Commands: []cmd.PVP_Command{{CommandID: 9}}}}}, {Number: 102}}
	if err := b.add("room", input); err != nil {
		t.Fatal(err)
	}
	input[0].Inputs[0].Commands[0].CommandID = 99
	if b.received != 104 || b.executed != 100 {
		t.Fatalf("V/E混淆: %+v", b)
	}
	batch := b.read(3)
	if len(batch.Frames) != 4 || batch.Frames[0].Inputs[0].Commands[0].CommandID != 9 {
		t.Fatal(batch)
	}
	batch.Frames[0].Inputs[0].Commands[0].CommandID = 77
	if b.read(3).Frames[0].Inputs[0].Commands[0].CommandID != 9 {
		t.Fatal("消费者改写缓冲")
	}
	if err := b.confirm(105); err == nil {
		t.Fatal("确认未交付帧")
	}
	if err := b.confirm(102); err != nil {
		t.Fatal(err)
	}
	if b.executed != 102 || len(b.pending) != 2 {
		t.Fatal("确认未释放缓存")
	}
	if err := b.add("room", []cmd.PVP_Frame{{Number: 101}, {Number: 103}}); err != nil || b.received != 104 || len(b.pending) != 2 {
		t.Fatal("重复帧改变进度", err)
	}
}
func TestFrameBufferBoundsAndTimeline(t *testing.T) {
	b := newFrames(1, "room", 0)
	if err := b.add("other", []cmd.PVP_Frame{{Number: 1}}); err == nil {
		t.Fatal("混入其他时间轴")
	}
	if err := b.add("room", []cmd.PVP_Frame{{Number: 257}}); err == nil {
		t.Fatal("超窗口没有拒绝")
	}
	if b.received != 0 || len(b.pending) != 0 {
		t.Fatal("失败污染缓存")
	}
	huge := cmd.PVP_Frame{Number: 1, Inputs: make([]cmd.PVP_FrameInput, 23000)}
	if err := b.add("room", []cmd.PVP_Frame{huge}); err == nil {
		t.Fatal("字节预算无限")
	}
	if len(b.pending) != 0 {
		t.Fatal("超预算载荷被保留")
	}
	if err := b.add("room", []cmd.PVP_Frame{{Number: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := b.confirm(1); err == nil {
		t.Fatal("未读取即可确认")
	}
}
