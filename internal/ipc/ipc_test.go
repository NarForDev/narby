package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// socketPath returns a short path; Unix socket paths are limited to ~104 bytes.
func socketPath(t *testing.T) string {
	dir, err := os.MkdirTemp("", "narby")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func serve(t *testing.T, handle Handler) (*Server, string) {
	t.Helper()
	path := socketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer("v-test", handle)
	go server.Serve(listener)
	t.Cleanup(func() { server.Close(time.Second) })
	return server, path
}

func dial(t *testing.T, path string) *Client {
	t.Helper()
	client, err := Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func testHandler(method string, params json.RawMessage) (any, error) {
	switch method {
	case "echo":
		return params, nil
	case "panic":
		panic("boom")
	case "slow":
		time.Sleep(300 * time.Millisecond)
		return "done", nil
	}
	return nil, Errorf("unknown_method", "%s", method)
}

func TestCallRoundTripAndErrorCodes(t *testing.T) {
	_, path := serve(t, testHandler)
	client := dial(t, path)
	if client.ServerVersion != "v-test" {
		t.Fatalf("server version %q", client.ServerVersion)
	}
	var out map[string]int
	if err := client.Call(context.Background(), "echo", map[string]int{"n": 7}, &out); err != nil || out["n"] != 7 {
		t.Fatalf("echo: %v %v", out, err)
	}
	var ipcErr *Error
	if err := client.Call(context.Background(), "nope", nil, nil); !errors.As(err, &ipcErr) || ipcErr.Code != "unknown_method" {
		t.Fatalf("unknown method error: %v", err)
	}
}

func TestPanicIsContainedToOneRequest(t *testing.T) {
	_, path := serve(t, testHandler)
	client := dial(t, path)
	var ipcErr *Error
	if err := client.Call(context.Background(), "panic", nil, nil); !errors.As(err, &ipcErr) || ipcErr.Code != "internal" {
		t.Fatalf("panic not reported as internal: %v", err)
	}
	if err := client.Call(context.Background(), "echo", 1, nil); err != nil {
		t.Fatalf("connection unusable after panic: %v", err)
	}
}

func rawExchange(t *testing.T, path, frame string) (string, bool) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(frame + "\n")); err != nil {
		return "", false
	}
	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		return "", false
	}
	return scanner.Text(), true
}

func TestHandshakeIsEnforced(t *testing.T) {
	_, path := serve(t, testHandler)
	cases := map[string]string{
		`{"id":1,"method":"echo"}`:                        "handshake_required",
		`{"id":1,"method":"hello","params":{"proto":99}}`: "protocol_mismatch",
	}
	for frame, code := range cases {
		reply, ok := rawExchange(t, path, frame)
		if !ok || !strings.Contains(reply, code) {
			t.Errorf("%s: got %q, want %s", frame, reply, code)
		}
	}
}

func TestOversizedFrameClosesOnlyThatConnection(t *testing.T) {
	_, path := serve(t, testHandler)
	if reply, ok := rawExchange(t, path, strings.Repeat("x", 2*MaxFrame)); ok {
		t.Fatalf("oversized frame got a reply: %.80q", reply)
	}
	dial(t, path) // server still accepts and handshakes
}

func TestCloseFinishesInFlightRequest(t *testing.T) {
	server, path := serve(t, testHandler)
	client := dial(t, path)
	result := make(chan error, 1)
	go func() { result <- client.Call(context.Background(), "slow", nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	server.Close(2 * time.Second)
	if err := <-result; err != nil {
		t.Fatalf("in-flight request was cut off: %v", err)
	}
	if _, err := Dial(context.Background(), path); err == nil {
		t.Fatal("closed server accepted a connection")
	}
}

func TestIdleForCountsOnlyTimeWithoutConnections(t *testing.T) {
	server, path := serve(t, testHandler)
	client := dial(t, path)
	if idle := server.IdleFor(time.Now().Add(time.Hour)); idle != 0 {
		t.Fatalf("idle with an open connection: %v", idle)
	}
	client.Close()
	deadline := time.Now().Add(2 * time.Second)
	for server.IdleFor(time.Now().Add(time.Hour)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("closed connection still counted")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTimedOutCallClosesConnectionInsteadOfDesyncing(t *testing.T) {
	_, path := serve(t, testHandler)
	client := dial(t, path)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := client.Call(ctx, "slow", nil, nil); err == nil {
		t.Fatal("slow call did not time out")
	}
	time.Sleep(400 * time.Millisecond) // the late reply has now been sent
	var out int
	if err := client.Call(context.Background(), "echo", 5, &out); err == nil {
		t.Fatalf("call after timeout succeeded on a desynced stream: %d", out)
	}
	if err := dial(t, path).Call(context.Background(), "echo", 5, &out); err != nil || out != 5 {
		t.Fatalf("fresh connection: %d %v", out, err)
	}
}

func TestCancelInterruptsBlockedCall(t *testing.T) {
	_, path := serve(t, testHandler)
	client := dial(t, path)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	started := time.Now()
	err := client.Call(ctx, "slow", nil, nil)
	if !errors.Is(err, context.Canceled) || time.Since(started) > 250*time.Millisecond {
		t.Fatalf("cancel did not interrupt: err=%v after %v", err, time.Since(started))
	}
}

func streamHandler(stopped chan<- error) Handler {
	return func(method string, params json.RawMessage) (any, error) {
		switch method {
		case "count":
			return Stream(func(send func(any) error) error {
				for i := 1; i <= 3; i++ {
					if err := send(i); err != nil {
						return err
					}
				}
				return nil
			}), nil
		case "fail":
			return Stream(func(send func(any) error) error {
				_ = send("partial")
				return Errorf("boom", "failed mid-stream")
			}), nil
		case "forever":
			return Stream(func(send func(any) error) error {
				for {
					if err := send("tick"); err != nil {
						stopped <- err
						return err
					}
					time.Sleep(10 * time.Millisecond)
				}
			}), nil
		}
		return testHandler(method, params)
	}
}

func TestStreamDeliversEventsThenResult(t *testing.T) {
	_, path := serve(t, streamHandler(nil))
	client := dial(t, path)
	var got []string
	err := client.Stream(context.Background(), "count", nil, func(e json.RawMessage) error {
		got = append(got, string(e))
		return nil
	})
	if err != nil || strings.Join(got, ",") != "1,2,3" {
		t.Fatalf("events %v, err %v", got, err)
	}
	if err := client.Call(context.Background(), "echo", "after", nil); err != nil {
		t.Fatalf("connection unusable after a stream: %v", err)
	}
}

func TestStreamErrorAfterEvents(t *testing.T) {
	_, path := serve(t, streamHandler(nil))
	client := dial(t, path)
	var got []string
	err := client.Stream(context.Background(), "fail", nil, func(e json.RawMessage) error {
		got = append(got, string(e))
		return nil
	})
	var ipcErr *Error
	if !errors.As(err, &ipcErr) || ipcErr.Code != "boom" || len(got) != 1 {
		t.Fatalf("events %v, err %v", got, err)
	}
}

func TestCallRejectsAStream(t *testing.T) {
	_, path := serve(t, streamHandler(nil))
	if err := dial(t, path).Call(context.Background(), "count", nil, nil); err == nil || !strings.Contains(err.Error(), "unexpected stream") {
		t.Fatalf("got %v", err)
	}
}

func TestStreamEndsWhenClientLeaves(t *testing.T) {
	stopped := make(chan error, 1)
	_, path := serve(t, streamHandler(stopped))
	client := dial(t, path)
	leave := errors.New("leaving")
	if err := client.Stream(context.Background(), "forever", nil, func(json.RawMessage) error { return leave }); !errors.Is(err, leave) {
		t.Fatalf("got %v", err)
	}
	client.Close()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("server kept streaming to a closed connection")
	}
}
