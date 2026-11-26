// Package lambdaweb runs an http.Handler as an AWS Lambda Web Function.
//
// Lambda Web Functions only support the nodejs24.x runtime. The index.js
// in this repo execve()s into a Go binary named bootstrap, replacing node
// before its runtime interface client tells Lambda the function is ready.
// This package takes over that job: it listens on
// $AWS_LAMBDA_HTTP_ENDPOINT, signals readiness to the runtime API and
// shuts down gracefully on SIGTERM.
//
// When not running in Lambda it listens on DefaultLocalAddr and skips the
// readiness signal, so the same binary can be run locally.
package lambdaweb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	DefaultLocalAddr = "127.0.0.1:3000"

	// Lambda gives us ~1s after SIGTERM before the environment is killed.
	DefaultShutdownTimeout = 900 * time.Millisecond

	RequestIDHeader = "lambda-web-request-id"

	readyPath = "/2025-09-01/ready"
)

type Server struct {
	Handler http.Handler

	// Addr overrides $AWS_LAMBDA_HTTP_ENDPOINT and DefaultLocalAddr.
	Addr string

	ShutdownTimeout time.Duration
}

// ListenAndServe serves h until SIGTERM or SIGINT. It returns nil after
// a graceful shutdown.
func ListenAndServe(h http.Handler) error {
	s := &Server{Handler: h}
	return s.Run(context.Background())
}

// Run serves s.Handler until ctx is done or the process receives SIGTERM
// or SIGINT. It returns nil after a graceful shutdown.
func (s *Server) Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	addr := s.Addr
	if addr == "" {
		addr = os.Getenv("AWS_LAMBDA_HTTP_ENDPOINT")
	}
	if addr == "" {
		addr = DefaultLocalAddr
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := &http.Server{Handler: s.Handler}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	if runtimeAPI := os.Getenv("AWS_LAMBDA_RUNTIME_API"); runtimeAPI != "" {
		err = signalReady(ctx, runtimeAPI)
		if err != nil {
			srv.Close()
			return fmt.Errorf("signal ready: %w", err)
		}
	}

	slog.Info("lambdaweb_ready", "addr", ln.Addr().String())

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	slog.Info("lambdaweb_shutdown")

	timeout := s.ShutdownTimeout
	if timeout == 0 {
		timeout = DefaultShutdownTimeout
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	err = srv.Shutdown(shutdownCtx)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// RequestID returns the Lambda Web request id for r, or "" when not
// running in Lambda.
func RequestID(r *http.Request) string {
	return r.Header.Get(RequestIDHeader)
}

func signalReady(ctx context.Context, runtimeAPI string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+runtimeAPI+readyPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("ready returned status %d", resp.StatusCode)
	}
	return nil
}
