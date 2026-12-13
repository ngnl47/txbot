package control

import (
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/player"
	"testing"
)

func TestDecodeGeneratedRequestAndRejectInvalidCommands(t *testing.T) {
	c, body, err := decode([]byte(`{"id":"1","op":"player.call","player":"p1","command":"System_Ping","args":{"ProbeID":7}}`))
	if err != nil || c.ID != "1" || body.(*cmd.System_Ping).ProbeID != 7 {
		t.Fatal(c, body, err)
	}
	for _, line := range []string{
		`{"id":"1","op":"player.call","player":"p1","command":"PVP_Act","args":{}}`,
		`{"id":"1","op":"player.call","player":"p1","command":"System_Ping","args":{"ProbeID":"x"}}`,
		`{"id":"1","op":"player.call","player":"p1","command":"System_Ping","args":{"typo":1}}`,
		`{"id":"1","op":"player.call","player":"p1","command":"System_Ping","args":null}`,
		`{"id":"1","op":"player.login","player":"p1"}`,
		`{"id":"1","op":"unknown"}`,
		`{"id":"1","op":"exit"} {}`,
	} {
		if _, _, err := decode([]byte(line)); err == nil {
			t.Fatalf("接受非法命令 %s", line)
		}
	}
}

func TestBattleCommandsUsePlayerOperations(t *testing.T) {
	for _, raw := range []string{
		`{"id":"j","op":"battle.enter","player":"p","args":{"roomId":7}}`,
		`{"id":"cold","op":"battle.recover","player":"p"}`,
		`{"id":"r","op":"battle.resume","player":"p","args":{"roomId":7}}`,
		`{"id":"i","op":"battle.input","player":"p","args":{"moveX":2,"commands":[9]}}`,
		`{"id":"t","op":"battle.probe","player":"p"}`,
		`{"id":"f","op":"battle.frames","player":"p"}`,
		`{"id":"c","op":"battle.catchup","player":"p"}`,
		`{"id":"s","op":"battle.status","player":"p"}`,
		`{"id":"e","op":"battle.confirm","player":"p","args":{"generation":2,"executedFrame":20}}`,
		`{"id":"l","op":"battle.leave","player":"p"}`,
	} {
		if _, _, err := decode([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
}

func TestOpenRoomCommandsUseGeneratedProtocols(t *testing.T) {
	for _, raw := range []string{
		`{"id":"list","op":"player.call","player":"a","command":"FightRoom_List","args":{"mapID":1001,"afterRoomID":0,"limit":20}}`,
		`{"id":"join","op":"player.call","player":"b","command":"FightRoom_Join","args":{"roomId":42,"team":2}}`,
		`{"id":"current","op":"player.call","player":"b","command":"FightRoom_Current","args":{}}`,
	} {
		if _, _, err := decode([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestColdRecoveryErrorDoesNotExposeStateOrCredentials(t *testing.T) {
	for err, code := range map[error]string{player.ErrNoCurrentRoom: "no_current_room", player.ErrRoomNotReady: "room_not_ready"} {
		if got := publicError(err); got.Code != code {
			t.Fatal(got)
		}
	}
}

func TestPlayerStdioContracts(t *testing.T) {
	for _, raw := range []string{
		`{"op":"player.servers"}`,
		`{"op":"player.ticket","credential":"a","loginURL":"http://login","serverId":2}`,
		`{"op":"player.connect","observe":true,"args":{"ticketId":"ref"}}`,
		`{"op":"player.connect","args":{"endpoint":"ws://gate","ticket":"external"}}`,
		`{"op":"player.createRole","args":{"name":"alice"}}`,
		`{"op":"player.selectRole","roleId":7}`,
		`{"op":"player.logout"}`,
		`{"op":"player.send","command":"FightRoom_Act","args":{"roomId":1}}`,
		`{"op":"player.send","command":"PVP_Act","args":{"roomId":1}}`,
		`{"op":"player.pause"}`, `{"op":"player.observation"}`,
		`{"op":"player.frames","args":{"generation":1,"index":4,"offset":8,"limit":8}}`,
		`{"op":"player.resume","args":{"generation":1}}`,
	} {
		if _, _, err := decode([]byte(`{"id":"x","player":"p",` + raw[1:])); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{
		`{"op":"player.connect","args":{"ticketId":"x","endpoint":"ws://other"}}`,
		`{"op":"player.ticket","credential":"a","serverId":-1}`,
		`{"op":"player.selectRole"}`, `{"op":"player.resume"}`,
		`{"op":"player.frames","args":{"generation":1,"offset":-1}}`,
		`{"op":"player.frames","args":{"generation":1,"limit":33}}`,
		`{"op":"player.send","command":"Bag_Get"}`,
		`{"op":"player.send","command":"PVP_Input"}`,
	} {
		if _, _, err := decode([]byte(`{"id":"x","player":"p",` + raw[1:])); err == nil {
			t.Fatal(raw)
		}
	}
}
