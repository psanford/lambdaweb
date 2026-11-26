package lambdaweb

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestRunSignalsReadyAndServes(t *testing.T) {
	addr := freeAddr(t)

	ready := make(chan struct{})
	runtimeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != readyPath {
			t.Errorf("unexpected runtime api request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}

		// The server must be accepting connections before we report ready.
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Errorf("server not listening when ready was signaled: %s", err)
		} else {
			conn.Close()
		}

		close(ready)
	}))
	defer runtimeAPI.Close()

	t.Setenv("AWS_LAMBDA_RUNTIME_API", strings.TrimPrefix(runtimeAPI.URL, "http://"))
	t.Setenv("AWS_LAMBDA_HTTP_ENDPOINT", addr)

	s := &Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "hi "+RequestID(r))
		}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErr := make(chan error, 1)
	go func() {
		runErr <- s.Run(ctx)
	}()

	select {
	case <-ready:
	case err := <-runErr:
		t.Fatalf("Run exited before ready: %s", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ready")
	}

	req, err := http.NewRequest("GET", "http://"+addr+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(RequestIDHeader, "abc123")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hi abc123" {
		t.Fatalf("got body %q", body)
	}

	cancel()

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run returned error after shutdown: %s", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shutdown")
	}
}

func TestRunReadyFailure(t *testing.T) {
	runtimeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer runtimeAPI.Close()

	t.Setenv("AWS_LAMBDA_RUNTIME_API", strings.TrimPrefix(runtimeAPI.URL, "http://"))

	s := &Server{
		Addr:    freeAddr(t),
		Handler: http.NotFoundHandler(),
	}

	err := s.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected ready failure, got %v", err)
	}
}

func TestRunLocalWithoutRuntimeAPI(t *testing.T) {
	t.Setenv("AWS_LAMBDA_RUNTIME_API", "")
	addr := freeAddr(t)

	s := &Server{
		Addr:    addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }),
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- s.Run(ctx)
	}()

	var resp *http.Response
	var err error
	for i := 0; i < 50; i++ {
		resp, err = http.Get("http://" + addr + "/")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	cancel()
	err = <-runErr
	if err != nil {
		t.Fatalf("Run returned error: %s", err)
	}
}
