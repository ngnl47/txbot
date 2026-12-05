package battle

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ngnl47/tx/protocol/bon"
	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/modules/transport"
)

// 用虚拟时间控制每批期间的封帧量；实时水位经状态通知进入客户端。
func TestWeakNetworkRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		step  int32
		ended bool
	}{
		{"收敛后连续消费广播", 20, false},
		{"差距持平直到恢复超时", 32, false},
		{"差距扩大直到对局结束", 40, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &wire{epoch: time.Now()}
				var observed int32
				s := New(w, Options{Timeout: time.Minute, Consume: func(e Event) error {
					if state, ok := e.Value.(*cmd.FightRoom_State); ok {
						observed = state.Frame
					}
					return nil
				}})
				defer s.Close()
				access := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}
				if _, err := s.Connect(t.Context(), access, false); err != nil {
					t.Fatal(err)
				}
				if err := s.Disconnect(); err != nil {
					t.Fatal(err)
				}
				w.head = 320
				if _, err := s.Connect(t.Context(), access, true); err != nil {
					t.Fatal(err)
				}
				peer := w.links[1]
				notify := func(ended bool) {
					data, err := cmd.EncodeBONCommand("FightRoom_State", &cmd.FightRoom_State{RoomId: 7, Frame: w.head, Ended: ended})
					if err != nil {
						t.Fatal(err)
					}
					peer.r.Receive(transport.Message{Route: cmd.CmdDescriptors["FightRoom_State"].RouteID, Data: data})
				}
				period := time.Duration(tc.step) * 50 * time.Millisecond
				rounds := 12
				if tc.step < 32 {
					rounds = 30
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Duration(rounds+1)*period)
				defer cancel()
				var executed int32
				consume := func() FrameProgress {
					b, err := s.ReadFrames(ctx)
					if err != nil || len(b.Frames) == 0 {
						t.Fatal(b, err)
					}
					for _, f := range b.Frames {
						executed++
						if f.Number != executed {
							t.Fatalf("执行游标 %d，收到 %d", executed, f.Number)
						}
					}
					p, err := s.ConfirmFrames(ctx, b.Generation, executed)
					if err != nil || p.ExecutedFrame != executed {
						t.Fatal(p, err)
					}
					return p
				}
				for round := 1; round <= rounds; round++ {
					time.Sleep(period)
					w.head += tc.step
					notify(false)
					if _, err := s.ReadFrames(ctx); !errors.Is(err, ErrFrameGap) {
						t.Fatalf("缺口未报告: %v", err)
					}
					if _, err := s.Catchup(ctx); err != nil {
						t.Fatal(err)
					}
					p := consume()
					lag := observed - p.ExecutedFrame
					wantLag := max(int32(0), 320+int32(round)*(tc.step-32))
					if observed != w.head || lag != wantLag || p.RecoveryFrame != 320 || p.InputReady != (lag <= maxInputLagFrames) {
						t.Fatalf("第 %d 批: 水位=%d 差距=%d 预期=%d 进度=%+v", round, observed, lag, wantLag, p)
					}
					if lag == 0 {
						before := w.sent
						for range 3 {
							w.head++
							peer.frame(7, w.head)
							if p := consume(); !p.InputReady || p.ExecutedFrame != w.head {
								t.Fatal(p)
							}
						}
						if w.sent != before+3 {
							t.Fatal("连续广播应只产生三次进度确认")
						}
						return
					}
				}
				if tc.step < 32 {
					t.Fatal("未追平实时")
				}
				// 保持一个补帧请求在途，检查整轮恢复期限和房间终态均能解除等待。
				w.silent = true
				before := w.sent
				done := make(chan error, 1)
				go func() { _, err := s.Catchup(ctx); done <- err }()
				synctest.Wait()
				var wantErr error = context.DeadlineExceeded
				if tc.ended {
					notify(true)
					wantErr = ErrDisconnected
				}
				wantRequests := 2
				if tc.ended {
					wantRequests = 1
				}
				if err := <-done; !errors.Is(err, wantErr) || w.sent != before+wantRequests || s.Progress().ExecutedFrame != executed {
					t.Fatalf("恢复退出: err=%v 请求数=%d 进度=%+v", err, w.sent-before, s.Progress())
				}
				if tc.ended && (ctx.Err() != nil || s.Progress().InputReady) {
					t.Fatal("对局结束应立即解除等待并关闭输入")
				}
			})
		})
	}
}

// 从真实消费进度 318 出发，用同一 KCP 代次的广播和带 Seq 的补帧响应构造缺口。
func TestCatchupRechecks319(t *testing.T) {
	for _, mode := range []string{"在途时补齐", "广播补齐", "重取", "结束", "换代", "到期"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &wire{epoch: time.Now(), head: 318}
				s := New(w, Options{Timeout: 100 * time.Millisecond})
				defer s.Close()
				access := cmd.FightRoom_AccessResp{RoomId: 7, Endpoint: "test", Ticket: "t"}
				if _, err := s.Connect(t.Context(), access, false); err != nil {
					t.Fatal(err)
				}
				for s.Progress().ExecutedFrame < 318 {
					if _, err := s.Catchup(t.Context()); err != nil {
						t.Fatal(err)
					}
					b, err := s.ReadFrames(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if _, err = s.ConfirmFrames(t.Context(), b.Generation, b.Frames[len(b.Frames)-1].Number); err != nil {
						t.Fatal(err)
					}
				}
				peer := w.links[0]
				peer.frame(7, 320)
				peer.frame(7, 321)
				requests := make(chan transport.Message, 8)
				w.catchupSend = func(m transport.Message) { requests <- m }
				ctx, cancel := context.WithTimeout(t.Context(), 280*time.Millisecond)
				defer cancel()
				done := make(chan error, 1)
				go func() { _, err := s.Catchup(ctx); done <- err }()
				synctest.Wait()
				if mode == "在途时补齐" {
					peer.frame(7, 319)
				}
				time.Sleep(101 * time.Millisecond)
				synctest.Wait()
				if len(requests) != 1 {
					t.Fatal("退避之前请求数", len(requests))
				}
				first := <-requests
				if mode != "在途时补齐" {
					select {
					case err := <-done:
						t.Fatalf("第一次超时直接退出: %v", err)
					default:
					}
				}
				reply := func(m transport.Message, last int32) {
					var q cmd.PVP_Catchup
					if err := bon.Unmarshal(m.Data, &q); err != nil || q.AfterFrame != 318 {
						t.Fatal(q, err)
					}
					v := cmd.PVP_CatchupResp{RoomId: 7, TimelineID: "room", ThroughFrame: last}
					for n := int32(319); n <= last; n++ {
						v.Frames = append(v.Frames, cmd.PVP_Frame{Number: n})
					}
					body, err := cmd.EncodeBONCommand("PVP_CatchupResp", &v)
					if err != nil {
						t.Fatal(err)
					}
					peer.r.Receive(transport.Message{Route: m.Route, Seq: m.Seq, Data: body})
				}
				switch mode {
				case "在途时补齐", "广播补齐":
					if mode == "广播补齐" {
						peer.frame(7, 319)
					}
					at := time.Now()
					if err := <-done; err != nil || time.Since(at) != 0 || len(requests) != 0 {
						t.Fatal(err, len(requests))
					}
				case "重取":
					time.Sleep(50 * time.Millisecond)
					synctest.Wait()
					if len(requests) != 1 {
						t.Fatal(requests)
					}
					reply(first, 322)
					if s.Progress().ReceivedFrame != 318 {
						t.Fatal("迟到响应推进游标")
					}
					second := <-requests
					if second.Seq == first.Seq {
						t.Fatal("重查复用了原 Seq")
					}
					reply(second, 321)
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				case "结束", "换代":
					if mode == "结束" {
						body, _ := cmd.EncodeBONCommand("FightRoom_State", &cmd.FightRoom_State{RoomId: 7, Ended: true})
						peer.r.Receive(transport.Message{Route: cmd.CmdDescriptors["FightRoom_State"].RouteID, Data: body})
					} else {
						peer.r.Disconnected(ErrDisconnected)
					}
					if err := <-done; !errors.Is(err, ErrDisconnected) || len(requests) != 0 {
						t.Fatal(err, len(requests))
					}
					if mode == "换代" {
						if _, err := s.Connect(ctx, access, true); err != nil {
							t.Fatal(err)
						}
						reply(first, 322)
						if s.Progress().ReceivedFrame != 318 {
							t.Fatal("迟到响应污染新代次")
						}
					}
					return
				case "到期":
					if err := <-done; !errors.Is(err, context.DeadlineExceeded) || ctx.Err() == nil || len(requests) != 1 {
						t.Fatal(err, ctx.Err(), len(requests))
					}
					return
				}
				reply(first, 322)
				b, err := s.ReadFrames(ctx)
				if err != nil || len(b.Frames) != 3 {
					t.Fatal(b, err)
				}
				for i, f := range b.Frames {
					if f.Number != 319+int32(i) {
						t.Fatal(b)
					}
				}
				if _, err = s.ConfirmFrames(ctx, b.Generation, 321); err != nil {
					t.Fatal(err)
				}
				peer.frame(7, 320)
				reply(first, 322)
				peer.frame(7, 322)
				b, err = s.ReadFrames(ctx)
				if err != nil || len(b.Frames) != 1 || b.Frames[0].Number != 322 {
					t.Fatal(b, err)
				}
			})
		})
	}
}
