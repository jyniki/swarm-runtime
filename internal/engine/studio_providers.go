package engine

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"

	"github.com/jyniki/swarm-runtime/internal/routing"
	"github.com/jyniki/swarm-runtime/pkg/adapter"
)

type studioProviderFlags struct {
	file, controller, worker           string
	controllerModel, workerModel       string
	controllerProtocol, workerProtocol string
}

func (p *studioProviderFlags) register(fs *flag.FlagSet) {
	for name, dest := range map[string]*string{"controller-protocol": &p.controllerProtocol, "worker-protocol": &p.workerProtocol, "providers": &p.file, "controller-model": &p.controllerModel, "worker-model": &p.workerModel, "controller-url": &p.controller, "worker-url": &p.worker} {
		fs.Func(name, "provider source", func(value string) error {
			if *dest != "" || value == "" {
				return errors.New("expected one nonempty value")
			}
			*dest = value
			return nil
		})
	}
}

func (p studioProviderFlags) supplied() bool { return p != (studioProviderFlags{}) }

func (p studioProviderFlags) resolve(root string) (adapter.Endpoints, error) {
	var empty adapter.Endpoints
	if !p.supplied() {
		return empty, nil
	}
	endpoints := adapter.Endpoints{ControllerProtocol: p.controllerProtocol, WorkerProtocol: p.workerProtocol, ControllerModel: p.controllerModel, WorkerModel: p.workerModel, Controller: p.controller, Worker: p.worker}
	if p.file != "" {
		if endpoints != empty {
			return empty, errors.New("use either --providers or two provider URLs, models and protocols")
		}
		data, err := readStudioProviders(p.file, root)
		if err != nil {
			return empty, err
		}
		if !completeEndpoints(data) || decode(data, &endpoints) != nil {
			return empty, errors.New("providers file must contain two URLs, two models and two protocols, with optional controller_key and worker_key")
		}
	}
	if !endpoints.ModelsConfigured() {
		return empty, errors.New("each binding requires an explicit provider/model and supported protocol")
	}
	if !validStudioProviders(endpoints) {
		return empty, errors.New("provider URL must match its protocol (/v1 or DeepSeek /anthropic) without credentials")
	}
	return endpoints, nil
}

func validStudioProviders(endpoints adapter.Endpoints) bool {
	return endpoints.ModelsConfigured() && routing.ValidEndpoint(endpoints.Controller, endpoints.ControllerProtocol) && routing.ValidEndpoint(endpoints.Worker, endpoints.WorkerProtocol)
}

func readStudioProviders(path, root string) ([]byte, error) {
	const limit = 16 << 10
	invalid := errors.New("--providers requires an absolute path to a regular JSON file outside the project (maximum 16 KiB)")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return nil, invalid
	}
	parent := filepath.Dir(path)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || !outsideProject(parent, root) || !outsideProject(real, root) {
		return nil, invalid
	}
	path = filepath.Join(real, filepath.Base(path))
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > limit {
		return nil, invalid
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}
