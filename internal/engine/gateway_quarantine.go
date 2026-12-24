package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

var errGatewayBlocked = errors.New("Magpie check pending or failed; run swarmctl gateway-check --configured")

func gatewayBlockPath() string { return filepath.Join(home(), "gateway.blocked") }

func gatewayDispatchAllowed() error {
	if _, err := os.Lstat(gatewayBlockPath()); os.IsNotExist(err) {
		return nil
	}
	return errGatewayBlocked
}

func beginGatewayCheck(ctx context.Context) (*os.File, string) {
	if _, err := config(); err != nil {
		return nil, "configuration_unavailable"
	}
	f, err := os.OpenFile(filepath.Join(home(), "gateway.check.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, "gateway_state_unavailable"
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, "gateway_check_in_progress"
		}
		return nil, "gateway_state_unavailable"
	}
	if ctx.Err() != nil {
		f.Close()
		return nil, "cancelled"
	}
	if err = atomicFile(gatewayBlockPath(), []byte("blocked\n")); err != nil {
		f.Close()
		return nil, "gateway_state_unavailable"
	}
	return f, ""
}
