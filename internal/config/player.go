package config

import (
	"flag"
	"fmt"
	"time"

	"github.com/ngnl47/txbot/modules/player"
)

// PlayerFlags 为不同进程入口登记同一组接入参数，不持有运行策略。
func PlayerFlags(f *flag.FlagSet, c *player.Config) {
	f.StringVar(&c.LoginURL, "login", "http://127.0.0.1:9102", "Login HTTP 地址")
	f.StringVar(&c.Credential, "credential", "", "测试账号凭证")
	f.StringVar(&c.RoleName, "role-name", "txbot", "无角色时创建的名称")
	f.Int64Var(&c.ServerID, "server", 1001, "目标逻辑服务器")
	f.DurationVar(&c.Timeout, "timeout", 10*time.Second, "每步请求及网络等待期限")
	f.IntVar(&c.BufferBytes, "buffer-bytes", 1<<20, "与服务端一致的 Due 正文上限")
	f.IntVar(&c.MaxPending, "max-pending", 8, "每会话最大未完成请求数")
}

// ValidatePlayer 校验启动参数，不扩展业务接入校验。
func ValidatePlayer(c player.Config) error {
	if c.Credential == "" {
		return fmt.Errorf("需要 credential")
	}
	return validateConnection(c)
}

// validateConnection 不要求启动账号，供逐条登录的控制入口复用。
func validateConnection(c player.Config) error {
	if c.ServerID <= 0 || c.Timeout <= 0 || c.BufferBytes <= 0 || c.MaxPending <= 0 {
		return fmt.Errorf("需要正 server/timeout/buffer-bytes/max-pending")
	}
	return nil
}
