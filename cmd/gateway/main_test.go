package main

import (
	"context"
	"errors"
	"net"
	nethttp "net/http"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/qianhh/ai-gateway/internal/config"
	httptransport "github.com/qianhh/ai-gateway/internal/transport/http"
)

type fakeGatewayServer struct {
	serveErr        error
	shutdownErr     error
	serveStarted    chan struct{}
	shutdownStarted chan struct{}
	releaseServe    chan struct{}
	startOnce       sync.Once
	shutdownOnce    sync.Once
}

func (s *fakeGatewayServer) Serve(net.Listener) error {
	s.startOnce.Do(func() {
		if s.serveStarted != nil {
			close(s.serveStarted)
		}
	})
	if s.releaseServe != nil {
		<-s.releaseServe
	}
	return s.serveErr
}

func (s *fakeGatewayServer) Shutdown(context.Context) error {
	s.shutdownOnce.Do(func() {
		if s.shutdownStarted != nil {
			close(s.shutdownStarted)
		}
		if s.releaseServe != nil {
			close(s.releaseServe)
		}
	})
	return s.shutdownErr
}

func testConfig() config.Config {
	return config.Config{
		Addr:                "127.0.0.1:0",
		ShutdownTimeout:     time.Second,
		MaxRequestBodyBytes: 1024,
		ReadTimeout:         time.Second,
		WriteTimeout:        time.Second,
		IdleTimeout:         time.Second,
		ReadHeaderTimeout:   time.Second,
		MaxHeaderBytes:      1024,
	}
}

func TestRunRejectsInvalidConfiguration(t *testing.T) {
	configErr := errors.New("invalid configuration")
	deps := runDependencies{
		loadConfig: func() (config.Config, error) {
			return config.Config{}, configErr
		},
	}

	err := runWithDependencies(deps)
	if !errors.Is(err, configErr) {
		t.Fatalf("runWithDependencies() error = %v, want %v", err, configErr)
	}
}

func TestRunRejectsListenerStartupFailure(t *testing.T) {
	listenErr := errors.New("address already in use")
	deps := runDependencies{
		loadConfig: func() (config.Config, error) {
			return testConfig(), nil
		},
		newServer: func(config.Config) (gatewayServer, error) {
			return &fakeGatewayServer{}, nil
		},
		listen: func(string, string) (net.Listener, error) {
			return nil, listenErr
		},
	}

	err := runWithDependencies(deps)
	if !errors.Is(err, listenErr) {
		t.Fatalf("runWithDependencies() error = %v, want listen error", err)
	}
	if got := err.Error(); got != "listen on 127.0.0.1:0: address already in use" {
		t.Fatalf("runWithDependencies() error = %q", got)
	}
}

func TestRunReturnsServingError(t *testing.T) {
	serveErr := errors.New("serve failed")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	deps := runDependencies{
		loadConfig: func() (config.Config, error) {
			return testConfig(), nil
		},
		newServer: func(config.Config) (gatewayServer, error) {
			return &fakeGatewayServer{serveErr: serveErr}, nil
		},
		listen: func(string, string) (net.Listener, error) {
			return listener, nil
		},
		signals:     make(chan os.Signal),
		withTimeout: context.WithTimeout,
	}

	err = runWithDependencies(deps)
	if !errors.Is(err, serveErr) {
		t.Fatalf("runWithDependencies() error = %v, want %v", err, serveErr)
	}
}

func TestRunGracefulShutdownSignals(t *testing.T) {
	tests := []struct {
		name   string
		signal os.Signal
	}{
		{name: "SIGINT", signal: syscall.SIGINT},
		{name: "SIGTERM", signal: syscall.SIGTERM},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()

			signals := make(chan os.Signal, 1)
			server := &fakeGatewayServer{
				serveStarted:    make(chan struct{}),
				shutdownStarted: make(chan struct{}),
				releaseServe:    make(chan struct{}),
			}
			deps := runDependencies{
				loadConfig: func() (config.Config, error) {
					return testConfig(), nil
				},
				newServer: func(config.Config) (gatewayServer, error) {
					return server, nil
				},
				listen: func(string, string) (net.Listener, error) {
					return listener, nil
				},
				signals:     signals,
				stopSignals: func() {},
				withTimeout: context.WithTimeout,
			}

			runDone := make(chan error, 1)
			go func() {
				runDone <- runWithDependencies(deps)
			}()

			select {
			case <-server.serveStarted:
			case <-time.After(time.Second):
				t.Fatal("server Serve was not called")
			}

			signals <- tt.signal

			select {
			case <-server.shutdownStarted:
			case <-time.After(time.Second):
				t.Fatal("server Shutdown was not called")
			}

			select {
			case err := <-runDone:
				if err != nil {
					t.Fatalf("runWithDependencies() error = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("runWithDependencies did not return after shutdown")
			}
		})
	}
}

func TestRunReturnsGracefulShutdownError(t *testing.T) {
	shutdownErr := errors.New("shutdown failed")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	signals := make(chan os.Signal, 1)
	server := &fakeGatewayServer{
		serveStarted:    make(chan struct{}),
		shutdownStarted: make(chan struct{}),
		releaseServe:    make(chan struct{}),
		shutdownErr:     shutdownErr,
	}
	deps := runDependencies{
		loadConfig: func() (config.Config, error) {
			return testConfig(), nil
		},
		newServer: func(config.Config) (gatewayServer, error) {
			return server, nil
		},
		listen: func(string, string) (net.Listener, error) {
			return listener, nil
		},
		signals:     signals,
		stopSignals: func() {},
		withTimeout: context.WithTimeout,
	}

	runDone := make(chan error, 1)
	go func() {
		runDone <- runWithDependencies(deps)
	}()

	select {
	case <-server.serveStarted:
	case <-time.After(time.Second):
		t.Fatal("server Serve was not called")
	}
	signals <- syscall.SIGTERM

	select {
	case err := <-runDone:
		if !errors.Is(err, shutdownErr) {
			t.Fatalf("runWithDependencies() error = %v, want %v", err, shutdownErr)
		}
		if got := err.Error(); got != "graceful shutdown: shutdown failed" {
			t.Fatalf("runWithDependencies() error = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithDependencies did not return after shutdown failure")
	}
}

func TestRunStartsLocalServerAndStopsIt(t *testing.T) {
	listenerCreated := make(chan struct{})
	signals := make(chan os.Signal, 1)
	var actualListener net.Listener
	cfg := testConfig()
	cfg.Addr = "127.0.0.1:0"

	deps := runDependencies{
		loadConfig: func() (config.Config, error) {
			return cfg, nil
		},
		newServer: func(cfg config.Config) (gatewayServer, error) {
			return httptransport.NewServerWithConfig(cfg), nil
		},
		listen: func(network, address string) (net.Listener, error) {
			listener, err := net.Listen(network, address)
			if err == nil {
				actualListener = listener
				close(listenerCreated)
			}
			return listener, err
		},
		signals:      signals,
		stopSignals:  func() {},
		withTimeout:  context.WithTimeout,
		logListening: func(string) {},
	}

	runDone := make(chan error, 1)
	go func() {
		runDone <- runWithDependencies(deps)
	}()

	select {
	case <-listenerCreated:
	case <-time.After(time.Second):
		t.Fatal("local listener was not created")
	}

	resp, err := nethttp.Get("http://" + actualListener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != nethttp.StatusOK {
		t.Fatalf("health status = %d, want %d", resp.StatusCode, nethttp.StatusOK)
	}

	signals <- syscall.SIGTERM

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("runWithDependencies() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("runWithDependencies did not stop local server")
	}
}
