package control

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dobyte/due/v2/packet"
	"github.com/gorilla/websocket"
	"github.com/ngnl47/txbot/gen/cmd"
)

// 单个回环端点只模拟公开协议，验证 stdio 经 Due Client 的操作及原帧交付。
func TestPlayerStdioAccountAndFrames(t *testing.T) {
	var endpoint string
	original := make(chan []byte, 1)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/login/server-list":
			fmt.Fprint(w, `{"servers":[{"id":2}]}`)
			return
		case "/v1/sessions":
			var req struct {
				ServerID   int64
				Credential string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ServerID != 2 || req.Credential != "alice" {
				w.WriteHeader(400)
				return
			}
			fmt.Fprintf(w, `{"accountID":10,"serverID":2,"roles":[],"ticket":"private-ticket","gateTarget":{"instanceID":"g","endpoints":{"gate.websocket":%q}}}`, endpoint)
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		write := func(route int32, data []byte) error {
			out, e := packet.PackMessage(route, 0, data)
			if e != nil {
				return e
			}
			defer out.Release()
			return ws.WriteMessage(websocket.BinaryMessage, out.Bytes())
		}
		for {
			_, raw, e := ws.ReadMessage()
			if e != nil {
				return
			}
			_, _, buf, e := packet.Read(bytes.NewReader(raw))
			if e != nil {
				return
			}
			route, seq, body, e := packet.UnpackMessage(buf)
			if e != nil {
				buf.Release()
				return
			}
			data := bytes.Clone(body.Bytes())
			buf.Release()
			switch route {
			case 410:
				if !bytes.Contains(data, []byte("private-ticket")) {
					t.Error("账号票未正确传入")
					return
				}
				e = write(411, nil)
			case 412:
				var q struct {
					Op     string
					RoleID int64
				}
				if json.Unmarshal(data, &q) != nil {
					return
				}
				switch {
				case q.Op == "CreateRole":
					e = write(413, []byte(`{"roleID":47}`))
				case q.RoleID != 47:
					e = write(413, []byte(`{"error":"denied"}`))
				default:
					e = write(415, []byte(`{"roleID":47,"sessionID":77,"recoveryCredential":"private-recovery"}`))
				}
			case 418:
				e = write(419, nil)
			case cmd.CmdDescriptors["System_Ping"].RouteID:
				b, _ := cmd.EncodeBONCommand("System_Pong", &cmd.System_Pong{ProbeID: 9})
				f, _ := packet.PackMessage(route, seq, b)
				e = write(417, append(binary.BigEndian.AppendUint64(nil, 4), f.Bytes()...))
				f.Release()
			case cmd.CmdDescriptors["PVP_Act"].RouteID:
				for i, msg := range []struct {
					name string
					body any
				}{
					{"GlobalNotify", &cmd.GlobalNotify{Content: strings.Repeat("a", maxPageBytes+100)}},
					{"System_Error", &cmd.System_Error{Code: 500}},
					{"FightRoom_AccessResp", &cmd.FightRoom_AccessResp{Ticket: "battle-secret"}},
				} {
					name, v := msg.name, msg.body
					b, err := cmd.EncodeBONCommand(name, v)
					if err != nil {
						t.Error(err)
						return
					}
					desc := cmd.CmdDescriptors[name]
					route := desc.RouteID
					if name == "FightRoom_AccessResp" {
						route = cmd.CmdDescriptors["FightRoom_Access"].RouteID
					}
					frame, err := packet.PackMessage(route, seq, b)
					if err != nil {
						t.Error(err)
						return
					}
					down := binary.BigEndian.AppendUint64(nil, uint64(i+1))
					down = append(down, frame.Bytes()...)
					frame.Release()
					if i == 0 {
						original <- down
					}
					if write(417, down) != nil {
						return
					}
				}
			}
			if e != nil {
				return
			}
		}
	}))
	defer h.Close()
	endpoint = "ws" + strings.TrimPrefix(h.URL, "http")
	d := startDriver(t, "http://unused", defaultLimits())
	defer d.input.Close()
	send := func(op, args string) {
		d.send(t, fmt.Sprintf(`{"id":%q,"player":"p","op":"player.%s"%s}`, op, op, args))
	}
	ok := func(id string) any {
		r := d.reply(t)
		b, _ := json.Marshal(r)
		if !r.OK || r.ID != id || bytes.Contains(b, []byte("private-")) {
			t.Fatalf("指令 %s 结果错误或泄露凭据: %v", id, r.Error)
		}
		return r.Data
	}
	url := `,"loginURL":"` + h.URL + `"`
	send("servers", url)
	if ok("servers").([]any)[0] != float64(2) {
		t.Fatal("服务器列表")
	}
	send("ticket", url+`,"credential":"alice","serverId":2`)
	ticket := ok("ticket").(map[string]any)
	if ticket["gateId"] != "g" || ticket["accountId"] != float64(10) {
		t.Fatal(ticket)
	}
	send("connect", fmt.Sprintf(`,"observe":true,"args":{"ticketId":%q}`, ticket["ticketId"]))
	send("createRole", `,"args":{"name":"alice"}`)
	send("selectRole", `,"roleId":8`)
	if ok("connect").(map[string]any)["sessionId"] != float64(0) || ok("createRole").(map[string]any)["roleId"] != float64(47) {
		t.Fatal("账号阶段错误")
	}
	if r := d.reply(t); r.Error == nil || r.Error.Code != "account_rejected" {
		t.Fatal(r)
	}
	send("selectRole", `,"roleId":47`)
	if ok("selectRole").(map[string]any)["sessionId"] != float64(77) {
		t.Fatal("选角失败")
	}
	send("pause", "")
	ok("pause")
	send("send", `,"command":"PVP_Act","args":{"roomId":7}`)
	seq := ok("send").(map[string]any)["requestSeq"].(float64)
	var summary map[string]any
	for until := time.Now().Add(time.Second); ; {
		send("observation", "")
		summary = ok("observation").(map[string]any)
		if summary["held"] == float64(3) {
			break
		}
		if time.Now().After(until) {
			t.Fatal(summary)
		}
		time.Sleep(time.Millisecond)
	}
	if summary["ack"] != float64(0) || summary["upAttempts"] != float64(1) || summary["frames"] != nil {
		t.Fatal(summary)
	}
	gen := fmt.Sprintf(`{"generation":%.0f}`, summary["generation"])
	cursor := gen
	var got []byte
	for i := 0; i < 2; i++ {
		send("frames", `,"args":`+cursor)
		page := ok("frames").(map[string]any)
		parts := page["frames"].([]any)
		part := parts[0].(map[string]any)
		b, err := base64.StdEncoding.DecodeString(part["raw"].(string))
		if err != nil || len(b) > maxPageBytes || part["offset"] != float64(len(got)) {
			t.Fatal(err, len(b))
		}
		got = append(got, b...)
		if i == 0 {
			if page["more"] != true {
				t.Fatal("缺少下一页")
			}
			next, _ := json.Marshal(page["next"])
			cursor = string(next)
		} else if page["more"] != false || len(parts) != 3 || parts[2].(map[string]any)["redacted"] != true || parts[2].(map[string]any)["raw"] != nil {
			t.Fatal("战斗票据未隔离或游标错误")
		}
	}
	if !bytes.Equal(got, <-original) {
		t.Fatal("分片重组后原帧变化")
	}
	send("resume", `,"args":`+gen)
	ok("resume")
	for _, name := range []string{"GlobalNotify", "System_Error"} {
		select {
		case e := <-d.events:
			if e.Name != name || e.RequestSeq != int32(seq) {
				t.Fatal(e.Name, e.RequestSeq)
			}
		case <-time.After(time.Second):
			t.Fatal("缺少事件", name)
		}
	}
	send("ack", "")
	if ok("ack").(map[string]any)["ack"] != float64(3) {
		t.Fatal("未推进 Ack")
	}
	send("pause", "")
	ok("pause")
	send("submit", `,"command":"System_Ping","args":{"probeID":9}`)
	for until := time.Now().Add(time.Second); ; {
		send("observation", "")
		o := ok("observation").(map[string]any)
		if o["held"] == float64(1) {
			for k, w := range map[string]int{"createAttempts": 1, "selectAttempts": 2, "readyCount": 1, "accountRejects": 1, "ack": 3, "lastRequestSeq": 2} {
				if o[k] != float64(w) {
					t.Fatal(k, o)
				}
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal(o)
		}
		time.Sleep(time.Millisecond)
	}
	send("resume", `,"args":`+gen)
	results := map[string]any{}
	for range 2 {
		r := d.reply(t)
		if !r.OK {
			t.Fatal(r)
		}
		results[r.ID] = r.Data
	}
	if _, ok := results["resume"]; !ok || results["submit"].(map[string]any)["probeID"] != float64(9) {
		t.Fatal(results)
	}
	// 服务端不响应订阅，后续观测能越过在途请求，取消必须仍能找到原指令。
	send("submit", `,"command":"System_SubscribeNotify","args":{"topic":"pending"}`)
	send("observation", "")
	ok("observation")
	d.send(t, `{"id":"cancel","op":"cancel","target":"submit"}`)
	replies := map[string]result{}
	for range 2 {
		r := d.reply(t)
		replies[r.ID] = r
	}
	if r := replies["submit"]; !replies["cancel"].OK || r.Error == nil || r.Error.Code != "canceled" {
		t.Fatal(replies)
	}
	send("logout", "")
	ok("logout")
	send("release", "")
	ok("release")
	send("connect", fmt.Sprintf(`,"args":{"ticketId":%q}`, ticket["ticketId"]))
	if r := d.reply(t); r.Error == nil || r.Error.Code != "invalid_command" {
		t.Fatal("票据未随句柄释放")
	}
	// 释放后同名玩家可用外部票重新接入，旧游标不可读新代次。
	send("connect", `,"observe":true,"args":{"endpoint":"`+endpoint+`","ticket":"private-ticket"}`)
	ok("connect")
	send("frames", `,"args":`+gen)
	if r := d.reply(t); r.Error == nil || r.Error.Code != "invalid_cursor" {
		t.Fatal("旧游标跨玩家读取", r)
	}
	d.send(t, `{"id":"end","op":"exit"}`)
	ok("end")
	if err := d.wait(t); err != nil {
		t.Fatal(err)
	}
}
