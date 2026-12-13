// Package report 保存压测计数和延迟，不进入普通客户端依赖链。
package report

import (
	base "github.com/ngnl47/txbot/internal/report"
	"time"
)

type Result struct {
	base.Result
	Traffic *TrafficResult `json:"traffic,omitempty"`
}

// TrafficResult 分别报告计划供给与已发请求完成情况。
type TrafficResult struct {
	CloseDuration                                                                  time.Duration `json:"closeDurationNs"`
	PlannedUp, PlannedDown                                                         int64
	Ready                                                                          int
	Gates                                                                          map[string]int
	OnlineAtPermit                                                                 *int `json:",omitempty"` // 仅托管分片收到关闭许可后读取。
	Load                                                                           LoadResult
	Latency                                                                        LatencyResult
	Notifications, Responses, DownInWindow, DownInCleanup, Invalid, BeyondDeadline int64
	SupplyRate                                                                     float64
	LoadSatisfied                                                                  bool
	UpCompletion, DownCompletion                                                   float64
}

// Ratio 空分母不代表成功。
func Ratio(n, d int64) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}
