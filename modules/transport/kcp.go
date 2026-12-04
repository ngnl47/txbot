package transport

import (
	"context"
	"github.com/dobyte/due/crypto/rsa/v2"
	"github.com/dobyte/due/network/kcp/v2"
	"github.com/dobyte/due/v2/cluster/client"
	"time"
)

// NewKCP 复用原生安全握手；可信公钥来自配置，不能采信房间凭据中的任意公钥。
// 与 New 共用进程级 Packer，由 Runtime 先配置一次；无明文回退。
func NewKCP(ctx context.Context, publicKey string, timeout time.Duration) *Client {
	return startClient(ctx, client.WithSessionSecurity(rsa.NewSigner(rsa.WithSignerPublicKey(publicKey))), client.WithClient(kcp.NewClient(kcp.WithClientDialTimeout(timeout), kcp.WithClientWriteTimeout(timeout), kcp.WithClientCloseTimeout(timeout), kcp.WithClientHeartbeatInterval(3*time.Second))))
}
