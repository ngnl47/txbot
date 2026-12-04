package tests

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/gen/data"
)

func samples() map[string]any {
	zero, no := int32(0), false
	item := &data.GDItem{ItemId: 1001, Quantity: 9007199254740991}
	member := &data.GDRankMember{RoleId: 100000000001, Rank: 1, Score: 12.5, ServerId: 1, Name: "重复中文", HeadImg: "", Level: 2, LegionId: 0, LegionName: "", LordLvl: 3, AchievedAt: 1700000000000}
	return map[string]any{
		"FightRoom_List":         &cmd.FightRoom_List{MapID: 1001, AfterRoomID: 470000, Limit: 10},
		"FightRoom_ListResp":     &cmd.FightRoom_ListResp{Rooms: []cmd.FightRoom_State{{RoomId: 470001, Stage: "preparing"}}, NextRoomID: 470001},
		"FightRoom_Join":         &cmd.FightRoom_Join{RoomId: 470001, Team: data.EnumPvpTeam_Blue},
		"FightRoom_Current":      &cmd.FightRoom_Current{},
		"FightRoom_CurrentResp":  &cmd.FightRoom_CurrentResp{Status: "pending", RoomId: 470001},
		"FightRoom_Create":       &cmd.FightRoom_Create{MapID: 1001, Options: &cmd.FightRoom_Options{PrepareSeconds: &zero, AllowOwnerStart: &no}},
		"FightRoom_StartFight":   &cmd.FightRoom_StartFight{RoomId: 470001},
		"Bag_Claim":              &cmd.Bag_Claim{},
		"Bag_ClaimResp":          &cmd.Bag_ClaimResp{Reward: item, Items: map[int32]*data.GDItem{1001: item, 1002: nil}},
		"Rank_GetServerRankResp": &cmd.Rank_GetServerRankResp{List: []*data.GDRankMember{member, nil}, MyRank: member},
		"PVP_Probe":              &cmd.PVP_Probe{RoomId: 470001},
		"PVP_ProbeResp":          &cmd.PVP_ProbeResp{TimelineID: "epoch-a", ReceivedMicros: 5010000, SentMicros: 5040000, FrameMicros: 50000, SealedFrame: 100, FutureFrames: 8, EndFrame: 1200},
		"PVP_Input":              &cmd.PVP_Input{RoomId: 470001, TargetFrame: 8, InputSeq: 2, MoveX: -3, MoveY: 4, Commands: []cmd.PVP_Command{{CommandID: 1, Code: 9}}},
		"PVP_Frames":             &cmd.PVP_Frames{RoomId: 470001, TimelineID: "epoch-a", Frames: []cmd.PVP_Frame{{Number: 8, Inputs: []cmd.PVP_FrameInput{{RoleID: 1001, InputSeq: 2, MoveX: -3, MoveY: 4, Commands: []cmd.PVP_Command{{CommandID: 1, Code: 9}}}}}}},
		"PVP_ConnectResp":        &cmd.PVP_ConnectResp{State: cmd.FightRoom_State{RoomId: 470001, Frame: 8, Actions: 2}, TimelineID: "epoch-a", RecoveryFrame: 8, CommandID: 99},
		"PVP_Resume":             &cmd.PVP_Resume{RoomId: 470001, Ticket: "ticket", TimelineID: "epoch-a", ExecutedFrame: 3},
		"PVP_ResumeResp":         &cmd.PVP_ResumeResp{State: cmd.FightRoom_State{RoomId: 470001, Frame: 8}, TimelineID: "epoch-a", RecoveryFrame: 8, CommandID: 99},
		"PVP_Catchup":            &cmd.PVP_Catchup{RoomId: 470001, TimelineID: "epoch-a", AfterFrame: 3},
		"PVP_CatchupResp":        &cmd.PVP_CatchupResp{RoomId: 470001, TimelineID: "epoch-a", ThroughFrame: 8, Frames: []cmd.PVP_Frame{{Number: 4}}},
		"PVP_Progress":           &cmd.PVP_Progress{RoomId: 470001, TimelineID: "epoch-a", ReceivedFrame: 8, ExecutedFrame: 7},
		"PVP_ProgressResp":       &cmd.PVP_ProgressResp{RoomId: 470001, TimelineID: "epoch-a", ReceivedFrame: 8, ExecutedFrame: 7, Ready: false},
		"PVP_Act":                &cmd.PVP_Act{RoomId: 470001},
		"FightRoom_State":        &cmd.FightRoom_State{RoomId: 470001, Stage: "preparing", OwnerRoleID: 1001, Members: []cmd.FightRoom_Member{{RoleID: 1001, Team: data.EnumPvpTeam_Red}, {RoleID: 1002, Team: data.EnumPvpTeam_Blue}}, Frame: 0, Actions: 2, Ended: false},
	}
}

func TestClientProtocol(t *testing.T) {
	for name, value := range samples() {
		payload, err := cmd.EncodeBONCommand(name, value)
		if err != nil {
			t.Fatal(err)
		}
		desc, got, err := cmd.DecodeBONCommand(cmd.CmdDescriptors[name].CommandHash, payload)
		if err != nil || desc.Name != name || !reflect.DeepEqual(got, value) {
			t.Fatalf("%s: %#v %v", name, got, err)
		}
	}
	for _, name := range []string{"FightRoom_CreateInstance", "FightRoom_JoinMember", "FightRoom_Membership"} {
		if _, ok := cmd.CmdDescriptors[name]; ok {
			t.Fatal("内部命令泄露", name)
		}
	}
	if cmd.ResponseNamesByRoute[cmd.CmdDescriptors["Bag_Claim"].RouteID] != "Bag_ClaimResp" {
		t.Fatal("请求响应关联丢失")
	}
	if cmd.NotificationNamesByRoute[cmd.CmdDescriptors["FightRoom_State"].RouteID] != "FightRoom_State" {
		t.Fatal("通知映射丢失")
	}
	if _, err := cmd.EncodeBONCommand("unknown", nil); err == nil {
		t.Fatal("未知命令被接受")
	}
	if _, _, err := cmd.DecodeBONCommand(cmd.CmdDescriptors["PVP_Act"].CommandHash, []byte{255}); err == nil {
		t.Fatal("非法 BON 被接受")
	}
}

type exchange struct {
	Bodies        map[string]string            `json:"bodies"`
	Commands      map[string]cmd.CmdDescriptor `json:"commands"`
	Responses     map[int32]string             `json:"responses"`
	Notifications map[int32]string             `json:"notifications"`
}

// 本用例由 TS 驱动，输入与预期分别在两端声明，不以 Go 自身往返代替互通。
func TestProtocolExchange(t *testing.T) {
	path := os.Getenv("TXBOT_EXCHANGE_FILE")
	if path == "" {
		t.Skip("由 tests/protocol-cross.ts 提供交换文件")
	}
	if os.Getenv("TXBOT_EXCHANGE_MODE") == "encode" {
		out := exchange{Bodies: map[string]string{}, Commands: cmd.CmdDescriptors, Responses: cmd.ResponseNamesByRoute, Notifications: cmd.NotificationNamesByRoute}
		for name, value := range samples() {
			b, err := cmd.EncodeBONCommand(name, value)
			if err != nil {
				t.Fatal(err)
			}
			out.Bodies[name] = hex.EncodeToString(b)
		}
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var input map[string]string
	if err = json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	expected := samples()
	if len(input) != len(expected) {
		t.Fatal("交换样本不完整")
	}
	for name, value := range expected {
		b, err := hex.DecodeString(input[name])
		if err != nil {
			t.Fatal(err)
		}
		_, got, err := cmd.DecodeBONCommand(cmd.CmdDescriptors[name].CommandHash, b)
		if err != nil || !reflect.DeepEqual(got, value) {
			t.Fatalf("TS→Go %s: %#v %v", name, got, err)
		}
	}
}
