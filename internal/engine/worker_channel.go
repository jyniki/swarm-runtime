package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/jyniki/swarm-runtime/internal/recovery"
)

const workerChannelVersion = "grant/1"

var errWorkerChannel = errors.New("worker grant unavailable")

type workerChannel struct {
	mu     sync.Mutex
	in     *bufio.Reader
	out    io.Writer
	pin    string
	seq    int
	closed error
}

func newWorkerChannel(in io.Reader, out io.Writer, pin string) *workerChannel {
	return &workerChannel{in: bufio.NewReader(in), out: out, pin: pin}
}

func (p *workerChannel) allow(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed != nil {
		return p.closed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.seq++
	stamp := fmt.Sprintf(" %s %d\n", p.pin, p.seq)
	p.closed = errWorkerChannel
	if _, err := io.WriteString(p.out, "grant"+stamp); err != nil {
		return p.closed
	}
	response := make(chan string, 1)
	go func() {
		line, err := p.in.ReadSlice('\n')
		if err != nil {
			response <- ""
			return
		}
		response <- string(line)
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	case line := <-response:
		switch line {
		case "allow" + stamp:
			p.closed = ctx.Err()
		case "stop" + stamp:
			p.closed = errWorkerQuota
		case "budget" + stamp:
			p.closed = errRequestLimit
		}
	}
	return p.closed
}

func (p *workerChannel) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = errWorkerQuota
	fmt.Fprintf(p.out, "quota %s %d\n", p.pin, p.seq)
}

func serveWorkerChannel(ctx context.Context, c Config, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, MaxPayload+1)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return errWorkerChannel
	}
	raw := append([]byte(nil), line[:len(line)-1]...)
	var job dispatch
	if decode(raw, &job) != nil || job.Protocol != Protocol || job.Instance != c.Instance || job.Version != Version || len(job.ModelPolicy) != 64 || !hashRE.MatchString(job.ModelPolicy) || !one(job.Task.Action, "", "jcode") {
		return errWorkerChannel
	}
	peer := newWorkerChannel(reader, out, digest(raw))
	c.workerQuota = &workerQuota{peer: peer}
	result, err := node(ctx, c, raw, false)
	if err != nil {
		return err
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	_, err = fmt.Fprintln(out, string(jsonBytes(result)))
	return err
}

func workerTransport(ctx context.Context, c Config, n Node, job dispatch, raw []byte) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := childProcess(ctx, "ssh", nodeSSH(n, "node-worker")...)
	cmd.Env = baseEnv()
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.Join(recovery.ErrUnknown, err)
	}
	reader, output := io.Pipe()
	cmd.Stdout = output
	done := make(chan error, 1)
	go func() {
		err := guardedRun(ctx, cmd)
		input.Close()
		output.CloseWithError(err)
		done <- err
	}()
	b, err := coordinateWorker(ctx, c, job, raw, reader, input)
	reader.Close()
	input.Close()
	if err != nil {
		cancel()
	}
	if exit := <-done; err != nil || exit != nil {
		return nil, errors.Join(recovery.ErrUnknown, err, exit)
	}
	return b, nil
}

func coordinateWorker(ctx context.Context, c Config, job dispatch, raw []byte, in io.Reader, out io.Writer) ([]byte, error) {
	if _, err := fmt.Fprintln(out, string(raw)); err != nil {
		return nil, err
	}
	pin := digest(raw)
	scan := bufio.NewScanner(in)
	scan.Buffer(nil, 16<<20)
	grants := 0
	stopped, reported := false, false
	for scan.Scan() {
		line := scan.Text()
		if len(line) > 0 && line[0] == '{' {
			var result receipt
			if decode([]byte(line), &result) != nil || result.ID != job.ID || result.Fingerprint != pin || len(result.Result.Routes) != grants || scan.Scan() || scan.Err() != nil {
				return nil, errWorkerChannel
			}
			failed := grants > 0 && result.Result.Routes[grants-1].Failure == "quota_exhausted"
			if reported != failed || stopped && (result.Error == "" || result.Result.Passed) {
				return nil, errWorkerChannel
			}
			return []byte(line), nil
		}
		if stopped {
			return nil, errWorkerChannel
		}
		if grants > 0 && line == fmt.Sprintf("quota %s %d", pin, grants) {
			c.workerQuota.stop()
			stopped, reported = true, true
			continue
		}
		stamp := fmt.Sprintf(" %s %d", pin, grants+1)
		if line != "grant"+stamp {
			return nil, errWorkerChannel
		}
		reply := "allow"
		if err := reserveWithQuota(ctx, job.Run, c.MaxRequests, 1, c.workerQuota); err != nil {
			stopped = true
			if errors.Is(err, errWorkerQuota) {
				reply = "stop"
			} else if errors.Is(err, errRequestLimit) {
				reply = "budget"
			} else {
				return nil, err
			}
		} else {
			grants++
		}
		if _, err := fmt.Fprintln(out, reply+stamp); err != nil {
			return nil, err
		}
	}
	return nil, errWorkerChannel
}
