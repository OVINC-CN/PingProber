package app

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/OVINC-CN/PingProber/internal/config"
	"github.com/OVINC-CN/PingProber/internal/httpserver"
	"github.com/OVINC-CN/PingProber/internal/logging"
	"github.com/OVINC-CN/PingProber/internal/metrics"
	"github.com/OVINC-CN/PingProber/internal/prober"
	"github.com/OVINC-CN/PingProber/internal/scheduler"
)

const shutdownTimeout = 10 * time.Second

// Run assembles the service and blocks until the parent context is canceled or
// a fatal socket/HTTP error occurs.
func Run(ctx context.Context, cfg *config.Config, logger logging.Logger) error {
	collector := metrics.New(cfg)
	targetAddresses := make([]netip.Addr, 0, len(cfg.Targets))
	for _, target := range cfg.Targets {
		targetAddresses = append(targetAddresses, target.Addr())
	}
	engine, err := prober.Open(targetAddresses, logger)
	if err != nil {
		return err
	}

	server := httpserver.New(cfg.Server.Listen, collector.Handler(), logger)
	if err := server.Start(); err != nil {
		_ = engine.Close()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	runner := scheduler.New(cfg, engine, collector, logger)
	runnerDone := make(chan struct{})
	go func() {
		defer close(runnerDone)
		runner.Run(runCtx)
	}()

	server.SetReady(true)
	logger.Infof("PingProber started source=%s targets=%d listen=%s", cfg.Source.Name, len(cfg.Targets), cfg.Server.Listen)

	var runErr error
	select {
	case <-ctx.Done():
	case err := <-engine.Errors():
		runErr = fmt.Errorf("icmp engine failure: %w", err)
	case err := <-server.Errors():
		runErr = fmt.Errorf("http server failure: %w", err)
	}

	server.SetReady(false)
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()

	serverErr := server.Shutdown(shutdownCtx)
	<-runnerDone
	engineErr := engine.Close()
	logger.Infof("PingProber stopped")

	return errors.Join(runErr, serverErr, engineErr)
}
