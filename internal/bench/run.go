// Package bench 装配压测专属计划、场景和统计；不注册后端集群节点。
package bench

import (
	"context"
	"net/http"
	"time"

	"github.com/ngnl47/txbot/internal/bench/report"
	"github.com/ngnl47/txbot/modules/transport"
)

// Run 运行一次有限计划；调用方负责进程信号和结果输出。
func Run(ctx context.Context, c Config) (result report.Result, err error) {
	start := time.Now()
	if c.Manifest != nil {
		c.start = start.Add(c.Manifest.Start.Sub(start))
	}
	result.Status = "failed"
	defer func() {
		result.Duration = time.Since(start)
		if err != nil {
			result.Error = err.Error()
		} else {
			result.Status = "passed"
		}
	}()
	h := &http.Client{Timeout: c.Timeout}
	defer h.CloseIdleConnections()
	network, err := transport.New(ctx, c.BufferBytes, c.Timeout)
	if err != nil {
		return result, err
	}
	defer network.Close()
	result.Traffic, err = runTraffic(ctx, h, network, c)
	return result, err
}
