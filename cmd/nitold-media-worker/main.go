package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"nitold/internal/media/render"
	"nitold/internal/media/worker"
)

func envInt(key string) (int, error) {
	if v, ok := os.LookupEnv(key); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid %s", key)
		}
		return n, nil
	}
	return 0, nil
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "child":
			return worker.RunChild(os.Stdin, os.Stdout, render.PureGo{})
		case "supervise":
			pool, err := envInt("NITOLD_WORKER_POOL_SIZE")
			if err != nil {
				return err
			}
			jobs, err := envInt("NITOLD_WORKER_MAX_JOBS_PER_PROC")
			if err != nil {
				return err
			}
			f := flag.NewFlagSet("supervise", flag.ContinueOnError)
			path := f.String("socket", "/run/nitold-media/media.sock", "Unix socket path")
			f.IntVar(&pool, "pool-size", pool, "child processes (default min(CPUs,4))")
			f.IntVar(&jobs, "max-jobs", jobs, "recycle after this many jobs (default 500)")
			if err = f.Parse(os.Args[2:]); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return (worker.Supervisor{SocketPath: *path, PoolSize: pool, MaxJobs: jobs}).Serve(ctx)
		}
	}
	return errors.New("usage: nitold-media-worker {supervise|child}")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
