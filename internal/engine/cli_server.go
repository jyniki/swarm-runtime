package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jyniki/swarm-runtime/internal/auth"
)

func serve(ctx context.Context, c Config, owner coordinatorOwner) error {
	if !strings.HasPrefix(address(), "127.0.0.1:") {
		return errors.New("invalid local bind address")
	}
	ln, e := net.Listen("tcp4", address())
	if e != nil {
		return e
	}
	defer ln.Close()
	return serveBound(ctx, c, owner, ln, uid(), nil)
}
func serveBound(ctx context.Context, c Config, owner coordinatorOwner, ln net.Listener, boot string, ready func(*Engine) func()) error {
	tok, e := os.ReadFile(tokenFile())
	if e != nil {
		return e
	}
	token := strings.TrimSpace(string(tok))
	if auth.Instance(token) != c.Instance || len(token) < 32 || !strings.HasPrefix(address(), "127.0.0.1:") {
		return errors.New("invalid local token or bind address")
	}
	en, e := engine(c)
	if e != nil {
		return e
	}
	defer en.store.close()
	en.coordinator = coordinatorBoot{Owner: owner.Owner, Generation: owner.Generation, BootID: boot}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { en.loop(sub); close(done) }()
	srv := &http.Server{Handler: en.api(token), ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return sub }}
	exit := make(chan error, 1)
	go func() { exit <- srv.Serve(ln) }()
	if ready != nil {
		defer ready(en)()
	}
	fmt.Fprintln(os.Stderr, "swarmd", Version, "listening", ln.Addr())
	select {
	case <-ctx.Done():
	case e = <-exit:
	}
	cancel()
	srv.Close()
	<-done
	return e
}
