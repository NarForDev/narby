package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const defaultCallTimeout = 5 * time.Second

// Client sends one request at a time over a handshaken connection. After any
// transport failure the connection is closed and every later call fails, since
// the stream may still hold a partial or late reply.
type Client struct {
	mu      sync.Mutex
	conn    net.Conn
	scanner *bufio.Scanner
	nextID  int
	broken  error
	// ServerVersion is the build version the server reported in the handshake.
	ServerVersion string
}

// Dial connects to the socket at path and performs the hello handshake.
// A handshake rejection is returned as *Error.
func Dial(ctx context.Context, path string) (*Client, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64<<10), MaxFrame)
	c := &Client{conn: conn, scanner: scanner}
	var reply hello
	if err := c.Call(ctx, "hello", hello{Proto: ProtocolVersion}, &reply); err != nil {
		conn.Close()
		return nil, err
	}
	c.ServerVersion = reply.Version
	return c, nil
}

// Call sends method with params and decodes the result into out (if non-nil).
// It returns when ctx is cancelled; without a context deadline it times out
// after five seconds.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	return c.call(ctx, method, params, out, nil)
}

// Stream sends method with params and passes each event to onEvent until the
// final response. Without a context deadline it waits indefinitely. An error
// from onEvent ends the stream and closes the connection.
func (c *Client) Stream(ctx context.Context, method string, params any, onEvent func(json.RawMessage) error) error {
	return c.call(ctx, method, params, nil, onEvent)
}

func (c *Client) call(ctx context.Context, method string, params, out any, onEvent func(json.RawMessage) error) error {
	req := Request{Method: method}
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = data
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken != nil {
		return c.broken
	}
	resp, err := c.exchange(ctx, req, onEvent)
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%s: %w", method, ctx.Err())
		}
		c.broken = fmt.Errorf("connection closed after failed %s: %w", method, err)
		c.conn.Close()
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(resp.Result, out)
}

func (c *Client) exchange(ctx context.Context, req Request, onEvent func(json.RawMessage) error) (Response, error) {
	deadline, ok := ctx.Deadline()
	if !ok && onEvent == nil {
		deadline = time.Now().Add(defaultCallTimeout)
	}
	c.conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.conn.SetDeadline(time.Now()) }) // unblock I/O on cancel
	defer stop()
	c.nextID++
	req.ID = c.nextID
	data, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	if _, err := c.conn.Write(append(data, '\n')); err != nil {
		return Response{}, fmt.Errorf("send %s: %w", req.Method, err)
	}
	for {
		if !c.scanner.Scan() {
			err := c.scanner.Err()
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return Response{}, fmt.Errorf("receive %s: %w", req.Method, err)
		}
		var resp Response
		if err := json.Unmarshal(c.scanner.Bytes(), &resp); err != nil {
			return Response{}, fmt.Errorf("decode %s response: %w", req.Method, err)
		}
		if resp.ID != req.ID {
			return Response{}, errors.New("response does not match request")
		}
		if resp.Event == nil {
			return resp, nil
		}
		if onEvent == nil {
			return Response{}, fmt.Errorf("%s: unexpected stream", req.Method)
		}
		if err := onEvent(resp.Event); err != nil {
			return Response{}, err
		}
	}
}

func (c *Client) Close() error { return c.conn.Close() }
