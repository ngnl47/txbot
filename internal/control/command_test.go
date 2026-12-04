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
