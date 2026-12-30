package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type studioService struct {
	Instance string `json:"instance"`
	Binding  string `json:"binding"`
	Boot     string `json:"boot_id"`
}

type studioControl struct {
	studioService
	Action          string `json:"action"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}

func studioBinding(c Config) (string, string, error) {
	bad := errors.New("invalid local Studio instance")
	dir := home()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || os.Getenv("SWARM_HOME") != dir || len(c.Grants) != 1 || c.Grants[0].Client != "studio" || c.Grants[0].ExecutionMode != "" || len(c.Nodes) != 0 || len(c.Projects) != 1 || c.StudioDemo || c.DemoSessions {
		return "", "", bad
	}
	for _, p := range []string{dir, filepath.Join(dir, "studio.json"), filepath.Join(dir, "config.json")} {
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) || (p != dir && !fi.Mode().IsRegular()) {
			return "", "", bad
		}
	}
	var d struct{ Protocol, Client, Instance, Address, Token string }
	data, err := os.ReadFile(filepath.Join(dir, "studio.json"))
	if err != nil || decode(data, &d) != nil || d.Protocol != Protocol || d.Instance != c.Instance || d.Client != "studio" || digest([]byte(d.Token)) != c.Grants[0].Digest {
		return "", "", bad
	}
	addr, err := netip.ParseAddrPort(d.Address)
	if err != nil || addr.Addr().String() != "127.0.0.1" || addr.Port() == 0 || addr.String() != d.Address {
		return "", "", bad
	}
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	binary, err := os.ReadFile(exe)
	if err != nil {
		return "", "", bad
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return "", "", bad
	}
	return digest(jsonBytes([]string{Protocol, Version, real, digest(cfg), digest(data), digest(binary)})), d.Address, nil
}

func studioServiceCLI(ctx context.Context, args []string) error {
	withoutBoot := len(args) == 3 && one(args[0], "restore", "status", "providers")
	confirmed := len(args) == 6 && inferenceAction(args[0]) && checkRequestID.MatchString(args[4]) && args[5] == "--confirm"
	withBoot := (confirmed || len(args) == 4 && one(args[0], "stop", "catalog")) && validInstance(args[3])
	if !(withoutBoot || withBoot) || !validInstance(args[1]) || len(args[2]) != 64 || !hashRE.MatchString(args[2]) {
		return errors.New("expected restore|status|providers INSTANCE BINDING or stop|catalog INSTANCE BINDING BOOT_ID or test-controller|test-worker INSTANCE BINDING BOOT_ID CLIENT_UUID --confirm")
	}
	c, err := config()
	if err != nil {
		return err
	}
	binding, addr, err := studioBinding(c)
	if err != nil || c.Instance != args[1] || binding != args[2] {
		return errors.New("local Studio binding changed")
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !c.Grants[0].valid(check, c) {
		return errors.New("Studio project identity changed")
	}
	if args[0] == "providers" {
		if !c.Grants[0].Control || !validStudioProviders(c.Providers) {
			return errors.New("no configured Studio providers")
		}
		return json.NewEncoder(os.Stdout).Encode(object{"instance": c.Instance, "binding": binding, "providers": c.Providers.Public()})
	}
	if withBoot || args[0] == "status" {
		s := studioService{Instance: c.Instance, Binding: binding}
		if withBoot {
			s.Boot = args[3]
		}
		if (confirmed || args[0] == "catalog") && (!c.Grants[0].Control || !validStudioProviders(c.Providers)) {
			return errProviders
		}
		var requestID string
		if confirmed {
			requestID = args[4]
		}
		err := s.request(args[0], requestID)
		if !withBoot && (errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)) {
			if e := json.NewEncoder(os.Stdout).Encode(object{"status": "offline"}); e != nil {
				return e
			}
		}
		return err
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	return serveStudio(ctx, c, ln, "", binding)
}

func (en *Engine) stopIfIdle() bool {
	en.mu.Lock()
	defer en.mu.Unlock()
	if en.stop || len(en.live)+len(en.unrecorded)+len(en.probes)+len(en.questions.active) != 0 {
		return false
	}
	ids, err := en.store.db.IDs(false)
	if err != nil {
		return false
	}
	for _, id := range ids {
		r, err := en.store.get(id)
		if err != nil || !one(r.State, "paused", "ready", "cancelled", "awaiting_review", "blocked", "choosing") || r.working() || r.hasUnknown() {
			return false
		}
		if r.Goal != nil {
			for _, d := range r.Goal.Decisions {
				if d.Revision == r.Revision && d.Status == "pending" {
					return false
				}
			}
		}
	}
	en.stop = true
	return true
}

func (s studioService) dir() string    { return filepath.Join("/tmp", "swarm-studio-"+s.Instance) }
func (s studioService) socket() string { return filepath.Join(s.dir(), "control") }
func (s studioService) checkDir() error {
	fi, err := os.Lstat(s.dir())
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0700 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return errors.New("invalid service control directory")
	}
	return nil
}
func (s studioService) listen() (net.Listener, error) {
	if err := os.Mkdir(s.dir(), 0700); err != nil {
		if !os.IsExist(err) || s.checkDir() != nil {
			return nil, err
		}
		fi, statErr := os.Lstat(s.socket())
		if statErr == nil {
			if fi.Mode()&os.ModeSocket == 0 {
				return nil, errors.New("unexpected service control file")
			}
			conn, probeErr := net.DialTimeout("unix", s.socket(), time.Second)
			if conn != nil {
				conn.Close()
			}
			if !errors.Is(probeErr, syscall.ECONNREFUSED) {
				return nil, errors.New("service control still in use")
			}
			if err := os.Remove(s.socket()); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(statErr) {
			return nil, statErr
		}
	}
	return net.Listen("unix", s.socket())
}
func (s studioService) request(action, requestID string) error {
	if err := s.checkDir(); err != nil {
		return err
	}
	conn, err := net.DialTimeout("unix", s.socket(), 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(studioCheckTimeout(action) + 3*time.Second))
	if err := json.NewEncoder(conn).Encode(studioControl{s, action, requestID}); err != nil {
		return err
	}
	if inferenceAction(action) {
		var result inferenceReceipt
		if json.NewDecoder(io.LimitReader(conn, 2048)).Decode(&result) != nil || result.studioService != s || result.ClientRequestID != requestID || result.Protocol != Protocol || "test-"+result.Role != action {
			return errors.New("inference result unconfirmed; do not automatically retry")
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if action == "catalog" {
		var result catalogReceipt
		if json.NewDecoder(io.LimitReader(conn, 2048)).Decode(&result) != nil || result.studioService != s || result.Protocol != Protocol || len(result.Checks) != 2 {
			return errors.New("model catalog check unavailable")
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	var result struct {
		Status string `json:"status"`
		Boot   string `json:"boot_id"`
	}
	if json.NewDecoder(io.LimitReader(conn, 512)).Decode(&result) != nil || !validInstance(result.Boot) || (action != "status" && result.Boot != s.Boot) ||
		!(action == "status" && result.Status == "running" || action == "stop" && one(result.Status, "busy", "stopped")) {
		return errors.New("local service state unconfirmed")
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return err
	}
	if result.Status == "busy" {
		return errors.New("service has pending work")
	}
	return nil
}

func serveStudio(ctx context.Context, c Config, ln net.Listener, pin, binding string) error {
	s := studioService{c.Instance, binding, uid()}
	claim, err := claimOwner(c, nil)
	if err != nil {
		return err
	}
	listener, err := s.listen()
	if err != nil {
		claim.release()
		return err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	var stopping net.Conn
	done := make(chan struct{})
	checking := make(chan struct{}, 1)
	err = serveBound(child, c, claim.owner, ln, s.Boot, func(en *Engine) func() {
		go func() {
			defer close(done)
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				var req studioControl
				if json.NewDecoder(io.LimitReader(conn, 512)).Decode(&req) != nil || req.Instance != s.Instance || req.Binding != s.Binding || (!one(req.Action, "status", "stop", "catalog") && !inferenceAction(req.Action)) || (req.Action != "status" && req.Boot != s.Boot) {
					conn.Close()
					continue
				}
				if req.Action == "status" {
					_ = json.NewEncoder(conn).Encode(object{"status": "running", "boot_id": s.Boot})
					conn.Close()
					continue
				}
				if req.Action == "catalog" || inferenceAction(req.Action) {
					select {
					case checking <- struct{}{}:
						go func() {
							defer func() { <-checking }()
							s.serveModelCheck(child, conn, c, req.Action, req.ClientRequestID)
						}()
					default:
						conn.Close()
					}
					continue
				}
				if en.stopIfIdle() {
					stopping = conn
					cancel()
					return
				}
				_ = json.NewEncoder(conn).Encode(object{"status": "busy", "boot_id": s.Boot})
				conn.Close()
			}
		}()
		_ = json.NewEncoder(os.Stdout).Encode(object{"protocol": Protocol, "instance": c.Instance, "address": ln.Addr().String(), "fingerprint": pin, "binding": binding, "boot_id": s.Boot})
		return func() { listener.Close(); <-done }
	})
	listener.Close()
	os.Remove(s.dir())
	claim.release()
	if stopping != nil {
		defer stopping.Close()
		_ = stopping.SetWriteDeadline(time.Now().Add(time.Second))
		_ = json.NewEncoder(stopping).Encode(object{"status": "stopped", "boot_id": s.Boot})
	}
	return err
}
