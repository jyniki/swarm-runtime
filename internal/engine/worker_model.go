package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func routesDigest(rows []Route) string {
	if len(rows) == 0 {
		return digest([]byte("[]"))
	}
	return digest(jsonBytes(rows))
}

type generationFrame struct {
	Status int    `json:"status"`
	Stream bool   `json:"stream"`
	Data   []byte `json:"data,omitempty"`
	End    bool   `json:"end,omitempty"`
	Route  *Route `json:"route,omitempty"`
	Stop   string `json:"stop,omitempty"`
}

type generationWriter struct {
	out     io.Writer
	stamp   string
	headers http.Header
	frame   generationFrame
	err     error
}

func (w *generationWriter) Header() http.Header { return w.headers }
func (w *generationWriter) WriteHeader(code int) {
	w.frame.Status = code
	w.frame.Stream = w.headers.Get("Content-Type") == "text/event-stream"
}
func (w *generationWriter) Flush() {}
func (w *generationWriter) send() error {
	if w.err == nil {
		_, w.err = fmt.Fprintf(w.out, "reply%s %s\n", w.stamp, jsonBytes(w.frame))
	}
	return w.err
}
func (w *generationWriter) Write(data []byte) (int, error) {
	if len(w.frame.Data) > 0 {
		if err := w.send(); err != nil {
			return 0, err
		}
	}
	w.frame.Data = append(w.frame.Data[:0], data...)
	return len(data), nil
}

func (g *workerGrants) generate(ctx context.Context, job dispatch, p *Relay, line string, out io.Writer) error {
	stamp := fmt.Sprintf(" %s %d", g.Fingerprint, g.Count+1)
	encoded, ok := strings.CutPrefix(line, "generate"+stamp+" ")
	if !ok {
		return errWorkerChannel
	}
	body, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(body) > 16<<20 {
		return errWorkerChannel
	}
	if _, _, err := relayBody(body, job.WorkerModel, job.WorkerProtocol); err != nil {
		return errWorkerChannel
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/"+job.WorkerProtocol, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if job.WorkerProtocol == "messages" {
		req.Header.Set("X-Api-Key", p.token)
	} else {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	req.Header.Set("Accept", "text/event-stream, application/json")
	w := &generationWriter{out: out, stamp: stamp, headers: make(http.Header)}
	g.Pending = true
	if err := g.save(job); err != nil {
		return err
	}
	p.srv.Handler.ServeHTTP(w, req)
	rows, failure := p.workerOutcome(nil)
	switch {
	case len(rows) == g.Count+1:
		w.frame.Route = &rows[g.Count]
		g.Count++
		if w.frame.Route.Failure == "quota_exhausted" {
			g.Stop = "quota"
		}
	case errors.Is(failure, errRequestLimit):
		g.Stop = "budget"
	case errors.Is(failure, errWorkerQuota):
		g.Stop = "stop"
	default:
		return errWorkerChannel
	}
	g.Pending = false
	g.RoutesDigest = routesDigest(rows)
	if err := g.save(job); err != nil {
		return err
	}
	w.frame.End = true
	w.frame.Stop = g.Stop
	return w.send()
}

func (p *workerChannel) generate(proxy *Relay, w http.ResponseWriter, q *http.Request, body []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed != nil || q.Context().Err() != nil || proxy.workerCtx.Err() != nil {
		http.Error(w, "worker channel closed", 409)
		return
	}
	p.seq++
	stamp := fmt.Sprintf(" %s %d", p.pin, p.seq)
	p.closed = errWorkerChannel
	sent := false
	defer func() {
		if p.closed != nil {
			proxy.finishWorker(p.closed)
			if !sent {
				http.Error(w, "worker channel closed", 502)
			}
		}
	}()
	if _, err := fmt.Fprintf(p.out, "generate%s %s\n", stamp, base64.StdEncoding.EncodeToString(body)); err != nil {
		return
	}
	proxy.mu.Lock()
	if proxy.firstSend.IsZero() {
		proxy.firstSend = time.Now()
	}
	proxy.mu.Unlock()
	ctx, cancel := context.WithCancel(q.Context())
	defer cancel()
	frames := make(chan generationFrame)
	go func() {
		defer close(frames)
		scan := bufio.NewScanner(p.in)
		scan.Buffer(nil, 24<<20)
		for scan.Scan() {
			raw, ok := bytes.CutPrefix(scan.Bytes(), []byte("reply"+stamp+" "))
			var f generationFrame
			if !ok || decode(raw, &f) != nil || f.Status < 200 || f.Status > 599 || len(f.Data) > 16<<20 {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
			if f.End {
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-proxy.workerCtx.Done():
			return
		case f, ok := <-frames:
			if !ok {
				return
			}
			if f.End {
				if f.Route != nil {
					if f.Route.PolicyFingerprint != p.policy || f.Route.Kind != "worker" {
						return
					}
					proxy.mu.Lock()
					proxy.rows = append(proxy.rows, *f.Route)
					proxy.mu.Unlock()
				}
				switch f.Stop {
				case "stop", "quota":
					p.closed = errWorkerQuota
				case "budget":
					p.closed = errRequestLimit
				case "":
					if f.Route == nil {
						return
					}
					p.closed = nil
				default:
					return
				}
				if p.closed != nil {
					proxy.finishWorker(p.closed)
				}
			} else if !f.Stream || f.Status != 200 || f.Stop != "" || f.Route != nil {
				return
			}
			if !sent {
				media := "application/json"
				if f.Stream {
					media = "text/event-stream"
				}
				w.Header().Set("Content-Type", media)
				w.WriteHeader(f.Status)
				sent = true
			}
			if _, err := w.Write(f.Data); err != nil {
				p.closed = errWorkerChannel
				return
			}
			if f.End {
				return
			}
			w.(http.Flusher).Flush()
		}
	}
}
