package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/qianhh/ai-gateway/internal/auth"
	"github.com/qianhh/ai-gateway/internal/config"
	httptransport "github.com/qianhh/ai-gateway/internal/transport/http"
)

type gatewayServer interface {
	Serve(net.Listener) error
	Shutdown(context.Context) error
}

type runDependencies struct {
	loadConfig   func() (config.Config, error)
	newServer    func(config.Config) (gatewayServer, error)
	listen       func(string, string) (net.Listener, error)
	signals      <-chan os.Signal
	stopSignals  func()
	withTimeout  func(context.Context, time.Duration) (context.Context, context.CancelFunc)
	logListening func(string)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	deps := runDependencies{
		loadConfig: config.Load,
		newServer: func(cfg config.Config) (gatewayServer, error) {
			var adminAuthenticator *auth.OIDCAuthenticator
			if cfg.OIDCIssuer != "" {
				var err error
				adminAuthenticator, err = auth.NewOIDCAuthenticator(cfg)
				if err != nil {
					return nil, err
				}
			}
			return httptransport.NewServerWithAdminServices(cfg, nil, nil, nil, adminAuthenticator, nil), nil
		},
		listen:      net.Listen,
		signals:     stop,
		stopSignals: func() { signal.Stop(stop) },
		withTimeout: context.WithTimeout,
		logListening: func(addr string) {
			log.Printf("gateway listening on %s", addr)
		},
	}
	return runWithDependencies(deps)
}

func runWithDependencies(deps runDependencies) error {
	cfg, err := deps.loadConfig()
	if err != nil {
		return err
	}

	s, err := deps.newServer(cfg)
	if err != nil {
		return fmt.Errorf("configure gateway server: %w", err)
	}
	listener, err := deps.listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}

	if deps.stopSignals != nil {
		defer deps.stopSignals()
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.Serve(listener)
	}()

	if deps.logListening != nil {
		deps.logListening(cfg.Addr)
	}

	select {
	case err := <-serveErr:
		if err != nil {
			return err
		}
		return nil
	case <-deps.signals:
		withTimeout := deps.withTimeout
		if withTimeout == nil {
			withTimeout = context.WithTimeout
		}
		ctx, cancel := withTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		return nil
	}
}
