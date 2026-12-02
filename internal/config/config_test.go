package config

import "testing"

func TestBotRejectsBenchmarkOptions(t *testing.T) {
	for _, args := range [][]string{{"--scenario", "traffic"}, {"--connections", "4"}, {"--duration", "2s"}, {"--ramp-interval", "25ms"}} {
		if _, err := Parse(append([]string{"--credential", "debug:test"}, args...)); err == nil {
			t.Fatalf("普通客户端接受了压测参数 %v", args)
		}
	}
}
