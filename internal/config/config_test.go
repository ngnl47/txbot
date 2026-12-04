package config

import "testing"

func TestBotRejectsBenchmarkOptions(t *testing.T) {
	for _, args := range [][]string{{"--scenario", "traffic"}, {"--connections", "4"}, {"--duration", "2s"}, {"--ramp-interval", "25ms"}} {
		if _, err := Parse(append([]string{"--credential", "debug:test"}, args...)); err == nil {
			t.Fatalf("普通客户端接受了压测参数 %v", args)
		}
	}
}

func TestStdioModeUsesPerCommandCredentials(t *testing.T) {
	c, err := Parse([]string{"--run-mode", "stdio"})
	if err != nil || c.RunMode != "stdio" {
		t.Fatal(c, err)
	}
	for _, args := range [][]string{{"--run-mode", "invalid"}, {"--run-mode", "stdio", "--credential", "secret"}, {"--run-mode", "stdio", "--scenario", "replay"}, {"--run-mode", "stdio", "--timeout", "0s"}} {
		if _, err := Parse(args); err == nil {
			t.Fatal("应拒绝", args)
		}
	}
}
