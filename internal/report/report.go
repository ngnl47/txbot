// Package report 保存有限流程结果；不在收包路径打印或写盘。
package report

import "time"

type Result struct {
	Status   string        `json:"status"`
	Steps    []string      `json:"steps"`
	Duration time.Duration `json:"durationNs"`
	Error    string        `json:"error,omitempty"`
}
