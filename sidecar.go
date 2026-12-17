package main

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The nested gateway owns the swarm group. It only has a loopback upstream;
// existing Magpie agents, keys and route groups remain untouched.
func startPolicy(ctx context.Context, c *Config) (func(), error) {
	if c.Policy == nil {
		return func() {}, nil
	}
	policy := c.Policy
	if gateway(*c) != nil || c.Group != "group/swarm-auto" || len(policy.Models) == 0 || policy.Classifier == "" {
		return nil, errors.New("invalid sidecar configuration")
	}
	if os.Getenv("SWARM_MAGPIE_KEY") != "" {
		return nil, errors.New("authenticated gateways require preconfigured group; disable sidecar")
	}
	temp, e := os.MkdirTemp(home(), "routing-")
	if e != nil {
		return nil, e
	}
	var proc *exec.Cmd
	cleanup := func() {
		if proc != nil && proc.Process != nil {
			_ = proc.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- proc.Wait() }()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				proc.Process.Kill()
				<-done
			}
		}
		os.RemoveAll(temp)
	}
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	addr := listener.Addr().String()
	listener.Close()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + temp, "XDG_CONFIG_HOME=" + temp + "/cfg", "MAGPIE_NO_ACCOUNTS=1", "MAGPIE_ADDR=" + addr, "NO_PROXY=127.0.0.1,localhost", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1"}
	run := func(args ...string) (string, error) {
		sub, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		b, e := execute(sub, temp, env, nil, append([]string{"magpie"}, args...)...)
		return string(b), e
	}
	s, e := run("groups")
	_, se := os.Stat(filepath.Join(temp, "cfg", "magpie"))
	if e != nil || se != nil || !strings.Contains(s, "no routing groups") {
		return nil, errors.New("could not verify isolated Magpie config")
	}
	if !one(policy.Classifier, policy.Models...) {
		return nil, errors.New("classifier must be in models")
	}
	var group []string
	for _, m := range policy.Models {
		if strings.ContainsAny(m, ", \n\t") || m == "" || strings.HasPrefix(m, "group/") {
			return nil, errors.New("expected individual model IDs")
		}
		group = append(group, "gateway/"+m)
		test := *c
		test.Group = m
		if doctor(ctx, test)["route_available"] != true {
			return nil, fmt.Errorf("upstream model unavailable: %s", m)
		}
	}
	cmds := [][]string{{"provider", "add", "gateway", "url=" + c.Magpie, "key=local", "list=off", "models=" + strings.Join(policy.Models, ",")}, {"group", "add", "swarm-auto", "models=" + strings.Join(group, ","), "routing=order", "stays=turn"}, {"group", "set", "swarm-auto", "effort=auto", "classifier=gateway/" + policy.Classifier}}
	for _, r := range policy.Rules {
		if !one(r.Model, policy.Models...) || r.Intent == "" {
			return nil, errors.New("invalid intent rule")
		}
		cmds = append(cmds, []string{"group", "rule", "add", "swarm-auto", "intent=" + r.Intent, "use=gateway/" + r.Model})
	}
	for _, args := range cmds {
		if _, e := run(args...); e != nil {
			return nil, fmt.Errorf("magpie %s: %w", args[0], e)
		}
	}
	proc = exec.Command("magpie", "serve")
	proc.Env = env
	proc.Dir = temp
	if e = proc.Start(); e != nil {
		return nil, e
	}
	for range 40 {
		if _, e = run("healthcheck", "--addr", addr); e == nil {
			c.Magpie = "http://" + addr + "/v1"
			c.sidecarEnv = env
			ok = true
			return cleanup, nil
		}
		time.Sleep(75 * time.Millisecond)
	}
	return nil, errors.New("Magpie sidecar did not start")
}

// Never infer a model from the group name. Only use unambiguous request ids.
func enrich(c Config, rows []Route) {
	if len(c.sidecarEnv) == 0 {
		return
	}
	sub, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	b, e := execute(sub, home(), c.sidecarEnv, nil, "magpie", "usage", "--csv", "--last", "2h")
	if e != nil {
		return
	}
	data, e := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if e != nil || len(data) < 2 {
		return
	}
	keys := map[string]int{}
	for j, k := range data[0] {
		keys[k] = j
	}
	for _, k := range []string{"requested_model", "request_id", "response_id", "served_model", "model", "effort", "agent", "cost_usd"} {
		if _, ok := keys[k]; !ok {
			return
		}
	}
	for i, r := range rows {
		var matched []string
		for _, d := range data[1:] {
			if d[keys["requested_model"]] != r.Model {
				continue
			}
			if r.Response != "" && r.Response == d[keys["response_id"]] || r.Request != "" && r.Request == d[keys["request_id"]] {
				if matched != nil {
					matched = nil
					break
				}
				matched = d
			}
		}
		if matched != nil {
			v := matched[keys["served_model"]]
			if v == "" {
				v = matched[keys["model"]]
			}
			if v != "" {
				rows[i].Served = v
			}
			if effort := matched[keys["effort"]]; effort != "" {
				rows[i].Sent = effort
			}
			rows[i].Estimate, _ = strconv.ParseFloat(matched[keys["cost_usd"]], 64)
		}
	}
}
