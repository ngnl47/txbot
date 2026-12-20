package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStdioHelperProcess(t *testing.T) {
	if os.Getenv("TXBOT_STDIO_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"txbot"}, os.Args[i+1:]...)
			break
		}
	}
	main()
	// 模拟持有原 stdout 的依赖在退出时输出，验证文件描述符仍指向 stderr。
	_, _ = io.WriteString(os.Stdout, "stdout-redirection-check\n")
	os.Exit(0)
}
func helper(t *testing.T) (*exec.Cmd, io.WriteCloser, io.ReadCloser, *bytes.Buffer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdioHelperProcess$", "--", "--run-mode", "stdio")
	c.Env = append(os.Environ(), "TXBOT_STDIO_HELPER=1")
	input, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	c.Stderr = log
	if err = c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close()
		output.Close()
		if c.ProcessState == nil {
			c.Process.Kill()
			c.Wait()
		}
	})
	return c, input, output, log
}
func TestStdioExitWithOpenInputAndCleanStdout(t *testing.T) {
	c, input, output, log := helper(t)
	// stdin 保持打开；exit 必须唤醒仍等待下一行的读取协程。
	_, _ = io.WriteString(input, "{\"id\":\"end\",\"op\":\"exit\"}\n")
	raw, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Wait(); err != nil {
		t.Fatal(err, log.String())
	}
	var r struct {
		Type, ID string
		OK       bool
	}
	if err = json.Unmarshal(raw, &r); err != nil || r.Type != "result" || r.ID != "end" || !r.OK {
		t.Fatalf("stdout 混入日志或退出失败：%s %v", raw, err)
	}
	if !strings.Contains(log.String(), "stdout-redirection-check") {
		t.Fatal("依赖输出未重定向至 stderr")
	}
}
func TestStdioSignalBrokenPipeAndSlowReader(t *testing.T) {
	for _, mode := range []string{"signal", "broken", "slow"} {
		t.Run(mode, func(t *testing.T) {
			c, input, output, log := helper(t)
			_, _ = io.WriteString(input, "{\"id\":\"ready\",\"op\":\"player.status\",\"player\":\"missing\"}\n")
			scanner := bufio.NewScanner(output)
			if !scanner.Scan() {
				t.Fatal("未收到控制结果")
			}
			switch mode {
			case "signal":
				if err := c.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			case "broken":
				output.Close()
				_, _ = io.WriteString(input, "{\"id\":\"next\",\"op\":\"player.status\",\"player\":\"missing\"}\n")
			case "slow":
				go func() {
					for range 4096 {
						if _, err := io.WriteString(input, "{\"id\":\"next\",\"op\":\"player.status\",\"player\":\"missing\"}\n"); err != nil {
							return
						}
					}
				}()
			}
			start := time.Now()
			err := c.Wait()
			if err == nil || time.Since(start) > 8*time.Second {
				t.Fatal("未正常报告故障退出", err, log.String())
			}
			if c.ProcessState.Sys().(syscall.WaitStatus).Signaled() {
				t.Fatal("被强杀，未完成自身关闭", log.String())
			}
		})
	}
}
