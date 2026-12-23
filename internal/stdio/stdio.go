// Package stdio implements the "genimage stdio" command: an MCP server that a
// client such as Claude Desktop or Codex starts itself and talks to over
// stdin/stdout, so neither the desktop window nor the HTTP server has to be
// running.
//
// It uses two processes. MCP clients end a stdio server by closing its stdin
// and killing it a few seconds later, but an image can take a minute or more
// and is billed either way. The process the client starts (Run) therefore only
// launches a worker in a session of its own, which inherits stdin and stdout
// and does all the work (Worker). When the client kills the first process, the
// worker sees the end of its input, finishes the running images, saves them
// and exits.
package stdio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/972579/open-image-mcp/internal/appcore"
	"github.com/972579/open-image-mcp/internal/config"
	"github.com/972579/open-image-mcp/internal/mcpserver"
)

// WorkerCommand is the internal subcommand Run starts this program with; it is
// not meant to be typed by users.
const WorkerCommand = "stdio-worker"

// Run starts the worker process and waits for it, so the client sees one
// server process whose exit code is the worker's. On an interrupt or
// termination signal it passes the signal on and returns at once, leaving the
// worker to finish running images on its own.
//
// args are the startup flags to pass to the worker unchanged; fallback serves
// in this process and returns its exit code, used when no worker can be
// started (images still running are then lost if the client kills the
// process). It returns the process exit code.
func Run(args []string, fallback func() int) int {
	exe, err := os.Executable()
	if err != nil {
		return fallback()
	}
	cmd := exec.Command(exe, append([]string{WorkerCommand}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = detached()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		signal.Stop(sigs)
		return fallback()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误:", err)
			return 1
		}
	case <-sigs:
		// Windows cannot deliver this signal; there the worker notices that
		// the client closed its stdin.
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	return 0
}

// Worker serves one MCP client on stdin/stdout until it disconnects or a
// termination signal arrives, then waits for running images to be saved.
// Before each tool call it re-reads the config file if it changed, so settings
// saved in the app apply without restarting the client. Logs go to the log
// file only, because stdout carries the protocol; startup errors go to stderr,
// which clients show or log.
//
// opts are the startup flags and environment. It returns the process exit
// code.
func Worker(opts config.LoadOptions) int {
	// By default Go ends the process when it writes to a closed stdout. The
	// client may vanish at any time, and running images must still be saved.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	core, err := appcore.Open(opts, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	defer core.Close()
	err = mcpserver.ServeStdio(ctx, core.Engine, os.Stdin, os.Stdout, func(string) { core.RefreshFromDisk() })
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	return 0
}
