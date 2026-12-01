// Package sigclient 是信令 WebSocket 客户端，被控端和测试工具共用。
package sigclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"zhichi/internal/proto"
)

type Client struct {
	conn   *websocket.Conn
	wmu    sync.Mutex
	In     chan proto.Msg
	closed chan struct{}
	once   sync.Once
}

// Dial 连接信令服务器并完成 hello，返回时已收到 welcome。
func Dial(ctx context.Context, url string, hello proto.Msg) (*Client, error) {
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, resp, err := d.DialContext(ctx, url, nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("%w（HTTP %d）", err, resp.StatusCode)
		}
		return nil, err
	}
	c := &Client{conn: conn, In: make(chan proto.Msg, 64), closed: make(chan struct{})}
	hello.T, hello.Ver = proto.THello, proto.Version
	if err := c.Send(hello); err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var w proto.Msg
	if err := conn.ReadJSON(&w); err != nil {
		conn.Close()
		return nil, err
	}
	if w.T == proto.TError {
		conn.Close()
		return nil, errors.New(w.Err)
	}
	if w.T != proto.TWelcome {
		conn.Close()
		return nil, fmt.Errorf("意外的回应 %q", w.T)
	}
	conn.SetReadDeadline(time.Time{})
	conn.SetPingHandler(func(data string) error {
		c.wmu.Lock()
		defer c.wmu.Unlock()
		return conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(5*time.Second))
	})
	go c.readLoop()
	return c, nil
}

func (c *Client) readLoop() {
	defer c.Close()
	for {
		// 服务器每 25 秒 ping 一次，90 秒没动静就认为断了
		c.conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var m proto.Msg
		if json.Unmarshal(data, &m) == nil {
			select {
			case c.In <- m:
			case <-c.closed:
				return
			}
		}
	}
}

func (c *Client) Send(m proto.Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, b)
}

// Done 在连接断开后关闭。
func (c *Client) Done() <-chan struct{} { return c.closed }

func (c *Client) Close() {
	c.once.Do(func() {
		close(c.closed)
		c.conn.Close()
	})
}
