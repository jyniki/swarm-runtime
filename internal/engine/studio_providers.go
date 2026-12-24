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
	file, controller, worker, classifier          string
	controllerModel, workerModel, classifierModel string
}

func (p *studioProviderFlags) register(fs *flag.FlagSet) {
	for name, dest := range map[string]*string{"providers": &p.file, "controller-model": &p.controllerModel, "worker-model": &p.workerModel, "classifier-model": &p.classifierModel, "controller-url": &p.controller, "worker-url": &p.worker, "classifier-url": &p.classifier} {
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
	endpoints := adapter.Endpoints{ControllerModel: p.controllerModel, WorkerModel: p.workerModel, ClassifierModel: p.classifierModel, Controller: p.controller, Worker: p.worker, Classifier: p.classifier}
	if p.file != "" {
		if endpoints != empty {
			return empty, errors.New("use either --providers or three provider URLs and model names")
		}
		data, err := readStudioProviders(p.file, root)
		if err != nil {
			return empty, err
		}
		if !completeEndpoints(data) || decode(data, &endpoints) != nil {
			return empty, errors.New("providers file must contain exactly three URLs and three model names")
		}
	}
	if !endpoints.ModelsConfigured() {
		return empty, errors.New("each model must be an explicit provider/model name")
	}
	if !validStudioProviders(endpoints) {
		return empty, errors.New("all three providers require an HTTPS or loopback HTTP /v1 URL without credentials")
	}
	return endpoints, nil
}

func validStudioProviders(endpoints adapter.Endpoints) bool {
	return endpoints.ModelsConfigured() && routing.ValidateEndpoint(endpoints.Controller) == nil && routing.ValidateEndpoint(endpoints.Worker) == nil && routing.ValidateEndpoint(endpoints.Classifier) == nil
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
