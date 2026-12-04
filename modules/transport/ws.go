// Package transport 复用 Due Client 管理物理连接，不解释账号或 SID。
package transport

import (
	"context"
	"errors"
	"time"

	"github.com/dobyte/due/network/ws/v2"
	"github.com/dobyte/due/v2/cluster"
	"github.com/dobyte/due/v2/cluster/client"
	"github.com/dobyte/due/v2/core/buffer"
	"github.com/dobyte/due/v2/encoding/json"
	dueerrors "github.com/dobyte/due/v2/errors"
	"github.com/dobyte/due/v2/packet"
)

// Message 的 Data 在接收回调内借用；离开回调前必须解码或复制。
type Message struct {
	Route, Seq int32
	Data       []byte
}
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
type conn struct{ native *client.Conn }

const receiverKey = "txbot.receiver"

// New 在进程装配阶段调用一次；Due Packer 是进程级配置，运行期间不重配。
func New(ctx context.Context, bufferBytes int, timeout time.Duration) *Client {
	packet.SetPacker(packet.NewPacker(packet.WithRouteBytes(4), packet.WithSeqBytes(4), packet.WithBufferBytes(bufferBytes)))
	return startClient(ctx, client.WithClient(ws.NewClient(ws.WithClientDialTimeout(timeout), ws.WithClientWriteTimeout(timeout), ws.WithClientCloseTimeout(timeout))))
}

// startClient 统一原生消息回调和关闭事件，传输不解释大厅或战斗协议。
func startClient(ctx context.Context, opts ...client.Option) *Client {
	native := client.NewClient(append([]client.Option{client.WithContext(ctx), client.WithCodec(json.DefaultCodec)}, opts...)...)
	native.Proxy().SetDefaultRouteHandler(func(c *client.Context) {
		r, ok := c.Conn().GetAttr(receiverKey).Value().(Receiver)
		if !ok {
			return
		}
		r.Receive(Message{Route: c.Route(), Seq: c.Seq(), Data: c.Data().(buffer.Buffer).Bytes()})
	})
	native.Proxy().AddEventListener(cluster.Disconnect, func(c *client.Conn) {
		if r, ok := c.GetAttr(receiverKey).Value().(Receiver); ok {
			r.Disconnected(errors.New("physical connection closed"))
		}
	})
	native.Init()
	native.Start()
	return &Client{native: native}
}

// Dial 使用 Due 原生拨号期限；返回前若调用已取消，立即关闭新连接。
func (c *Client) Dial(ctx context.Context, address string, r Receiver) (Connection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n, err := c.native.Proxy().Dial(client.WithDialAddr(address), client.WithConnAttr(receiverKey, r))
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		_ = n.Close()
		return nil, err
	}
	return &conn{native: n}, nil
}
func (c *Client) Close() { c.native.Close(); c.native.Destroy() }
func (c *conn) Send(m Message) error {
	return c.native.Push(&cluster.Message{Route: m.Route, Seq: m.Seq, Data: m.Data})
}
func (c *conn) Close() error {
	err := c.native.Close()
	// 对端先断链时 Due 返回 NotOpened，主动关闭已完成时也视为成功。
	if errors.Is(err, dueerrors.ErrConnectionClosed) || errors.Is(err, dueerrors.ErrConnectionNotOpened) {
		return nil
	}
	return err
}
