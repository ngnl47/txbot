package control

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

var errOutputFull = errors.New("控制输出超过条数或字节上限")
var errOutputTimeout = errors.New("控制输出写入超时")

// output 只让单一协程写管道；预算包括正在写出的消息，消费回调不等待管道。
type output struct {
	writer       io.WriteCloser
	limits       limits
	queue        chan []byte
	failed, done chan struct{}
	mu           sync.Mutex
	bytes, count int
	closing      bool
	err          error
}

func newOutput(w io.WriteCloser, l limits) *output {
	o := &output{writer: w, limits: l, queue: make(chan []byte, l.outputMessages), failed: make(chan struct{}), done: make(chan struct{})}
	go o.writeLoop()
	return o
}
func (o *output) fail(err error) {
	o.mu.Lock()
	first := o.err == nil
	if first {
		o.err = err
		close(o.failed)
	}
	o.mu.Unlock()
	if first {
		_ = o.writer.Close()
	}
}
func (o *output) put(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		o.fail(err)
		return err
	}
	b = append(b, '\n')
	o.mu.Lock()
	if o.err != nil {
		err = o.err
		o.mu.Unlock()
		return err
	}
	if o.closing {
		o.mu.Unlock()
		return errors.New("控制输出已关闭")
	}
	if o.count >= o.limits.outputMessages || len(b) > o.limits.outputBytes-o.bytes {
		o.mu.Unlock()
		o.fail(errOutputFull)
		return errOutputFull
	}
	o.count++
	o.bytes += len(b)
	o.queue <- b
	o.mu.Unlock()
	return nil
}
func (o *output) writeLoop() {
	defer close(o.done)
	defer o.writer.Close()
	for {
		select {
		case <-o.failed:
			return
		case b, ok := <-o.queue:
			if !ok {
				return
			}
			timer := time.AfterFunc(o.limits.writeTimeout, func() { o.fail(errOutputTimeout) })
			n, err := o.writer.Write(b)
			timer.Stop()
			if err == nil && n != len(b) {
				err = io.ErrShortWrite
			}
			if err != nil {
				o.fail(err)
				return
			}
			o.mu.Lock()
			o.count--
			o.bytes -= len(b)
			o.mu.Unlock()
		}
	}
}

// finish 在所有生产者退出后调用，等待已接纳输出写完或明确失败。
func (o *output) finish() error {
	o.mu.Lock()
	o.closing = true
	close(o.queue)
	o.mu.Unlock()
	<-o.done
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.err
}
