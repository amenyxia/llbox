package svc

import (
	"sync"

	"github.com/kardianos/service"
)

// Program is what the service manager (or an interactive terminal) runs.
type Program struct {
	// Start must not block; it launches the server and returns.
	Start func() error
	// Stop shuts the server down. It is called at most once.
	Stop func() error
}

type runner struct {
	p    Program
	once sync.Once
	err  error
}

func (r *runner) Start(service.Service) error {
	if r.p.Start == nil {
		return nil
	}
	return r.p.Start()
}

func (r *runner) Stop(service.Service) error {
	r.once.Do(func() {
		if r.p.Stop != nil {
			r.err = r.p.Stop()
		}
	})
	return r.err
}

// Run executes p under the service manager when launched by it (the Windows
// SCM handshake is required there), and otherwise interactively until
// SIGINT/SIGTERM. Stop is called exactly once.
func Run(p Program) error {
	s, err := service.New(&runner{p: p}, &service.Config{Name: ServiceName})
	if err != nil {
		return err
	}
	return s.Run()
}

// Interactive reports whether the process runs in a terminal/session rather
// than under a service manager.
func Interactive() bool { return service.Interactive() }
