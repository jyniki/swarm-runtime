package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/jyniki/swarm-runtime/internal/engine"
)

func main() {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	args := os.Args[1:]
	if len(args) == 0 {
		switch filepath.Base(os.Args[0]) {
		case "swarmd":
			args = []string{"serve"}
		case "swarm-mcp":
			args = []string{"mcp"}
		}
	}
	if e := engine.RunCLI(ctx, args); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
