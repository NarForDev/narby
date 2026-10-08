// Package ipc is the local client/supervisor transport: newline-delimited JSON
// requests and responses over a Unix-domain socket. Every connection starts
// with a "hello" handshake that checks the protocol version. A request may be
// answered by a stream: event frames carrying its id, then the final response.
package ipc

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	ProtocolVersion = 1
	// MaxFrame bounds one message; larger frames close the connection.
	MaxFrame     = 1 << 20
	writeTimeout = 5 * time.Second
)

type Request struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is a final reply, or, when Event is set, one event of a stream
// that a final reply will end.
type Response struct {
	ID     int             `json:"id"`
	Event  json.RawMessage `json:"event,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Stream is a handler result that sends events until it returns. Its error,
// if any, becomes the final response. send fails once the client is gone.
type Stream func(send func(event any) error) error

// Error is a failure reported by the other side of the connection.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

type hello struct {
	Proto   int    `json:"proto"`
	Version string `json:"version,omitempty"` // build version of the sender
}
