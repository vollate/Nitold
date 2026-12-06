package main

import (
	"context"
	"flag"
	"log"
	"net"
	"nitold/internal/plugins"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	sock := fs.String("socket", "/run/nitold-plugin/plugin.sock", "Unix socket path")
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		log.Fatal("usage: nitold-plugin-runner serve [--socket path]")
	}
	fs.Parse(os.Args[2:])
	syscall.Umask(0077)
	if st, e := os.Lstat(*sock); e == nil && st.Mode()&os.ModeSocket != 0 {
		if c, e := net.Dial("unix", *sock); e == nil {
			c.Close()
			log.Fatal("socket already active")
		}
		if e = os.Remove(*sock); e != nil {
			log.Fatal(e)
		}
	}
	l, e := net.Listen("unix", *sock)
	if e != nil {
		log.Fatal(e)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if e = plugins.NewRunner(os.Getenv("NITOLD_DENO_BIN"), "").ServeSocket(ctx, l); e != nil && ctx.Err() == nil {
		log.Fatal(e)
	}
}
