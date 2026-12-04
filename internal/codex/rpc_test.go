package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// peer is the Codex side of an in-memory connection.
type peer struct {
	in  *bufio.Scanner // what Narby wrote
	out io.WriteCloser // what Narby reads
}

func pipeConn(t *testing.T, notify func(Notification)) (*Conn, *peer) {
	t.Helper()
	toCodex, fromNarby := io.Pipe()
	fromCodex, toNarby := io.Pipe()
	t.Cleanup(func() { toNarby.Close(); toCodex.Close() })
	c := NewConn(fromCodex, fromNarby, notify, nil)
	in := bufio.NewScanner(toCodex)
	in.Buffer(nil, maxLine)
	return c, &peer{in: in, out: toNarby}
}

func (p *peer) read(t *testing.T) message {
	t.Helper()
	if !p.in.Scan() {
		t.Fatalf("no message: %v", p.in.Err())
	}
	var m message
	if err := json.Unmarshal(p.in.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func (p *peer) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.out, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

func TestCallsMatchRepliesInAnyOrderAmongNotifications(t *testing.T) {
	notes := make(chan string, 10)
	c, p := pipeConn(t, func(n Notification) { notes <- n.Method })
	results := make(chan string, 2)
	for _, method := range []string{"first", "second"} {
		go func() {
			var out string
			if err := c.Call(context.Background(), method, nil, &out); err != nil {
				out = err.Error()
			}
			results <- method + "=" + out
		}()
	}
	a, b := p.read(t), p.read(t)
	p.send(t, `{"method":"thread/status/changed","params":{},"emittedAtMs":1}`)
	p.send(t, fmt.Sprintf(`{"id":%s,"result":%q}`, b.ID, b.Method)) // answer the second request first
	p.send(t, fmt.Sprintf(`{"id":%s,"result":%q}`, a.ID, a.Method))
	got := map[string]bool{<-results: true, <-results: true}
	if !got["first=first"] || !got["second=second"] {
		t.Fatalf("results: %v", got)
	}
	if n := <-notes; n != "thread/status/changed" {
		t.Fatalf("notification: %q", n)
	}
}

func TestErrorReplyIsReturned(t *testing.T) {
	c, p := pipeConn(t, nil)
	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "nope", nil, nil) }()
	m := p.read(t)
	p.send(t, fmt.Sprintf(`{"id":%s,"error":{"code":-32600,"message":"unknown variant"}}`, m.ID))
	var rpcErr *RPCError
	if err := <-done; !errors.As(err, &rpcErr) || rpcErr.Code != -32600 {
		t.Fatalf("got %v", err)
	}
}

func TestUnhandledRequestFromCodexIsAnswered(t *testing.T) {
	_, p := pipeConn(t, nil)
	p.send(t, `{"id":"req-7","method":"item/tool/requestUserInput","params":{}}`)
	m := p.read(t)
	if string(m.ID) != `"req-7"` || m.Error == nil || m.Error.Code != codeMethodNotFound {
		t.Fatalf("reply: %+v", m)
	}
}

func TestConnectionEndsOnBadInput(t *testing.T) {
	for name, line := range map[string]string{
		"malformed": "{not json",
		"oversized": `{"method":"x","params":"` + strings.Repeat("a", maxLine) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, p := pipeConn(t, nil)
			go func() { _, _ = io.WriteString(p.out, line+"\n") }()
			select {
			case <-c.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("connection still open")
			}
			if err := c.Call(context.Background(), "after", nil, nil); err == nil {
				t.Fatal("call succeeded on an ended connection")
			}
		})
	}
}

func TestPendingCallFailsWhenCodexExits(t *testing.T) {
	c, p := pipeConn(t, nil)
	done := make(chan error, 1)
	go func() { done <- c.Call(context.Background(), "slow", nil, nil) }()
	p.read(t)
	p.out.Close()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "closed its output") {
		t.Fatalf("got %v", err)
	}
}

func TestCallStopsAtContextEnd(t *testing.T) {
	c, p := pipeConn(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx, "slow", nil, nil) }()
	p.read(t)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
