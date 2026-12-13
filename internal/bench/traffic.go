package bench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/ngnl47/txbot/gen/cmd"
	"github.com/ngnl47/txbot/internal/bench/load"
	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/player"
	"github.com/ngnl47/txbot/modules/session"
	"github.com/ngnl47/txbot/modules/transport"
	"github.com/ngnl47/txbot/scenarios/traffic"
)

// runTraffic 复用正式接入和 session，仅编排有限窗口，允许延后首次发送，不重投已发请求。
func runTraffic(ctx context.Context, httpClient *http.Client, network *transport.Client, c Config) (out *report.TrafficResult, err error) {
	out = &report.TrafficResult{PlannedUp: int64(c.Connections) * 20 * int64(c.Duration/time.Second), Gates: make(map[string]int)}
	out.PlannedDown = int64(c.Connections) * c.DownRate * int64(c.Duration/time.Second)
	firstID, total := int64(0), int64(c.Connections)
	if c.Manifest != nil {
		firstID = c.Shard.First
		total = c.Manifest.Sessions
	}
	// 失败发生在 Ready 前也保留计划；未发请求明确清算为中止。
	defer func() {
		if out.Load.RunID == "" {
			start := c.start
			if start.IsZero() {
				start = time.Now()
			}
			id := start.Format(time.RFC3339Nano)
			if c.Manifest != nil {
				id = c.Manifest.RunID
			}
			l, e := report.NewLoadLedger(id, firstID, int64(c.Connections), 20*int64(c.Duration/time.Second), start, start.Add(c.Duration))
			if e != nil {
				err = errors.Join(err, e)
				return
			}
			l.Finalize(time.Now())
			out.Load = l.Snapshot()
			out.Latency = report.NewLatencies(1).Snapshot()
		}
	}()
	prepareCtx := ctx
	if c.Manifest != nil {
		var cancel context.CancelFunc
		prepareCtx, cancel = context.WithDeadline(ctx, c.start)
		defer cancel()
	}
	sessions := make([]*player.Client, 0, c.Connections)
	observers := make([]*traffic.Observer, 0, c.Connections)
	defer func() {
		for _, s := range sessions {
			err = errors.Join(err, s.Close())
		}
	}()
	for i := 0; i < c.Connections; i++ {
		if i > 0 {
			t := time.NewTimer(c.RampInterval)
			select {
			case <-prepareCtx.Done():
				t.Stop()
				return out, prepareCtx.Err()
			case <-t.C:
			}
		}
		o := traffic.NewObserver(int32(20*int64(c.Duration/time.Second)), c.DownRate)
		s, _, e := player.Login(prepareCtx, httpClient, player.Networks{Lobby: network}, c.Config, player.LoginOptions{Credential: fmt.Sprintf("%s-%d", c.Credential, firstID+int64(i)), Consume: o.Consume})
		if s != nil {
			sessions = append(sessions, s)
		}
		if e != nil {
			return out, fmt.Errorf("接入 %d: %w", i, e)
		}
		out.Ready++
		out.Gates[s.GateURL()]++
		observers = append(observers, o)
		// 两个正 ProbeID 检查本轮下行契约，不计入正式分母。
		for id := int32(1); id <= 2; id++ {
			if _, e = s.Call(prepareCtx, "System_Ping", &cmd.System_Ping{ProbeID: id}); e != nil {
				return out, fmt.Errorf("预热 %d: %w", i, e)
			}
		}
	}
	start := time.Now().Add(100 * time.Millisecond)
	if c.Manifest != nil {
		if e := waitRelease(ctx, c); e != nil {
			return out, e
		}
		start = c.start
	}
	end := start.Add(c.Duration)
	deadline := end.Add(10 * time.Second)
	plan, e := load.NewPlan(start, total, 20, c.Duration)
	if e != nil {
		return out, e
	}
	runID := start.Format(time.RFC3339Nano)
	if c.Manifest != nil {
		runID = c.Manifest.RunID
	}
	ledger, e := report.NewLoadLedger(runID, firstID, int64(c.Connections), plan.PerSession, start, end)
	if e != nil {
		return out, e
	}
	latencies := report.NewLatencies(runtime.GOMAXPROCS(0))
	var mu sync.Mutex
	var first error
	record := func(e error) {
		if e != nil {
			mu.Lock()
			if first == nil {
				first = e
			}
			mu.Unlock()
		}
	}
	runCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	dispatchers := make([]*load.Dispatcher, len(sessions))
	for i, s := range sessions {
		observers[i].Start(start, end, deadline)
		dispatchers[i] = &load.Dispatcher{Session: s, Ledger: ledger, ReportError: record, ExpectedDown: func(slot load.Slot) int64 { return traffic.ExpectedDown(int32(slot.Ordinal+3), c.DownRate) }, Observe: func(slot load.Slot, u session.Update) {
			if u.Phase == session.SendReturned {
				latencies.Record(slot.Session, report.Schedule, u.Started.Sub(slot.At))
				latencies.Record(slot.Session, report.Send, u.At.Sub(u.Started))
			}
			if u.Phase == session.Completed && u.Err == nil {
				pong, ok := u.Value.(*cmd.System_Pong)
				if !ok || pong.ProbeID != int32(slot.Ordinal+3) {
					record(fmt.Errorf("响应与计划 ProbeID 不符"))
				}
				latencies.Record(slot.Session, report.Response, u.At.Sub(u.Started))
				latencies.Record(slot.Session, report.PlannedResponse, u.At.Sub(slot.At))
			}
		}}
	}
	record(load.RunRange(runCtx, plan, firstID, int64(c.Connections), ledger, func(slot load.Slot) error {
		return dispatchers[slot.Session-firstID].Submit(runCtx, slot, "System_Ping", &cmd.System_Ping{ProbeID: int32(slot.Ordinal + 3)})
	}))
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for ledger.Snapshot().Pending > 0 {
		select {
		case <-runCtx.Done():
			goto settled
		case <-ticker.C:
		}
	}
settled:
	cancel()
	if c.EvidenceBarrier {
		// 完成回调之后读取累计 Ack；FlushAck 与接收侧更新共享会话锁。
		ackSubmitted := true
		for _, s := range sessions {
			if e := s.FlushAck(); e != nil {
				ackSubmitted = false
				record(e)
			}
		}
		snapshot := ledger.Snapshot()
		proof := Evidence{AckSubmitted: ackSubmitted, Invalid: snapshot.DuplicateCompletion + snapshot.LateCompletion, Sent: snapshot.NetworkStarted, Completed: snapshot.Terminal[report.Success], ExpectedDown: snapshot.ExpectedDown, Pending: snapshot.Pending}
		// 仅在结算时按签票端点归并，收包回调不维护额外计数。
		proof.ReceivedByGate = make(map[string]int64, len(out.Gates))
		for i, o := range observers {
			v := o.Snapshot()
			proof.ReceivedDown += v.Notifications + v.Responses
			proof.ReceivedByGate[sessions[i].GateURL()] += v.Notifications + v.Responses
			proof.Invalid += v.Invalid + v.BeyondDeadline
		}
		if e := waitEvidence(ctx, c, proof); e != nil {
			record(e)
		} else {
			online := 0
			for _, s := range sessions {
				if s.RoleReady() {
					online++
				}
			}
			out.OnlineAtPermit = &online
			if online != len(sessions) {
				record(fmt.Errorf("取得关闭许可时角色接入仅剩 %d/%d", online, len(sessions)))
			}
		}
	}
	// Close 等待当前回调退出，之后再结算；不把超期收尾变成成功补发。
	closeStart := time.Now()
	var closing sync.WaitGroup
	for _, s := range sessions {
		closing.Add(1)
		go func(s *player.Client) { defer closing.Done(); record(s.Close()) }(s)
	}
	closing.Wait()
	out.CloseDuration = time.Since(closeStart)
	ledger.Finalize(time.Now())
	out.Load = ledger.Snapshot()
	out.Latency = latencies.Snapshot()
	for _, o := range observers {
		v := o.Snapshot()
		out.Notifications += v.Notifications
		out.Responses += v.Responses
		out.DownInWindow += v.InWindow
		out.DownInCleanup += v.InCleanup
		out.Invalid += v.Invalid
		out.BeyondDeadline += v.BeyondDeadline
	}
	out.SupplyRate = report.Ratio(out.Load.NetworkStarted, out.PlannedUp)
	out.LoadSatisfied = out.Load.NetworkStarted == out.PlannedUp
	out.UpCompletion = report.Ratio(out.Load.Terminal[report.Success], out.Load.NetworkStarted)
	out.DownCompletion = report.Ratio(out.Responses+out.Notifications, out.Load.ExpectedDown)
	mu.Lock()
	err = first
	mu.Unlock()
	if out.UpCompletion < 0.9999 || out.DownCompletion < 0.9999 || out.Latency.Response.P99US >= 60000 || out.Invalid != 0 || out.BeyondDeadline != 0 || out.Latency.Invalid != 0 {
		err = errors.Join(err, fmt.Errorf("已发请求未达到完成率、校验或 P99 阈值"))
	}

	return out, err
}
