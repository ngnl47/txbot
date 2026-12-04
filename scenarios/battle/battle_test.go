package battle

import (
	"github.com/ngnl47/txbot/gen/cmd"
	core "github.com/ngnl47/txbot/modules/battle"
	"testing"
)

func TestConsumerChecksTargetFrameAndFullInputBeforeConfirm(t *testing.T) {
	want := &cmd.PVP_Input{RoomId: 7, TargetFrame: 12, InputSeq: 3, MoveX: 1, MoveY: 2, Commands: []cmd.PVP_Command{{CommandID: 9, Code: 4}}}
	cases := []struct {
		name   string
		change func(*cmd.PVP_FrameInput)
	}{
		{"correct", func(*cmd.PVP_FrameInput) {}},
		{"code", func(i *cmd.PVP_FrameInput) { i.Commands[0].Code++ }},
		{"movement", func(i *cmd.PVP_FrameInput) { i.MoveX++ }},
		{"sequence", func(i *cmd.PVP_FrameInput) { i.InputSeq++ }},
		{"missing", func(i *cmd.PVP_FrameInput) { i.Commands = nil }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			input := cmd.PVP_FrameInput{RoleID: 11, InputSeq: 3, MoveX: 1, MoveY: 2, Commands: []cmd.PVP_Command{{CommandID: 9, Code: 4}}}
			c.change(&input)
			b := core.FrameBatch{Frames: []cmd.PVP_Frame{{Number: 11}, {Number: 12, Inputs: []cmd.PVP_FrameInput{input}}}}
			last, found, err := inspectBatch(b, 11, 10, want)
			if c.name == "correct" {
				if err != nil || !found || last != 12 {
					t.Fatal(last, found, err)
				}
			} else if err == nil {
				t.Fatal("错误输入被确认")
			}
		})
	}
	b := core.FrameBatch{Frames: []cmd.PVP_Frame{{Number: 11, Inputs: []cmd.PVP_FrameInput{{RoleID: 11, InputSeq: 3, MoveX: 1, MoveY: 2, Commands: []cmd.PVP_Command{{CommandID: 9, Code: 4}}}}}}}
	if _, _, err := inspectBatch(b, 11, 10, want); err == nil {
		t.Fatal("错误目标帧被确认")
	}
}
