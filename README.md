# PingProber

[English](README.md) | [简体中文](README.zh-CN.md)

PingProber is a lightweight ICMP latency prober for Linux. It probes the configured IPv4 and IPv6 addresses at a fixed interval and exposes the latest successful round-trip latency through a Prometheus `/metrics` endpoint.

## Features

- IPv4 and IPv6 ICMP Echo probing
- One shared raw ICMP socket per address family
- A single logical source with static tags on both sources and targets
- Staggered target scheduling within the `interval - timeout` window, with no concurrent probes to the same target
- A single application metric: `pingprober_latency_ms`
- Strict configuration validation, health checks, and graceful shutdown

## Automated installation

The installer requires Linux with systemd, root privileges, and an `amd64` or `arm64` CPU. It downloads the latest stable GitHub Release by default, verifies its SHA-256 checksum, installs the binary and configuration, and enables and starts the systemd service.

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash
```

To install a specific stable or prerelease version:

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash -s -- v1.2.3
```

The installer places the binary at `/usr/local/bin/pingprober` and creates `/etc/pingprober/config.yaml` from the matching release's example configuration on the first installation. Existing configuration is validated and preserved during upgrades.

## Quick start

Requirements:

- Go 1.26
- A Linux runtime environment
- `CAP_NET_RAW` for the process

Build:

```bash
GOTOOLCHAIN=local go build -o bin/pingprober ./cmd/pingprober
```

Copy and validate the configuration:

```bash
cp config.example.yaml config.yaml
./bin/pingprober --config ./config.yaml --check-config
```

Start the service manually:

```bash
sudo setcap cap_net_raw=+ep ./bin/pingprober
./bin/pingprober --config ./config.yaml
```

`server.listen` defaults to `:9115`. Once PingProber is running, the following endpoints are available:

- `GET /metrics`
- `GET /healthz`
- `GET /readyz`

## Manual systemd deployment

Create `/etc/systemd/system/pingprober.service`:

```ini
[Unit]
Description=PingProber ICMP latency exporter
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/pingprober --config /etc/pingprober/config.yaml
Restart=always
RestartSec=5
User=root
Group=root
StandardOutput=journal
StandardError=journal
SyslogIdentifier=node-exporter

[Install]
WantedBy=multi-user.target
```

Reload systemd and start PingProber:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now pingprober
sudo systemctl status pingprober
```

Standard output is sent to journald automatically:

```bash
sudo journalctl -u pingprober -f
```

## Configuration

```yaml
server:
  listen: ":9115"

source:
  name: "prober-shanghai-a"
  tags:
    dc: "shanghai-a"
    region: "cn-east"

probe:
  interval: 10s
  timeout: 3s

targets:
  - address: "10.0.0.1"
    tags:
      dc: "beijing-a"
      env: "prod"

  - address: "2001:db8::10"
    tags:
      dc: "singapore-a"
      env: "prod"
```

| Field | Required | Default | Description |
| --- | --- | --- | --- |
| `server.listen` | No | `:9115` | HTTP listen address; the port must be between 1 and 65535 |
| `source.name` | Yes | - | Logical UTF-8 source identifier, up to 128 bytes with no control characters |
| `source.tags` | No | `{}` | Static source tags, with up to 16 keys |
| `probe.interval` | Yes | - | Interval between the start of two probes to each target; initial probes are evenly staggered within the `interval - timeout` window |
| `probe.timeout` | No | `3s` | Timeout for one probe; it must be shorter than `interval` |
| `targets[].address` | Yes | - | IPv4 or IPv6 unicast address; hostnames are unsupported, and an IPv6 link-local address must include its `%interface` zone |
| `targets[].tags` | No | `{}` | Static target tags, with up to 16 distinct keys across all targets |

A configuration can contain up to 1,000 unique targets, and each tag value can contain up to 256 bytes. Unknown YAML fields, duplicate addresses, multicast or unspecified addresses, invalid tag keys, and multiple YAML documents cause startup to fail.

`source` is a logical identifier and does not bind ICMP traffic to a local source IP. The operating system routing table determines the actual outbound address.

## Prometheus metric

PingProber uses an isolated registry and registers only one application metric:

```text
# HELP pingprober_latency_ms Latest successful ICMP round-trip latency in milliseconds.
# TYPE pingprober_latency_ms gauge
pingprober_latency_ms{ip_version="4",source="prober-shanghai-a",source_dc="shanghai-a",source_region="cn-east",target="10.0.0.1",target_dc="beijing-a",target_env="prod"} 12.346
```

- Values are measured in milliseconds.
- Values are rounded to `0.001 ms`. Prometheus text encoding does not preserve trailing zeros, so `1.200` may be displayed as `1.2`.
- Source tags become `source_<key>` labels, and target tags become `target_<key>` labels.
- A target series is not created until its first successful probe.
- A timeout or send failure immediately deletes the series. A later successful probe recreates it.

Example scrape configuration:

```yaml
scrape_configs:
  - job_name: pingprober
    scrape_interval: 10s
    static_configs:
      - targets: ["pingprober:9115"]
```

Query latency:

```promql
pingprober_latency_ms{source_dc="shanghai-a", target_dc="beijing-a"}
```

Check whether a known target has no latency data:

```promql
absent(pingprober_latency_ms{target="10.0.0.1"})
and on() (up{job="pingprober"} == 1)
```

A missing latency series can mean that the target has not succeeded yet, its current probe failed, or Prometheus could not scrape the service. Always check it together with the automatically generated Prometheus `up` metric to determine whether the service itself is reachable.
