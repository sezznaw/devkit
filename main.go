package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/devkit-infra/devkit/cmd"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// Release the signal trap after the first Ctrl-C so a second one
		// terminates the process immediately instead of being swallowed.
		stop()
	}()
	if err := cmd.Execute(ctx); err != nil {
		os.Exit(1)
	}
}
