package bench

import "testing"

func TestTrafficPlanValidation(t *testing.T) {
	for _, args := range [][]string{{"--down-rate", "30"}, {"--connections", "0"}, {"--duration", "1500ms"}, {"--ramp-interval", "-1ms"}} {
		if _, err := Parse(append([]string{"--credential", "debug:test"}, args...)); err == nil {
			t.Fatalf("接受非法计划 %v", args)
		}
	}
	c, err := Parse([]string{"--credential", "debug:test"})
	if err != nil || c.Connections != 4 || c.MaxPending != 8 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestPongOnlyCLI(t *testing.T) {
	c, err := Parse([]string{"--credential", "debug:test", "--down-rate", "20"})
	if err != nil || c.DownRate != 20 {
		t.Fatalf("%+v %v", c, err)
	}
}
