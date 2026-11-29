package worker

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// Supervisor runs a fixed-size pool. Zero sizes select min(CPUs,4) and 500.
// Serve must run in a binary which also implements the "child" subcommand.
type Supervisor struct {
	SocketPath        string
	PoolSize, MaxJobs int
	command           func(context.Context) *exec.Cmd
	jobTimeout        time.Duration
}

type child struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	done chan struct{}
	jobs int
}

func (s *Supervisor) start(ctx context.Context) (*child, error) {
	var cmd *exec.Cmd
	if s.command != nil {
		cmd = s.command(ctx)
	} else {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		cmd = exec.CommandContext(ctx, exe, "child")
	}
	cmd.Stderr = os.Stderr
	// Own the parent pipe ends: Wait (also our idle crash detector) must not
	// close an fd underneath a concurrent reader/writer.
	ir, iw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer ir.Close()
	or, ow, err := os.Pipe()
	if err != nil {
		iw.Close()
		return nil, err
	}
	defer ow.Close()
	cmd.Stdin = ir
	cmd.Stdout = ow
	if err = cmd.Start(); err != nil {
		iw.Close()
		or.Close()
		return nil, err
	}
	c := &child{cmd: cmd, in: iw, out: or, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(c.done) }()
	return c, nil
}

func (c *child) kill() { _ = c.cmd.Process.Kill() }
func (c *child) close() {
	_ = c.in.Close()
	_ = c.out.Close()
	select {
	case <-c.done:
	case <-time.After(250 * time.Millisecond):
		c.kill()
		<-c.done
	}
}

// One connection is exactly one job. Admission happens before reading a header,
// so queued clients cannot consume page-sized payload buffers in the supervisor.
func (c *child) serve(parent context.Context, conn net.Conn, limit time.Duration) (broken bool) {
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stopConn := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopConn()
	h, b, err := receive(conn)
	if err != nil || h.Spec == nil {
		return false
	}
	c.jobs++
	stop := context.AfterFunc(ctx, c.kill)
	err = send(c.in, h, b)
	if err == nil {
		h, b, err = receive(c.out)
	}
	if !stop() || err != nil {
		c.kill()
		_ = send(conn, header{Error: "render worker unavailable"}, nil)
		return true
	}
	_ = send(conn, h, b)
	return false
}

func (s Supervisor) slot(ctx context.Context, c *child, conns <-chan net.Conn) error {
	defer func() {
		if c != nil {
			c.close()
		}
	}()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if c == nil {
			var err error
			c, err = s.start(ctx)
			if err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-c.done:
			// Avoid an exec storm if a misconfigured child repeatedly exits on startup.
			c.close()
			c = nil
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(25 * time.Millisecond):
			}
		case conn := <-conns:
			broken := c.serve(ctx, conn, s.jobTimeout)
			if broken || c.jobs >= s.MaxJobs {
				c.close()
				c = nil
			}
		}
	}
}

// Serve listens until cancellation (returns nil), or a socket/pool startup error.
// Use a socket in a private directory shared only with the app. Never unlink
// another supervisor's socket on startup.
func (s Supervisor) Serve(parent context.Context) error {
	path, err := socketPath(s.SocketPath)
	if err != nil {
		return err
	}
	if s.PoolSize == 0 {
		s.PoolSize = min(runtime.NumCPU(), 4)
	}
	if s.MaxJobs == 0 {
		s.MaxJobs = 500
	}
	if s.PoolSize < 1 || s.PoolSize > 256 || s.MaxJobs < 1 {
		return errors.New("invalid worker pool settings")
	}
	if s.jobTimeout == 0 {
		s.jobTimeout = timeout
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	queue := make(chan net.Conn)
	slotErr := make(chan error, 1)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	for range s.PoolSize {
		c, err := s.start(ctx)
		if err != nil {
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.slot(ctx, c, queue); err != nil {
				select {
				case slotErr <- err:
				default:
				}
				cancel()
			}
		}()
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case e := <-slotErr:
				return e
			default:
			}
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case queue <- conn:
		case <-ctx.Done():
			conn.Close()
		}
	}
}
