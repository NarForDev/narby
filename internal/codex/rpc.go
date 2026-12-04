// Package codex talks to `codex app-server`: JSON-RPC messages, one per line,
// over the child process's stdin and stdout. Codex omits the "jsonrpc" member.
package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// maxLine bounds one message. Codex sends whole diffs and command output in
// single messages, so the limit is generous; a longer line ends the connection.
const maxLine = 16 << 20

// Notification is a message from Codex that expects no reply.
type Notification struct {
	Method string
	Params json.RawMessage
}

// Request is a message from Codex that expects a reply, such as an approval.
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// RPCError is an error reply.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("%s (code %d)", e.Message, e.Code) }

// codeMethodNotFound answers requests from Codex that Narby does not handle.
const codeMethodNotFound = -32601

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type outgoing struct {
	ID     any       `json:"id,omitempty"`
	Method string    `json:"method,omitempty"`
	Params any       `json:"params,omitempty"`
	Result any       `json:"result,omitempty"`
	Error  *RPCError `json:"error,omitempty"`
}

// Conn is one JSON-RPC connection. Calls may be made concurrently; writes are
// serialized. A single goroutine reads, so notify and request must not block.
type Conn struct {
	w       io.Writer
	wmu     sync.Mutex
	notify  func(Notification)
	request func(Request) bool

	mu      sync.Mutex
	next    int64
	pending map[int64]chan message
	err     error
	done    chan struct{}
}

// NewConn reads messages from r until it fails or ends, and writes to w.
// notify receives notifications. request receives requests from Codex and
// reports whether it will Reply to them; any it declines, or every request if
// request is nil, is answered with an error at once.
func NewConn(r io.Reader, w io.Writer, notify func(Notification), request func(Request) bool) *Conn {
	c := &Conn{w: w, notify: notify, request: request, pending: map[int64]chan message{}, done: make(chan struct{})}
	go c.read(r)
	return c
}

// Done is closed when the connection has ended; Err then says why.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Call sends a request and decodes its result into out (if not nil).
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	reply := make(chan message, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, c.err)
	}
	c.next++
	id := c.next
	c.pending[id] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.write(outgoing{ID: id, Method: method, Params: params}); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case m := <-reply:
		if m.Error != nil {
			return fmt.Errorf("%s: %w", method, m.Error)
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(m.Result, out); err != nil {
			return fmt.Errorf("%s: unexpected result: %w", method, err)
		}
		return nil
	case <-c.done:
		return fmt.Errorf("%s: %w", method, c.Err())
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

// Reply answers a request from Codex.
func (c *Conn) Reply(id json.RawMessage, result any) error {
	return c.write(outgoing{ID: id, Result: result})
}

// Notify sends a message that expects no reply.
func (c *Conn) Notify(method string, params any) error {
	return c.write(outgoing{Method: method, Params: params})
}

func (c *Conn) write(m outgoing) error {
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(line, '\n'))
	return err
}

func (c *Conn) read(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), maxLine)
	for scanner.Scan() {
		var m message
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			c.fail(fmt.Errorf("malformed message from codex: %w", err))
			return
		}
		switch {
		case m.Method != "" && m.ID != nil:
			// Every request must be answered, or Codex waits on it forever.
			if c.request == nil || !c.request(Request{ID: m.ID, Method: m.Method, Params: m.Params}) {
				_ = c.write(outgoing{ID: m.ID, Error: &RPCError{Code: codeMethodNotFound, Message: "narby does not handle " + m.Method}})
			}
		case m.Method != "":
			if c.notify != nil {
				c.notify(Notification{Method: m.Method, Params: m.Params})
			}
		default:
			c.resolve(m)
		}
	}
	err := scanner.Err()
	switch {
	case errors.Is(err, bufio.ErrTooLong):
		err = fmt.Errorf("codex sent a message longer than %d bytes", maxLine)
	case err == nil:
		err = errors.New("codex app-server closed its output")
	}
	c.fail(err)
}

func (c *Conn) resolve(m message) {
	var id int64
	if json.Unmarshal(m.ID, &id) != nil {
		return // not one of ours
	}
	c.mu.Lock()
	reply, ok := c.pending[id]
	delete(c.pending, id) // a duplicate reply finds nothing and is dropped
	c.mu.Unlock()
	if ok {
		reply <- m // buffered, and delivered at most once
	}
}

func (c *Conn) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
		close(c.done)
	}
}
