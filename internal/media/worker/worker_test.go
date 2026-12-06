package worker

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"nitold/internal/media"
	"nitold/internal/media/render"
)

// The test executable doubles as a real child binary. Only its parent uses
// the testing framework; stdout in child mode is exclusively protocol data.
func TestMain(m *testing.M) {
	if os.Getenv("NITOLD_TEST_RENDER_CHILD") == "1" {
		if RunChild(os.Stdin, os.Stdout, testBackend{}) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type testBackend struct{ render.PureGo }

func (t testBackend) Render(ctx context.Context, b []byte, m string, s media.RenderSpec) ([]byte, int, int, string, error) {
	switch s.Preset {
	case "barrier":
		dir := os.Getenv("NITOLD_TEST_BARRIER")
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), nil, 0600); err != nil {
			return nil, 0, 0, "", err
		}
		for {
			es, err := os.ReadDir(dir)
			if err != nil {
				return nil, 0, 0, "", err
			}
			if len(es) == 2 {
				return []byte("both ready"), 1, 1, "test", nil
			}
			select {
			case <-ctx.Done():
				return nil, 0, 0, "", ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	case "crash":
		os.Exit(23)
	case "hang":
		time.Sleep(time.Minute)
	case "pid":
		return []byte(strconv.Itoa(os.Getpid())), 1, 1, "test/pid", nil
	}
	return t.PureGo.Render(ctx, b, m, s)
}

func testClient(t *testing.T, n, jobs int, d time.Duration) *Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "media.sock")
	s := Supervisor{SocketPath: socket, PoolSize: n, MaxJobs: jobs, jobTimeout: d, command: func(ctx context.Context) *exec.Cmd {
		c := exec.CommandContext(ctx, os.Args[0])
		c.Env = append(os.Environ(), "NITOLD_TEST_RENDER_CHILD=1", "GORACE=atexit_sleep_ms=0")
		return c
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("supervisor didn't exit")
		}
	})
	until := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("socket did not appear")
		}
		time.Sleep(time.Millisecond)
	}
	c, err := NewClient("unix://" + socket)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSocketRoundtrip(t *testing.T) {
	c := testClient(t, 2, 2, timeout)
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewRGBA(image.Rect(0, 0, 640, 256))); err != nil {
		t.Fatal(err)
	}
	out, w, h, mime, err := c.Render(context.Background(), input.Bytes(), "image/png", media.RenderSpec{Preset: media.PresetThumb, Format: "jpeg"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, f, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || f != "jpeg" || mime != "image/jpeg" || w != 320 || h != 128 || cfg.Width != w || cfg.Height != h {
		t.Fatalf("got %dx%d %s %+v %v", w, h, mime, cfg, err)
	}
}

func TestPoolRecyclesAndRecovers(t *testing.T) {
	c := testClient(t, 1, 2, 2*time.Second)
	run := func(preset string) (string, error) {
		out, _, _, _, err := c.Render(context.Background(), nil, "", media.RenderSpec{Preset: preset})
		return string(out), err
	}
	pid := func() string {
		p, err := run("pid")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := pid()
	if pid() != a {
		t.Fatal("child not persistent")
	}
	b := pid()
	if b == a {
		t.Fatal("child not recycled")
	}
	if _, err := run("crash"); err == nil {
		t.Fatal("child crash not reported")
	}
	after := pid()
	if after == b {
		t.Fatal("didn't replace crashed child")
	}
	if _, err := run("hang"); err == nil {
		t.Fatal("job timeout not reported")
	}
	if pid() == after {
		t.Fatal("didn't replace timed-out child")
	}
}

func TestConcurrentSlots(t *testing.T) {
	t.Setenv("NITOLD_TEST_BARRIER", t.TempDir())
	c := testClient(t, 2, 500, timeout)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, _, err := c.Render(context.Background(), nil, "", media.RenderSpec{Preset: "barrier"})
			if err != nil {
				t.Error("jobs did not run concurrently:", err)
			}
		}()
	}
	wg.Wait()
}

func TestSocketTileCrop(t *testing.T) {
	c := testClient(t, 1, 2, timeout)
	im := image.NewGray(image.Rect(0, 0, 20, 30))
	im.Pix[9*im.Stride+7] = 255
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	out, w, h, _, err := c.Render(context.Background(), b.Bytes(), "image/png", media.RenderSpec{Format: "png", CropX: 7, CropY: 9, CropW: 4, CropH: 8})
	if err != nil {
		t.Fatal(err)
	}
	tile, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	v, _, _, _ := tile.At(0, 0).RGBA()
	if w != 4 || h != 8 || v != 65535 {
		t.Fatal("RPC lost tile coordinates", w, h, v)
	}
}
