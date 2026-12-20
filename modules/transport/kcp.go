package transport

import (
	"context"
	"time"

	"github.com/ngnl47/tx/client"
)

// NewKCP 只接受配置提供的受信任公钥，安全握手失败时不降级到明文。
func NewKCP(ctx context.Context, publicKey string, bufferBytes int, timeout time.Duration) (*Client, error) {
	return newClient(ctx, client.Options{Protocol: client.KCP, PublicKey: publicKey, BufferBytes: bufferBytes, Timeout: timeout, HeartbeatInterval: 3 * time.Second})
}
