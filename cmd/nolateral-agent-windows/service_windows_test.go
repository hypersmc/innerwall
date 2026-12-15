//go:build windows

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

func waitStatus(t *testing.T, status <-chan svc.Status, want svc.State) {
	t.Helper()
	select {
	case got := <-status:
		if got.State != want {
			t.Fatalf("service state = %v, want %v", got.State, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for state %v", want)
	}
}

func TestServiceStop(t *testing.T) {
	requests := make(chan svc.ChangeRequest, 1)
	status := make(chan svc.Status, 4)
	done := make(chan uint32, 1)
	h := &agentService{
		run: func(ctx context.Context, ready func()) error {
			ready()
			<-ctx.Done()
			return nil
		},
	}
	go func() {
		_, code := h.Execute(nil, requests, status)
		done <- code
	}()
	waitStatus(t, status, svc.StartPending)
	waitStatus(t, status, svc.Running)
	requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
	waitStatus(t, status, svc.Running)
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	waitStatus(t, status, svc.StopPending)
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("unexpected exit code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("service did not stop")
	}
}

func TestServiceStartupFailure(t *testing.T) {
	status := make(chan svc.Status, 4)
	failure := errors.New("test startup failure")
	reported := make(chan error, 1)
	h := &agentService{
		run: func(context.Context, func()) error { return failure },
		reportError: func(err error) { reported <- err },
	}
	specific, code := h.Execute(nil, make(chan svc.ChangeRequest), status)
	if !specific || code == 0 {
		t.Fatalf("startup failure returned %v, %d", specific, code)
	}
	waitStatus(t, status, svc.StartPending)
	select {
	case err := <-reported:
		if err != failure {
			t.Fatalf("wrong error: %v", err)
		}
	default:
		t.Fatal("startup error not reported")
	}
	select {
	case got := <-status:
		t.Fatalf("unexpected status after failed startup: %v", got)
	default:
	}
}
