package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// A job supervisor stays in the child's foreground process group. Only the
// coordinator owns the write end of fd 3. If even SIGKILL takes the coordinator
// down, EOF reaches the supervisor and it terminates this job's process group.
// fd 4 carries the command exit status before group teardown. Neither fd is
// passed on to the actual worker. The normal CLI never enters this branch.
const guardCommand = "__swarm_process_guard_v1"

type managedJob struct{}
type adminCommand struct{}

// Positive statuses are child exit codes. Negative statuses preserve signals
// separately from the supervisor's own, expected SIGKILL.
type childStatus int

func (s childStatus) Error() string {
	if s < 0 {
		return fmt.Sprintf("signal %d", -s)
	}
	return fmt.Sprintf("exit status %d", s)
}

func exitStatus(exit *exec.ExitError) childStatus {
	if code := exit.ExitCode(); code > 0 {
		return childStatus(code)
	}
	return -childStatus(exit.Sys().(syscall.WaitStatus).Signal())
}

func init() {
	if len(os.Args) < 3 || os.Args[1] != guardCommand {
		return
	}
	if syscall.Getpgrp() != os.Getpid() {
		os.Exit(125)
	}
	parent := os.NewFile(3, "parent")
	status := os.NewFile(4, "status")
	for _, f := range []*os.File{parent, status} {
		syscall.CloseOnExec(int(f.Fd()))
		stat, e := f.Stat()
		if e != nil || stat.Mode()&os.ModeNamedPipe == 0 {
			os.Exit(125)
		}
	}
	// Killing the whole group avoids PID-reuse races, as we are its leader.
	stop := func() { _ = syscall.Kill(-os.Getpid(), syscall.SIGKILL); os.Exit(125) }
	go func() { _, _ = io.Copy(io.Discard, parent); stop() }()
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	code := 0
	if e := cmd.Run(); e != nil {
		code = 256 // Child could not start. This is not an exit code.
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			code = int(exitStatus(exit))
		}
	}
	_, _ = fmt.Fprintln(status, code)
	stop()
}

func guardedRun(ctx context.Context, c *exec.Cmd) error {
	if ctx.Value(managedJob{}) == nil || ctx.Value(adminCommand{}) != nil {
		return c.Run()
	}
	if c.Err != nil {
		return c.Err
	}
	self, e := os.Executable()
	if e != nil {
		return e
	}
	control, writer, e := os.Pipe()
	if e != nil {
		return e
	}
	defer writer.Close()
	defer control.Close()
	reader, status, e := os.Pipe()
	if e != nil {
		return e
	}
	defer reader.Close()
	defer status.Close()
	c.Args = append([]string{self, guardCommand, c.Path}, c.Args[1:]...)
	c.Path = self
	c.ExtraFiles = []*os.File{control, status}
	if e = c.Start(); e != nil {
		return e
	}
	control.Close()
	status.Close()
	err := c.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		return fmt.Errorf("worker supervisor exited unexpectedly: %v", err)
	}
	b, e := io.ReadAll(io.LimitReader(reader, 8))
	if e != nil {
		return e
	}
	if len(b) < 2 || b[len(b)-1] != '\n' {
		return errors.New("worker supervisor lost status")
	}
	code, e := strconv.Atoi(string(b[:len(b)-1]))
	if e != nil {
		return e
	}
	if code == 256 {
		return errors.New("worker supervisor could not start child")
	}
	if code != 0 {
		return childStatus(code)
	}
	return nil
}
