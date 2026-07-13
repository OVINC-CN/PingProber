# PingProber

[English](README.md) | [简体中文](README.zh-CN.md)

PingProber 是一个面向 Linux 的轻量级 ICMP 延迟探测器。它按固定周期探测配置中的 IPv4/IPv6 地址，并通过 Prometheus `/metrics` 接口暴露最近一次成功探测的往返延迟。

## 功能

- IPv4 与 IPv6 ICMP Echo 探测
- 每个协议族共享一个原始 ICMP Socket
- 单一逻辑 Source，以及 Source/Target 双侧静态 Tags
- 目标在 `interval - timeout` 窗口内错峰调度，同一目标不会并发探测
- 唯一业务指标 `pingprober_latency_ms`
- 配置严格校验、健康检查和优雅退出

## 自动安装

安装脚本要求 Linux、systemd、root 权限以及 `amd64` 或 `arm64` CPU。脚本默认下载最新的 GitHub 稳定版 Release，校验 SHA-256 后安装二进制和配置，并启用和启动 systemd 服务。

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash
```

安装指定的稳定版或预发布版本：

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash -s -- v1.2.3
```

安装脚本将二进制放置到 `/usr/local/bin/pingprober`。首次安装时，它会使用对应 Release 的示例配置创建 `/etc/pingprober/config.yaml`；升级时会校验并保留已有配置。

## 快速开始

要求：

- Go 1.26
- Linux 运行环境
- 进程拥有 `CAP_NET_RAW`

构建：

```bash
GOTOOLCHAIN=local go build -o bin/pingprober ./cmd/pingprober
```

复制并检查配置：

```bash
cp config.example.yaml config.yaml
./bin/pingprober --config ./config.yaml --check-config
```

手动启动：

```bash
sudo setcap cap_net_raw=+ep ./bin/pingprober
./bin/pingprober --config ./config.yaml
```

配置中的 `server.listen` 默认为 `:9115`。启动后可访问：

- `GET /metrics`
- `GET /healthz`
- `GET /readyz`

## 手动部署 systemd

创建 `/etc/systemd/system/pingprober.service`：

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

加载并启动：

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now pingprober
sudo systemctl status pingprober
```

日志由 stdout 自动进入 journald：

```bash
sudo journalctl -u pingprober -f
```

## 配置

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

| 字段 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `server.listen` | 否 | `:9115` | HTTP 监听地址，端口范围为 1–65535 |
| `source.name` | 是 | - | UTF-8 逻辑来源标识，最长 128 字节，不允许控制字符 |
| `source.tags` | 否 | `{}` | Source 静态 Tags，最多 16 个 Key |
| `probe.interval` | 是 | - | 每个目标两次探测开始时间的间隔；首次探测在 `interval - timeout` 窗口内均匀错峰 |
| `probe.timeout` | 否 | `3s` | 单次探测超时，必须小于 `interval` |
| `targets[].address` | 是 | - | IPv4/IPv6 单播地址，不支持域名；IPv6 链路本地地址需包含 `%接口` Zone |
| `targets[].tags` | 否 | `{}` | Target 静态 Tags，全体目标最多使用 16 个不同 Key |

配置最多包含 1,000 个唯一目标，单个 Tag Value 最长 256 字节。YAML 未知字段、重复地址、组播/未指定地址、非法 Tag Key 和多个 YAML 文档都会导致启动失败。

`source` 是逻辑标识，不会绑定 ICMP 的本地出口 IP；实际出口由操作系统路由表决定。

## Prometheus 指标

PingProber 使用独立 Registry，只注册一个业务指标：

```text
# HELP pingprober_latency_ms Latest successful ICMP round-trip latency in milliseconds.
# TYPE pingprober_latency_ms gauge
pingprober_latency_ms{ip_version="4",source="prober-shanghai-a",source_dc="shanghai-a",source_region="cn-east",target="10.0.0.1",target_dc="beijing-a",target_env="prod"} 12.346
```

- 单位为毫秒。
- 数值四舍五入到 `0.001 ms`；Prometheus 文本编码不会强制补零，因此 `1.200` 可能显示为 `1.2`。
- Source Tags 映射为 `source_<key>`，Target Tags 映射为 `target_<key>`。
- 首次成功前不创建目标序列。
- 目标超时或发送失败时立即删除序列；后续成功时重新创建。

抓取配置示例：

```yaml
scrape_configs:
  - job_name: pingprober
    scrape_interval: 10s
    static_configs:
      - targets: ["pingprober:9115"]
```

查询延迟：

```promql
pingprober_latency_ms{source_dc="shanghai-a", target_dc="beijing-a"}
```

检查已知目标是否缺少延迟数据：

```promql
absent(pingprober_latency_ms{target="10.0.0.1"})
and on() (up{job="pingprober"} == 1)
```

延迟序列缺失可能表示目标尚未成功、当前探测失败，或 Prometheus 没有抓取到服务。必须结合 Prometheus 自动生成的 `up` 指标判断服务本身是否可抓取。
