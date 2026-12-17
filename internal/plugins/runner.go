package plugins

import (
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed harness.js
var harness []byte

const maxFrame = 16 << 20
const brokerTimeout = "broker request timed out"
const coverUnavailable = "cover unavailable"

var ErrRuntimeUnavailable = errors.New("plugin runtime unavailable")
var errExecution = errors.New("plugin execution failed")

type Invocation struct {
	Source    string         `json:"source"`
	Context   map[string]any `json:"context"`
	TimeoutMs int            `json:"timeoutMs"`
}
type message struct {
	Version string          `json:"jsonrpc"`
	ID      int             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type Handler func(context.Context, string, json.RawMessage) (any, error)

func frame(w io.Writer, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if len(b) > maxFrame {
		return ErrInvalid
	}
	if e = binary.Write(w, binary.BigEndian, uint32(len(b))); e != nil {
		return e
	}
	_, e = w.Write(b)
	return e
}
func unframe(r io.Reader, v any) error {
	var n uint32
	if e := binary.Read(r, binary.BigEndian, &n); e != nil {
		return e
	}
	if n == 0 || n > maxFrame {
		return ErrInvalid
	}
	b := make([]byte, n)
	if _, e := io.ReadFull(r, b); e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}

type Runner struct {
	Bin, Endpoint string
	slots         chan struct{}
}

func NewRunner(bin, endpoint string) *Runner {
	if bin == "" {
		bin = "deno"
	}
	if strings.ContainsRune(bin, filepath.Separator) && !filepath.IsAbs(bin) {
		if absolute, e := filepath.Abs(bin); e == nil {
			bin = absolute
		}
	}
	return &Runner{bin, endpoint, make(chan struct{}, 2)}
}

// Available checks the actual execution host (the app image need not contain Deno).
func (r *Runner) Available(ctx context.Context) bool {
	if r.Endpoint == "" {
		_, e := exec.LookPath(r.Bin)
		return e == nil
	}
	u, e := url.Parse(r.Endpoint)
	if e != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, e := (&net.Dialer{}).DialContext(ctx, "unix", u.Path)
	if e != nil {
		return false
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	var ok bool
	return frame(c, map[string]bool{"probe": true}) == nil && unframe(c, &ok) == nil && ok
}
func (r *Runner) Run(ctx context.Context, in Invocation, h Handler) (json.RawMessage, error) {
	if in.TimeoutMs < 1000 || in.TimeoutMs > 120000 || len(in.Source) > maxSource {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(in.TimeoutMs)*time.Millisecond)
	defer cancel()
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if r.Endpoint != "" {
		u, e := url.Parse(r.Endpoint)
		if e != nil {
			return nil, e
		}
		conn, e := (&net.Dialer{}).DialContext(ctx, "unix", u.Path)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.Join(ErrRuntimeUnavailable, e)
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		result, e := converse(ctx, conn, conn, in, h)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return result, e
	}
	dir, e := os.MkdirTemp("", "nitold-plugin-*")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	entry := filepath.Join(dir, "main.js")
	if e = os.WriteFile(entry, harness, 0600); e != nil {
		return nil, e
	}
	cmd := exec.CommandContext(ctx, r.Bin, "run", "--no-prompt", "--no-remote", "--no-npm", "--no-config", "--cached-only", "--v8-flags=--max-old-space-size=128", entry)
	cmd.Dir = dir
	cmd.Env = []string{"DENO_DIR=" + dir + "/cache", "HOME=" + dir, "TMPDIR=" + dir, "DENO_NO_UPDATE_CHECK=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	w, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	defer w.Close()
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	defer out.Close()
	if e = cmd.Start(); e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.Join(ErrRuntimeUnavailable, e)
	}
	defer func() { cmd.Cancel(); cmd.Wait() }()
	patch, e := converse(ctx, out, w, in, h)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return patch, e
}
func converse(ctx context.Context, r io.Reader, w io.Writer, in Invocation, h Handler) (json.RawMessage, error) {
	if e := frame(w, in); e != nil {
		return nil, e
	}
	for i := 0; i < 256; i++ {
		var msg message
		if e := unframe(r, &msg); e != nil {
			return nil, e
		}
		if msg.Version != "2.0" {
			return nil, ErrInvalid
		}
		switch msg.Method {
		case "result":
			if len(msg.Params) > 256<<10 {
				return nil, ErrInvalid
			}
			return msg.Params, nil
		case "failed":
			var code string
			_ = json.Unmarshal(msg.Params, &code)
			return nil, safeExecutionFailure(code)
		}
		if h == nil {
			return nil, errDenied
		}
		res, e := h(ctx, msg.Method, msg.Params)
		reply := message{Version: "2.0", ID: msg.ID}
		if e == nil {
			reply.Result, e = json.Marshal(res)
		}
		if e != nil {
			text := "broker denied request"
			switch {
			case errors.Is(e, context.DeadlineExceeded):
				text = brokerTimeout
			case errors.Is(e, errCredential):
				text = "broker authentication failed"
			case errors.Is(e, errTransport):
				text = errTransport.Error()
			case !errors.Is(e, errDenied) && (msg.Method == "archive.readCoverSha1" || msg.Method == "archive.readCoverThumb"):
				text = coverUnavailable
			}
			reply.Error = &rpcError{-32000, text}
		}
		if e = frame(w, reply); e != nil {
			return nil, e
		}
	}
	return nil, ErrInvalid
}

// ServeSocket proxies only broker messages. The launcher never receives vault keys,
// database credentials, or raw host paths. EOF cancels even a CPU-bound invocation.
func (r *Runner) ServeSocket(ctx context.Context, l net.Listener) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, 2)
	for {
		c, e := l.Accept()
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
			wg.Add(1)
			go func() { defer wg.Done(); defer func() { <-slots }(); r.serveConn(ctx, c) }()
		default:
			c.Close()
		}
	}
}
func (r *Runner) serveConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.SetDeadline(time.Now().Add(125 * time.Second))
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	var request struct {
		Invocation
		Probe bool `json:"probe"`
	}
	if unframe(c, &request) != nil {
		return
	}
	if request.Probe {
		_, e := exec.LookPath(r.Bin)
		frame(c, e == nil)
		return
	}
	in := request.Invocation
	replies := make(chan message)
	go func() {
		defer cancel()
		for {
			var m message
			if unframe(c, &m) != nil {
				return
			}
			select {
			case replies <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	seq := 0
	result, e := r.Run(ctx, in, func(ctx context.Context, method string, p json.RawMessage) (any, error) {
		seq++
		if e := frame(c, message{Version: "2.0", ID: seq, Method: method, Params: p}); e != nil {
			return nil, e
		}
		select {
		case m := <-replies:
			if m.ID != seq {
				return nil, errDenied
			}
			if m.Error != nil {
				switch m.Error.Message {
				case brokerTimeout:
					return nil, context.DeadlineExceeded
				case errTransport.Error():
					return nil, errTransport
				case coverUnavailable:
					return nil, errors.New(coverUnavailable)
				case "broker authentication failed":
					return nil, errCredential
				default:
					return nil, errDenied
				}
			}
			return m.Result, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	m := message{Version: "2.0", Method: "result", Params: result}
	if e != nil {
		m.Method = "failed"
		m.Params, _ = json.Marshal(runErrorCode(e))
	}
	frame(c, m)
}
