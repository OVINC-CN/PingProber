package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/OVINC-CN/PingProber/internal/config"
	"github.com/OVINC-CN/PingProber/internal/logging"
	"github.com/OVINC-CN/PingProber/internal/metrics"
	"github.com/OVINC-CN/PingProber/internal/prober"
)

type targetState uint8

const (
	stateUnknown targetState = iota
	stateHealthy
	stateUnhealthy
)

// Scheduler runs one serial probe loop per target. Shared socket access and
// reply dispatch are delegated to Engine.
type Scheduler struct {
	config  *config.Config
	engine  *prober.Engine
	metrics *metrics.Collector
	logger  logging.Logger
}

func New(cfg *config.Config, engine *prober.Engine, collector *metrics.Collector, logger logging.Logger) *Scheduler {
	return &Scheduler{
		config:  cfg,
		engine:  engine,
		metrics: collector,
		logger:  logger,
	}
}

// Run blocks until the context is canceled and all target loops stop.
func (s *Scheduler) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Add(len(s.config.Targets))
	staggerWindow := s.config.Probe.Interval.Duration - s.config.Probe.Timeout.Duration
	for index := range s.config.Targets {
		target := s.config.Targets[index]
		stagger := time.Duration(index) * staggerWindow / time.Duration(len(s.config.Targets))
		go func() {
			defer workers.Done()
			s.runTarget(ctx, target, stagger)
		}()
	}
	workers.Wait()
}

func (s *Scheduler) runTarget(ctx context.Context, target config.TargetConfig, stagger time.Duration) {
	if !wait(ctx, stagger) {
		return
	}

	state := stateUnknown
	for {
		startedAt := time.Now()
		rtt, err := s.engine.Probe(ctx, target.Addr(), s.config.Probe.Timeout.Duration)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, prober.ErrClosed) || ctx.Err() != nil {
				return
			}
			s.metrics.Delete(target.Address)
			if state != stateUnhealthy {
				s.logger.Warnf("ICMP probe failed target=%s error=%v", target.Address, err)
			}
			state = stateUnhealthy
		} else {
			s.metrics.Observe(target.Address, rtt)
			if state == stateUnhealthy {
				s.logger.Infof("ICMP probe recovered target=%s", target.Address)
			}
			state = stateHealthy
		}

		untilNextProbe := s.config.Probe.Interval.Duration - time.Since(startedAt)
		if !wait(ctx, untilNextProbe) {
			return
		}
	}
}

func wait(ctx context.Context, duration time.Duration) bool {
	if duration <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
