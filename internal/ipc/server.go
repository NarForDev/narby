package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"log"
	"net"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

var errClientGone = errors.New("client disconnected")

// Handler answers one request. Returning an *Error sends its code; any other
// error is reported as "internal".
type Handler func(method string, params json.RawMessage) (any, error)

type Server struct {
	version    string
	handle     Handler
	mu         sync.Mutex
	listener   net.Listener
	closed     bool
	conns      map[net.Conn]struct{}
	wg         sync.WaitGroup
	lastActive atomic.Int64
}

// NewServer answers requests with handle; version is reported in the handshake.
func NewServer(version string, handle Handler) *Server {
	s := &Server{version: version, handle: handle, conns: map[net.Conn]struct{}{}}
	s.lastActive.Store(time.Now().UnixNano())
	return s
}

// Serve accepts connections until Close. Each connection runs in its own
// goroutine; a failure in one never affects another.
func (s *Server) Serve(listener net.Listener) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return listener.Close()
	}
	s.listener = listener
	s.mu.Unlock()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.closed { // accepted while Close was already draining
			s.mu.Unlock()
			conn.Close()
			continue
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serveConn(conn)
	}
}

// Close stops accepting, lets in-flight requests finish within timeout, then
// closes every remaining connection.
func (s *Server) Close(timeout time.Duration) {
	s.mu.Lock()
	s.closed = true
	if s.listener != nil {
		s.listener.Close()
	}
	for conn := range s.conns {
		conn.SetReadDeadline(time.Now()) // idle readers wake; busy ones finish first
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
		s.mu.Lock()
		for conn := range s.conns {
			conn.Close()
		}
		s.mu.Unlock()
		<-done
	}
}

// OpenConns reports how many client connections are open.
func (s *Server) OpenConns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// IdleFor reports how long the server has had no open connections.
func (s *Server) IdleFor(now time.Time) time.Duration {
	s.mu.Lock()
	open := len(s.conns)
	s.mu.Unlock()
	if open > 0 {
		return 0
	}
	return now.Sub(time.Unix(0, s.lastActive.Load()))
}

func (s *Server) serveConn(conn net.Conn) {
	defer func() {
		conn.Close()
		s.mu.Lock()
		s.lastActive.Store(time.Now().UnixNano()) // before the conn stops counting as open
		delete(s.conns, conn)
		s.mu.Unlock()
		s.wg.Done()
	}()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64<<10), MaxFrame)
	greeted := false
	// A read error, expired deadline, or oversized frame ends this connection only.
	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			s.write(conn, Response{Error: Errorf("bad_request", "invalid JSON: %v", err)})
			return
		}
		if !greeted {
			if err := checkHello(req); err != nil {
				s.write(conn, Response{ID: req.ID, Error: err})
				return
			}
			greeted = true
			if !s.write(conn, result(req.ID, hello{Proto: ProtocolVersion, Version: s.version})) {
				return
			}
			continue
		}
		if !s.write(conn, s.dispatch(conn, req)) {
			return
		}
	}
}

func checkHello(req Request) *Error {
	if req.Method != "hello" {
		return Errorf("handshake_required", "first request must be hello, got %q", req.Method)
	}
	var h hello
	if err := json.Unmarshal(req.Params, &h); err != nil || h.Proto != ProtocolVersion {
		return Errorf("protocol_mismatch", "client protocol %d, supervisor protocol %d; stop the old supervisor with `narby supervisor stop --force`", h.Proto, ProtocolVersion)
	}
	return nil
}

// dispatch runs the handler, and a returned Stream; a panic becomes an
// "internal" error response.
func (s *Server) dispatch(conn net.Conn, req Request) (resp Response) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic handling %q: %v\n%s", req.Method, r, debug.Stack())
			resp = Response{ID: req.ID, Error: Errorf("internal", "supervisor failed handling %s", req.Method)}
		}
	}()
	value, err := s.handle(req.Method, req.Params)
	if stream, ok := value.(Stream); ok && err == nil {
		value, err = struct{}{}, stream(func(event any) error {
			data, err := json.Marshal(event)
			if err != nil {
				return err
			}
			if !s.write(conn, Response{ID: req.ID, Event: data}) {
				return errClientGone
			}
			return nil
		})
	}
	if err != nil {
		var ipcErr *Error
		if !errors.As(err, &ipcErr) {
			ipcErr = Errorf("internal", "%v", err)
		}
		return Response{ID: req.ID, Error: ipcErr}
	}
	return result(req.ID, value)
}

func result(id int, value any) Response {
	data, err := json.Marshal(value)
	if err != nil {
		return Response{ID: id, Error: Errorf("internal", "encode result: %v", err)}
	}
	return Response{ID: id, Result: data}
}

func (s *Server) write(conn net.Conn, resp Response) bool {
	data, err := json.Marshal(resp)
	if err != nil {
		return false
	}
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err = conn.Write(append(data, '\n'))
	return err == nil
}
