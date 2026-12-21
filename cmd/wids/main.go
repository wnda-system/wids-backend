// Command wids is the WNDA WIDS backend: API server, job worker and admin tools.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

const usage = `usage: wids <command>

commands:
  serve [--with-worker]            run the HTTP API
  worker                           run the job worker
  migrate up|down|status           database migrations (app + River)
  user create --username U --role admin|viewer [--password P]
  device create --name N           register a capture device, prints the API key once
  healthcheck                      GET /api/v1/healthz on localhost (for container health checks)
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("missing command")
	}
	rest := args[1:]
	switch args[0] {
	case "serve":
		return cmdServe(ctx, rest)
	case "worker":
		return cmdWorker(ctx, rest)
	case "migrate":
		return cmdMigrate(ctx, rest)
	case "user":
		return cmdUser(ctx, rest)
	case "device":
		return cmdDevice(ctx, rest)
	case "healthcheck":
		return cmdHealthcheck(ctx)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	}
	fmt.Fprint(os.Stderr, usage)
	return fmt.Errorf("unknown command %q", args[0])
}
