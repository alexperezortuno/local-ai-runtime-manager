package supervisoripc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"local-ai-runtime/internal/supervisorcontract"
)

const ProtocolVersion = "1"

type MessageType string

const (
	Hello          MessageType = "HELLO"
	RequestMessage MessageType = "REQUEST"
	Response       MessageType = "RESPONSE"
)

type Envelope struct {
	ProtocolVersion  string                              `json:"protocol_version"`
	MessageType      MessageType                         `json:"message_type"`
	IPCRequestID     supervisorcontract.IPCRequestID     `json:"ipc_request_id"`
	RuntimeSessionID supervisorcontract.RuntimeSessionID `json:"runtime_session_id,omitempty"`
	OwnerInstanceID  supervisorcontract.OwnerInstanceID  `json:"owner_instance_id,omitempty"`
	LARMRunID        supervisorcontract.LARMRunID        `json:"larm_run_id,omitempty"`
	SessionNonce     []byte                              `json:"session_nonce,omitempty"`
	Operation        string                              `json:"operation,omitempty"`
	Payload          json.RawMessage                     `json:"payload,omitempty"`
	ErrorCode        string                              `json:"error_code,omitempty"`
	Error            string                              `json:"error,omitempty"`
}

type Request struct {
	Envelope
	PeerUID int
}

type Handler interface {
	Handle(context.Context, Request) (Envelope, error)
}

type Server struct {
	path                     string
	listener                 net.Listener
	handler                  Handler
	maxFrame, maxConnections int
	sem                      chan struct{}
	stop                     chan struct{}
	wg                       sync.WaitGroup
	created                  os.FileInfo
	closeOnce                sync.Once
}

func NewServer(path string, handler Handler, maxFrame, maxConnections int) (*Server, error) {
	if handler == nil || maxFrame < 1024 || maxConnections <= 0 {
		return nil, errors.New("invalid IPC server configuration")
	}
	if err := validateSocketPath(path); err != nil {
		return nil, err
	}
	return &Server{path: path, handler: handler, maxFrame: maxFrame, maxConnections: maxConnections, sem: make(chan struct{}, maxConnections), stop: make(chan struct{})}, nil
}

func (s *Server) Listen() error {
	if err := validateSocketPath(s.path); err != nil {
		return err
	}
	if err := secureParent(filepath.Dir(s.path)); err != nil {
		return err
	}
	if info, err := os.Lstat(s.path); err == nil {
		// Residual and foreign sockets are never removed speculatively.
		_ = info
		return errors.New("socket path already exists; ownership cannot be demonstrated")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", s.path)
	if err != nil {
		return err
	}
	if err := os.Chmod(s.path, 0600); err != nil {
		l.Close()
		return err
	}
	info, err := os.Lstat(s.path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || ownerUID(info) != os.Geteuid() {
		l.Close()
		return errors.New("socket failed ownership checks")
	}
	s.listener, s.created = l, info
	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
				continue
			}
		}
		select {
		case s.sem <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		s.wg.Add(1)
		go func() { defer s.wg.Done(); defer func() { <-s.sem }(); s.handle(conn) }()
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	uid, err := peerUID(conn)
	if err != nil || uid != os.Geteuid() {
		return
	}
	for {
		raw, err := readFrame(conn, s.maxFrame)
		if err != nil {
			return
		}
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil || env.ProtocolVersion != ProtocolVersion ||
			(env.MessageType != Hello && env.MessageType != RequestMessage) || env.IPCRequestID == "" {
			_ = writeEnvelope(conn, Envelope{ProtocolVersion: ProtocolVersion, MessageType: Response, ErrorCode: "INVALID_FRAME", Error: "invalid IPC frame"}, s.maxFrame)
			return
		}
		if err := supervisorcontract.ValidateIdentity(string(env.IPCRequestID), "ipc", "ipc_request_id"); err != nil {
			_ = writeEnvelope(conn, Envelope{ProtocolVersion: ProtocolVersion, MessageType: Response, IPCRequestID: env.IPCRequestID, ErrorCode: "INVALID_REQUEST_ID", Error: "invalid IPC request ID"}, s.maxFrame)
			return
		}
		resp, err := s.handler.Handle(context.Background(), Request{Envelope: env, PeerUID: uid})
		if err != nil {
			resp = Envelope{ProtocolVersion: ProtocolVersion, MessageType: Response, IPCRequestID: env.IPCRequestID, ErrorCode: "REQUEST_REJECTED", Error: "request rejected"}
		}
		resp.ProtocolVersion, resp.MessageType, resp.IPCRequestID = ProtocolVersion, Response, env.IPCRequestID
		if err := writeEnvelope(conn, resp, s.maxFrame); err != nil {
			return
		}
	}
}

func (s *Server) Close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.stop)
		if s.listener != nil {
			err = s.listener.Close()
		}
		s.wg.Wait()
		if s.created != nil {
			if info, e := os.Lstat(s.path); e == nil && info.Mode()&os.ModeSocket != 0 && info.Mode().Perm() == s.created.Mode().Perm() && ownerUID(info) == os.Geteuid() {
				err = os.Remove(s.path)
			}
		}
	})
	return err
}

type Client struct {
	Path     string
	MaxFrame int
	Timeout  time.Duration
}

func (c Client) Call(ctx context.Context, env Envelope) (Envelope, error) {
	if c.MaxFrame <= 0 {
		c.MaxFrame = 1 << 20
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	dialer := net.Dialer{Timeout: c.Timeout}
	conn, err := dialer.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return Envelope{}, err
	}
	defer conn.Close()
	deadline := time.Now().Add(c.Timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	if err := writeEnvelope(conn, env, c.MaxFrame); err != nil {
		return Envelope{}, err
	}
	raw, err := readFrame(conn, c.MaxFrame)
	if err != nil {
		return Envelope{}, err
	}
	var response Envelope
	if err := json.Unmarshal(raw, &response); err != nil {
		return Envelope{}, errors.New("invalid supervisor response")
	}
	if response.ErrorCode != "" {
		return response, fmt.Errorf("supervisor request rejected: %s", response.ErrorCode)
	}
	return response, nil
}

func writeEnvelope(w io.Writer, env Envelope, max int) error {
	data, err := json.Marshal(env)
	if err != nil || len(data) > max {
		return errors.New("IPC frame exceeds configured limit")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if _, err = w.Write(header[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
func readFrame(r io.Reader, max int) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > uint32(max) {
		return nil, errors.New("invalid IPC frame length")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return data, nil
}
func validateSocketPath(path string) error {
	if path == "" || !filepath.IsAbs(path) {
		return errors.New("socket path must be absolute")
	}
	if len(path) >= 104 {
		return errors.New("socket path exceeds portable Unix socket limit")
	}
	return nil
}
func secureParent(path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("socket parent must be an existing private directory")
	}
	return nil
}
