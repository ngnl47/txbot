package control

import (
	"errors"
	"io"
	"testing"
	"time"
)

func TestOutputCountsAndBytesIncludeBlockedWrite(t *testing.T) {
	for _, byBytes := range []bool{false, true} {
		t.Run(map[bool]string{false: "条数", true: "字节"}[byBytes], func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			l := defaultLimits()
			l.outputMessages = 1
			l.outputBytes = 10000
			l.writeTimeout = time.Second
			if byBytes {
				l.outputMessages = 10
				l.outputBytes = 2
			}
			o := newOutput(writer, l)
			err := o.put(struct{}{})
			if byBytes && !errors.Is(err, errOutputFull) {
				t.Fatal("单条字节超限未拒绝", err)
			}
			if !byBytes && err != nil {
				t.Fatal(err)
			}
			if !byBytes {
				if err := o.put(struct{}{}); !errors.Is(err, errOutputFull) {
					t.Fatal(err)
				}
			}
			if err := o.finish(); !errors.Is(err, errOutputFull) {
				t.Fatal("输出满未按容量错误结束", err)
			}
		})
	}
}
func TestOutputSlowAndBrokenPipeStops(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(map[bool]string{false: "慢读", true: "断管"}[broken], func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			if broken {
				reader.Close()
			}
			l := defaultLimits()
			l.writeTimeout = 20 * time.Millisecond
			o := newOutput(writer, l)
			if err := o.put(struct{}{}); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if err := o.finish(); err == nil {
				t.Fatal("失败未返回")
			}
			if time.Since(start) > time.Second {
				t.Fatal("输出未在关闭后退出")
			}
		})
	}
}
