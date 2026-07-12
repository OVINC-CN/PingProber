package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/OVINC-CN/PingProber/internal/app"
	"github.com/OVINC-CN/PingProber/internal/config"
	"github.com/OVINC-CN/PingProber/internal/logging"
)

func main() {
	os.Exit(run())
}

func run() int {
	logger := logging.NewStdout()
	configPath := flag.String("config", "config.yaml", "path to the YAML configuration file")
	checkConfig := flag.Bool("check-config", false, "validate the configuration and exit")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Errorf("configuration error: %v", err)
		return 1
	}
	if *checkConfig {
		logger.Infof("configuration is valid path=%s source=%s targets=%d", *configPath, cfg.Source.Name, len(cfg.Targets))
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, logger); err != nil {
		logger.Errorf("PingProber exited with error: %v", err)
		return 1
	}
	return 0
}
