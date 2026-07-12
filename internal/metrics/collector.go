package metrics

import (
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/OVINC-CN/PingProber/internal/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const metricName = "pingprober_latency_ms"

// Collector owns the service's isolated Prometheus registry. It deliberately
// registers only the latency gauge, excluding default Go and process metrics.
type Collector struct {
	latency      *prometheus.GaugeVec
	registry     *prometheus.Registry
	targetLabels map[string][]string
}

func New(cfg *config.Config) *Collector {
	sourceKeys := sortedKeys(cfg.Source.Tags)
	targetKeys := unionTargetKeys(cfg.Targets)

	labelNames := make([]string, 0, 3+len(sourceKeys)+len(targetKeys))
	labelNames = append(labelNames, "source")
	for _, key := range sourceKeys {
		labelNames = append(labelNames, "source_"+key)
	}
	labelNames = append(labelNames, "target")
	for _, key := range targetKeys {
		labelNames = append(labelNames, "target_"+key)
	}
	labelNames = append(labelNames, "ip_version")

	latency := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: metricName,
		Help: "Latest successful ICMP round-trip latency in milliseconds.",
	}, labelNames)
	registry := prometheus.NewRegistry()
	registry.MustRegister(latency)

	targetLabels := make(map[string][]string, len(cfg.Targets))
	for _, target := range cfg.Targets {
		values := make([]string, 0, len(labelNames))
		values = append(values, cfg.Source.Name)
		for _, key := range sourceKeys {
			values = append(values, cfg.Source.Tags[key])
		}
		values = append(values, target.Address)
		for _, key := range targetKeys {
			values = append(values, target.Tags[key])
		}
		ipVersion := "6"
		if target.Addr().Is4() {
			ipVersion = "4"
		}
		values = append(values, ipVersion)
		targetLabels[target.Address] = values
	}

	return &Collector{
		latency:      latency,
		registry:     registry,
		targetLabels: targetLabels,
	}
}

// Observe publishes the latest successful RTT rounded to 0.001 milliseconds.
func (c *Collector) Observe(target string, rtt time.Duration) {
	labels, ok := c.targetLabels[target]
	if !ok {
		return
	}
	milliseconds := float64(rtt.Nanoseconds()) / float64(time.Millisecond)
	milliseconds = math.Round(milliseconds*1000) / 1000
	c.latency.WithLabelValues(labels...).Set(milliseconds)
}

// Delete removes a failed target's series from the next metrics scrape.
func (c *Collector) Delete(target string) {
	labels, ok := c.targetLabels[target]
	if !ok {
		return
	}
	c.latency.DeleteLabelValues(labels...)
}

func (c *Collector) Handler() http.Handler {
	return promhttp.HandlerFor(c.registry, promhttp.HandlerOpts{})
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func unionTargetKeys(targets []config.TargetConfig) []string {
	set := make(map[string]struct{})
	for _, target := range targets {
		for key := range target.Tags {
			set[key] = struct{}{}
		}
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
