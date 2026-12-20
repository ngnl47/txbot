// Package transport 为玩家会话适配物理连接，不解释账号或 SID。
package transport

import (
	"context"
	"net"
	"time"

	"github.com/ngnl47/tx/client"
)

// Message 的 Data 在接收回调内借用，离开回调前必须解码或复制。
type Message = client.Message

type Connection interface {
	Send(Message) error
	Close() error
}

type Dialer interface {
	Dial(context.Context, string, Receiver) (Connection, error)
}

type Receiver interface {
	Receive(Message)
	Disconnected(error)
}

type Client struct{ native *client.Client }

// New 创建大厅连接的共享拨号器。包长只应用于本实例。
func New(ctx context.Context, bufferBytes int, timeout time.Duration) (*Client, error) {
	return newClient(ctx, client.Options{Protocol: client.WS, BufferBytes: bufferBytes, Timeout: timeout, HeartbeatInterval: 10 * time.Second})
}

func newClient(ctx context.Context, opts client.Options) (*Client, error) {
	c, err := client.New(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Client{native: c}, nil
}

func (c *Client) Dial(ctx context.Context, address string, r Receiver) (Connection, error) {
	conn, err := c.native.Dial(ctx, address, client.Hooks{
		Receive:    r.Receive,
		Disconnect: func() { r.Disconnected(net.ErrClosed) },
	})
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (c *Client) Close() { c.native.Close() }
