package runfile

import (
	"errors"
	"fmt"

	"github.com/ngnl47/txbot/internal/bench/report"
)

// ShardResult 由分片生产者记录实际构建和计划身份；旧单进程结果不能冒充该契约。
type ShardResult struct {
	Error                 string `json:",omitempty"`
	Version               int
	RunID, ManifestSHA256 string
	Shard                 Shard
	Build                 Build
	ExitCode              *int
	Status                string
	Traffic               report.TrafficResult
}
type Summary struct {
	NetworkStarted, ExpectedDown, CapacityWaits                                int64
	SupplyRate                                                                 float64
	LoadSatisfied                                                              bool
	Gates                                                                      map[string]int
	Attempted, SendAccepted                                                    int64
	NotSent                                                                    map[report.NotSentReason]int64
	Terminal                                                                   map[report.Outcome]int64
	Version                                                                    int
	RunID                                                                      string
	PlannedUp, PlannedDown, CompletedUp, CompletedDown, UnknownUp, UnknownDown int64
	InWindow, InCleanup, DownInWindow, DownInCleanup                           int64
	UpCompletion, DownCompletion                                               float64
	ClientPassed                                                               bool
	Latency                                                                    report.LatencyResult
	Shards                                                                     []ShardSummary
	Problems                                                                   []string
	// 服务端零丢弃和裁剪证明仍需独立取证，本工具不声称整体验收通过。
	Scope string
}
type ShardSummary struct {
	ID, Status    string
	Success, Down int64
	Response      report.LatencySummary
}

func Summarize(m Manifest, rs []ShardResult) (Summary, error) {
	out := Summary{Version: 2, RunID: m.RunID, Scope: "client-only", Gates: make(map[string]int), NotSent: make(map[report.NotSentReason]int64), Terminal: make(map[report.Outcome]int64)}
	digest, err := m.Digest()
	if err != nil {
		return out, err
	}
	out.PlannedUp = m.Sessions * 20 * m.Seconds
	out.PlannedDown = m.Sessions * m.DownRate * m.Seconds
	groups := map[string][]ShardResult{}
	expected := map[string]bool{}
	for _, s := range m.Shards {
		expected[s.ID] = true
	}
	for _, r := range rs {
		groups[r.Shard.ID] = append(groups[r.Shard.ID], r)
		if !expected[r.Shard.ID] {
			out.Problems = append(out.Problems, "未知分片："+r.Shard.ID)
		}
	}
	var hist []report.LatencyResult
	for _, s := range m.Shards {
		group := groups[s.ID]
		var issue error
		var latency report.LatencyResult
		if len(group) != 1 {
			issue = fmt.Errorf("缺失或重复分片")
		} else {
			latency, issue = validateResult(m, digest, s, group[0])
		}
		if issue != nil {
			out.UnknownUp += s.Count * 20 * m.Seconds
			out.UnknownDown += s.Count * m.DownRate * m.Seconds
			out.Problems = append(out.Problems, s.ID+": "+issue.Error())
			out.Shards = append(out.Shards, ShardSummary{ID: s.ID, Status: "unknown"})
			continue
		}
		r := group[0]
		v := r.Traffic
		up := v.Load.Terminal[report.Success]
		down := v.Responses + v.Notifications
		out.NetworkStarted += v.Load.NetworkStarted
		out.ExpectedDown += v.Load.ExpectedDown
		out.CapacityWaits += v.Load.CapacityWaits
		out.Attempted += v.Load.Attempted
		out.SendAccepted += v.Load.SendAccepted
		for endpoint, count := range v.Gates {
			out.Gates[endpoint] += count
		}
		for k, n := range v.Load.NotSent {
			out.NotSent[k] += n
		}
		for k, n := range v.Load.Terminal {
			out.Terminal[k] += n
		}
		out.CompletedUp += up
		out.CompletedDown += down
		out.InWindow += v.Load.InWindow
		out.InCleanup += v.Load.InCleanup
		out.DownInWindow += v.DownInWindow
		out.DownInCleanup += v.DownInCleanup
		hist = append(hist, latency)
		passed := r.Status == "passed" && *r.ExitCode == 0 && v.Ready == int(s.Count) && report.Ratio(up, v.Load.NetworkStarted) >= .9999 && report.Ratio(down, v.Load.ExpectedDown) >= .9999 && latency.Response.Count > 0 && latency.Response.P99US < 60000 && latency.Invalid == 0 && v.Invalid == 0 && v.BeyondDeadline == 0 && v.Load.DuplicateCompletion == 0 && v.Load.LateCompletion == 0

		for reason, n := range v.Load.NotSent {
			if reason != report.Missed && n > 0 {
				passed = false
			}
		}
		status := "passed"
		if !passed {
			status = "failed"
			out.Problems = append(out.Problems, s.ID+": 未达客户端阈值或异常退出")
		}
		out.Shards = append(out.Shards, ShardSummary{ID: s.ID, Status: status, Success: up, Down: down, Response: latency.Response})
	}
	out.Latency, err = report.MergeLatencies(hist)
	if err != nil {
		return out, err
	}
	out.SupplyRate = report.Ratio(out.NetworkStarted, out.PlannedUp)
	out.LoadSatisfied = out.UnknownUp == 0 && out.NetworkStarted == out.PlannedUp
	out.UpCompletion = report.Ratio(out.CompletedUp, out.NetworkStarted)
	out.DownCompletion = report.Ratio(out.CompletedDown, out.ExpectedDown)
	out.ClientPassed = len(out.Problems) == 0 && out.UpCompletion >= .9999 && out.DownCompletion >= .9999 && out.Latency.Response.P99US < 60000
	if len(out.Problems) > 0 {
		return out, errors.New("分片证据不完整或未通过验收")
	}
	return out, nil
}
func validateResult(m Manifest, digest string, s Shard, r ShardResult) (report.LatencyResult, error) {
	fail := func(reason string) (report.LatencyResult, error) { return report.LatencyResult{}, errors.New(reason) }
	if r.Version != 2 || r.RunID != m.RunID || r.ManifestSHA256 != digest || r.Shard != s || r.Build != m.Build || r.ExitCode == nil || (r.Status != "passed" && r.Status != "failed") {
		return fail("身份、构建、范围或退出状态不匹配")
	}
	if r.Status == "passed" && r.Error != "" {
		return fail("分片成功状态与错误记录矛盾")
	}
	v := r.Traffic
	l := v.Load
	up := s.Count * 20 * m.Seconds
	down := s.Count * m.DownRate * m.Seconds
	if v.PlannedUp != up || v.PlannedDown != down || l.RunID != m.RunID || l.First != s.First || l.Sessions != s.Count || l.PerSession != 20*m.Seconds || l.Planned != up || !l.Finalized || l.Pending != 0 {
		return fail("计划或结算状态不匹配")
	}
	sum := func(values []int64, limit int64) (int64, bool) {
		var n int64
		for _, v := range values {
			if v < 0 || v > limit-n {
				return 0, false
			}
			n += v
		}
		return n, true
	}
	var missing, terminal []int64
	for k, n := range l.NotSent {
		switch k {
		case report.Missed, report.PendingFull, report.Unavailable, report.AdmissionError, report.Aborted:
		default:
			return fail("未知未发原因")
		}
		missing = append(missing, n)
	}
	for k, n := range l.Terminal {
		switch k {
		case report.Success, report.SendFailed, report.SendUnknown, report.BusinessError, report.Timeout, report.Canceled:
		default:
			return fail("未知终态")
		}
		terminal = append(terminal, n)
	}
	ns, ok := sum(missing, up)
	if !ok {
		return fail("无效未发计数")
	}
	done, ok := sum(terminal, up)
	if !ok || done != l.Attempted || ns != up-done || l.SendAccepted < 0 || l.SendAccepted > done {
		return fail("上行账本不闭合")
	}
	sent := l.NetworkStarted
	if sent < l.SendAccepted || sent > l.Attempted || sent < l.Terminal[report.Success] || l.CapacityWaits < 0 {
		return fail("实际发送分母不合法")
	}
	minDown, maxDown := sent, sent
	if m.DownRate == 50 {
		// 计划中奇偶 ProbeID 各半。每次至少两条下行，奇数多一条，欠发时只校验可能范围。
		half := up / 2
		minDown = 2*sent + max(0, sent-half)
		maxDown = 2*sent + min(sent, half)
	}
	if l.ExpectedDown < minDown || l.ExpectedDown > maxDown {
		return fail("已发探针的预期下行数不合法")
	}
	n, ok := sum([]int64{l.InWindow, l.InCleanup}, up)
	if !ok || n != l.Terminal[report.Success] {
		return fail("上行阶段不闭合")
	}
	n, ok = sum([]int64{v.Responses, v.Notifications}, l.ExpectedDown)
	if !ok || v.Responses > sent || v.Notifications > l.ExpectedDown-sent || v.Responses < l.Terminal[report.Success] {
		return fail("无效下行计数")
	}
	phase, ok := sum([]int64{v.DownInWindow, v.DownInCleanup}, down)
	// 完成前已消费该探针的全部 Notify 和 Pong。按窗口内优先完成短探针计算下限。
	minInWindow := l.InWindow
	if m.DownRate == 50 {
		odd := l.ExpectedDown - 2*sent
		even := sent - odd
		minInWindow = 2*l.InWindow + max(0, l.InWindow-even)
	}
	if !ok || phase != n || v.DownInWindow < minInWindow {
		return fail("下行阶段不闭合")
	}
	if v.Ready < 0 || int64(v.Ready) > s.Count || v.Invalid < 0 || v.BeyondDeadline < 0 || l.DuplicateCompletion < 0 || l.LateCompletion < 0 {
		return fail("无效状态计数")
	}
	remaining := v.Ready
	for endpoint, count := range v.Gates {
		if endpoint == "" || count <= 0 || count > remaining {
			return fail("无效 Gate 接入计数")
		}
		remaining -= count
	}
	if remaining != 0 {
		return fail("Gate 接入分布与就绪数不符")
	}
	h, err := report.MergeLatencies([]report.LatencyResult{v.Latency})
	if err != nil {
		return fail(err.Error())
	}
	if h.Response.Count != l.Terminal[report.Success] || h.PlannedResponse.Count != h.Response.Count || h.Send.Count != h.Schedule.Count || h.Send.Count != l.NetworkStarted {
		return fail("直方图样本数与账本不符")
	}
	return h, nil
}
