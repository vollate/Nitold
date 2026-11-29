// Package worker runs bounded image-render jobs in persistent child processes.
package worker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"

	"quic-image/internal/media"
)

// Each message is [uint32be JSON length][JSON][raw payload]. Bytes in the
// header is authoritative; no base64 expansion or unbounded JSON decoder.
type header struct {
	Spec   *media.RenderSpec `json:"spec,omitempty"`
	MIME   string            `json:"mime,omitempty"`
	Bytes  int               `json:"bytes"`
	Width  int               `json:"width,omitempty"`
	Height int               `json:"height,omitempty"`
	Error  string            `json:"error,omitempty"`
}

const timeout = 10 * time.Second
const maxHeader = 8192

func send(w io.Writer, h header, b []byte) error {
	h.Bytes = len(b)
	if h.Bytes > media.MaxPageBytes {
		return errors.New("RPC payload too large")
	}
	meta, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if len(meta) > maxHeader {
		return errors.New("RPC header too large")
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(meta))); err != nil {
		return err
	}
	if _, err = w.Write(meta); err != nil {
		return err
	}
	if len(b) != 0 {
		_, err = w.Write(b)
	}
	return err
}

func receive(r io.Reader) (h header, b []byte, err error) {
	var n uint32
	if err = binary.Read(r, binary.BigEndian, &n); err != nil {
		return
	}
	if n == 0 || n > maxHeader {
		return h, nil, errors.New("invalid RPC header length")
	}
	meta := make([]byte, n)
	if _, err = io.ReadFull(r, meta); err != nil {
		return
	}
	if err = json.Unmarshal(meta, &h); err != nil {
		return
	}
	if h.Bytes < 0 || h.Bytes > media.MaxPageBytes {
		return h, nil, errors.New("invalid RPC payload size")
	}
	b = make([]byte, h.Bytes)
	_, err = io.ReadFull(r, b)
	return
}

func socketPath(s string) (string, error) {
	s = strings.TrimPrefix(s, "unix://")
	if !filepath.IsAbs(s) {
		return "", errors.New("expected absolute Unix socket path")
	}
	return s, nil
}

// Client is a stateless, concurrency-safe Unix socket renderer.
type Client struct{ path string }

// NewClient accepts an absolute socket path or a unix:/// URI.
func NewClient(endpoint string) (*Client, error) {
	p, err := socketPath(endpoint)
	if err != nil {
		return nil, err
	}
	return &Client{p}, nil
}

var _ media.Renderer = (*Client)(nil)

func (c *Client) Render(ctx context.Context, b []byte, mime string, s media.RenderSpec) ([]byte, int, int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.path)
	if err != nil {
		return nil, 0, 0, "", err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	err = send(conn, header{Spec: &s, MIME: mime}, b)
	var h header
	var out []byte
	if err == nil {
		h, out, err = receive(conn)
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && h.Error != "" {
		err = errors.New(h.Error)
	}
	if err != nil {
		return nil, 0, 0, "", err
	}
	return out, h.Width, h.Height, h.MIME, nil
}

// RunChild serves sequential frames until its supervisor closes stdin.
func RunChild(in io.Reader, out io.Writer, r media.Renderer) error {
	for {
		h, b, err := receive(in)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Spec == nil {
			return errors.New("missing render spec")
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		data, w, height, mime, err := r.Render(ctx, b, h.MIME, *h.Spec)
		cancel()
		resp := header{Width: w, Height: height, MIME: mime}
		if err != nil {
			resp = header{Error: err.Error()}
			data = nil
		}
		if err = send(out, resp, data); err != nil {
			return err
		}
	}
}
