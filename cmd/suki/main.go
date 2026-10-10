package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/NarForDev/suki/internal/cli"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := cli.NewCommand(version).ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "suki:", err)
		os.Exit(cli.ExitCode(err))
	}
}
