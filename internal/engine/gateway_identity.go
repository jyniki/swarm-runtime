package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type gatewayProcess struct {
	Running                  bool
	PID                      int
	Started                  time.Time
	Addr, URL, Version, Role string
}

func parseGatewayProcess(raw []byte, endpoint, version string) gatewayProcess {
	var p gatewayProcess
	u, err := url.Parse(endpoint)
	if err != nil || json.Unmarshal(raw, &p) != nil || !p.Running || p.PID <= 1 || p.Started.IsZero() || p.Addr != u.Host || p.URL != u.Scheme+"://"+u.Host || !gatewayVersion.MatchString(version) || "magpie "+p.Version != version || !one(p.Role, "app", "tray", "web", "serve", "tui") {
		return gatewayProcess{}
	}
	return p
}

type gatewayIdentity struct {
	Process               gatewayProcess
	Instance, Policy, CLI string
}

func gatewayCLIHash() string {
	path, err := exec.LookPath("magpie")
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 512<<20 {
		return ""
	}
	hash := sha256.New()
	if n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1)); err != nil || n != info.Size() {
		return ""
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func configuredGateway(ctx context.Context) (gatewayIdentity, string) {
	c, err := config()
	if err != nil {
		return gatewayIdentity{}, "configuration_unavailable"
	}
	sub, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli := gatewayCLIHash()
	if cli == "" {
		return gatewayIdentity{}, "gateway_identity_unavailable"
	}
	routes, _, err := probeRoutes(sub, c)
	if err != nil || routes.Fingerprint == "" {
		return gatewayIdentity{}, "routing_unavailable"
	}
	u, err := url.Parse(c.Magpie)
	if err != nil {
		return gatewayIdentity{}, "configuration_unavailable"
	}
	raw, err := magpieRead(sub, c, "status", "--json", "--addr", u.Host)
	process := parseGatewayProcess(raw, c.Magpie, routes.Version)
	if err != nil || process == (gatewayProcess{}) || sub.Err() != nil {
		return gatewayIdentity{}, "gateway_identity_unavailable"
	}
	return gatewayIdentity{process, c.Instance, routes.Fingerprint, cli}, ""
}

func (id gatewayIdentity) matches(report *gatewayReport) bool {
	for _, sample := range report.Rows {
		if strings.TrimPrefix(sample.Gateway, "magpie ") != id.Process.Version {
			return false
		}
	}
	return true
}
