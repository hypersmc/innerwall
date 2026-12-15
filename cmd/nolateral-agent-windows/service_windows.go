//go:build windows

package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

const serviceName = "NoLateralAgent"

type eventWriter struct {
	log *eventlog.Log
}

func (w eventWriter) Write(p []byte) (int, error) {
	if err := w.log.Info(1, strings.TrimSpace(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func runService(args []string) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		return fmt.Errorf("service must be started by the Windows Service Control Manager; use daemon for interactive testing")
	}
	el, err := eventlog.Open(serviceName)
	if err != nil {
		return fmt.Errorf("opening event source %s: %w", serviceName, err)
	}
	defer el.Close()
	log := slog.New(slog.NewTextHandler(eventWriter{log: el}, nil))
	h := &agentService{
		run: func(ctx context.Context, ready func()) error {
			return runDaemonWithLogger(ctx, args, log, ready)
		},
		reportError: func(err error) { _ = el.Error(1, err.Error()) },
	}
	return svc.Run(serviceName, h)
}

type agentService struct {
	run         func(context.Context, func()) error
	reportError func(error)
}

func (s *agentService) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	status := svc.Status{State: svc.StartPending, WaitHint: 10000}
	changes <- status
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.run(ctx, func() { ready <- struct{}{} })
	}()
	stopping := false
	for {
		select {
		case <-ready:
			if !stopping {
				status = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
				changes <- status
			}
		case err := <-done:
			if err != nil {
				if s.reportError != nil {
					s.reportError(err)
				}
				return true, 1
			}
			return false, 0
		case req, ok := <-requests:
			if !ok {
				requests = nil
				cancel()
				stopping = true
				status = svc.Status{State: svc.StopPending, WaitHint: 10000}
				changes <- status
				continue
			}
			switch req.Cmd {
			case svc.Interrogate:
				changes <- status
			case svc.Stop, svc.Shutdown:
				if !stopping {
					stopping = true
					status = svc.Status{State: svc.StopPending, WaitHint: 10000}
					changes <- status
					cancel()
				}
			}
		}
	}
}
