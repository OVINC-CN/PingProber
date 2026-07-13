<div align="center">
  <br>
  <img src="assets/logo.png" alt="PingProber logo" width="80">
  <h1>PingProber</h1>
  <p>轻量、生产可用的 Prometheus ICMP 延迟探测器。</p>

  <p>
    <a href="https://github.com/OVINC-CN/PingProber/actions/workflows/ci.yml"><img src="https://github.com/OVINC-CN/PingProber/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
    <a href="https://github.com/OVINC-CN/PingProber/releases"><img src="https://img.shields.io/github/v/release/OVINC-CN/PingProber" alt="Release"></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/OVINC-CN/PingProber" alt="License"></a>
    <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go" alt="Go 1.26">
    <img src="https://img.shields.io/badge/platform-Linux-FCC624?logo=linux&logoColor=black" alt="Linux">
  </p>

  <p><a href="README.md">English</a> · <strong>简体中文</strong></p>
</div>

PingProber 按固定周期探测配置中的 IPv4 和 IPv6 地址，并通过 Prometheus `/metrics` 接口暴露最近一次成功探测的往返延迟。它专注于在 Linux 主机上提供简单、可预测的部署体验。

## 功能特性

- IPv4 与 IPv6 ICMP Echo 探测
- 每个协议族共享一个原始 ICMP Socket
- 逻辑 Source 与每个 Target 均支持静态标签
- 在 `interval - timeout` 窗口内错峰调度
- 同一目标不会并发探测
- 唯一业务指标 `pingprober_latency_ms`
- 配置严格校验、健康检查和优雅退出

## 安装

安装脚本支持使用 systemd 的 Linux `amd64` 和 `arm64` 系统，需要 root 权限、`curl` 与 `sha256sum`。

安装最新稳定版：

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash
```

安装指定的稳定版或预发布版本：

```bash
curl -fsSL https://raw.githubusercontent.com/OVINC-CN/PingProber/main/support-files/install.sh | sudo bash -s -- v1.2.3
```

安装脚本会：

- 下载对应的 GitHub Release 并校验 SHA-256；
- 将二进制安装到 `/usr/local/bin/pingprober`；
- 首次安装时创建 `/etc/pingprober/config.yaml`；
- 升级时保留并校验已有配置；
- 安装、启用并启动 `pingprober.service`。

安装完成后检查服务：

```bash
sudo systemctl status pingprober
sudo journalctl -u pingprober -f
```

## 配置

通过脚本安装时编辑 `/etc/pingprober/config.yaml`；从源码运行时可以复制 [`config.example.yaml`](config.example.yaml)：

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
| `source.name` | 是 | — | UTF-8 逻辑来源标识，最长 128 字节，不允许控制字符 |
| `source.tags` | 否 | `{}` | Source 静态标签，最多 16 个 Key |
| `probe.interval` | 是 | — | 每个目标两次探测开始时间的间隔；首次探测在 `interval - timeout` 窗口内均匀错峰 |
| `probe.timeout` | 否 | `3s` | 单次探测超时，必须小于 `interval` |
| `targets[].address` | 是 | — | IPv4/IPv6 单播地址，不支持域名；IPv6 链路本地地址需包含 `%接口` Zone |
| `targets[].tags` | 否 | `{}` | Target 静态标签，全体目标最多使用 16 个不同 Key |

配置最多包含 1,000 个唯一目标，单个 Tag Value 最长 256 字节。YAML 未知字段、重复地址、组播或未指定地址、非法 Tag Key 和多个 YAML 文档都会导致校验失败。

`source` 是逻辑标识，不会绑定 ICMP 的本地出口 IP；实际出口由操作系统路由表决定。

修改后先校验配置再重启服务：

```bash
sudo /usr/local/bin/pingprober --config /etc/pingprober/config.yaml --check-config
sudo systemctl restart pingprober
```

## HTTP 接口

PingProber 默认监听 `:9115`：

| 接口 | 用途 |
| --- | --- |
| `GET /metrics` | Prometheus 指标 |
| `GET /healthz` | 进程健康检查 |
| `GET /readyz` | 就绪检查 |

## Prometheus

PingProber 使用独立 Registry，只暴露一个业务指标：

```text
# HELP pingprober_latency_ms Latest successful ICMP round-trip latency in milliseconds.
# TYPE pingprober_latency_ms gauge
pingprober_latency_ms{ip_version="4",source="prober-shanghai-a",source_dc="shanghai-a",source_region="cn-east",target="10.0.0.1",target_dc="beijing-a",target_env="prod"} 12.346
```

- 单位为毫秒，数值四舍五入到 `0.001 ms`。
- Source Tags 映射为 `source_<key>`，Target Tags 映射为 `target_<key>`。
- 首次成功前不创建目标序列。
- 目标超时或发送失败时删除序列，后续成功时重新创建。

抓取配置示例：

```yaml
scrape_configs:
  - job_name: pingprober
    scrape_interval: 10s
    static_configs:
      - targets: ["pingprober:9115"]
```

查询示例：

```promql
pingprober_latency_ms{source_dc="shanghai-a", target_dc="beijing-a"}
```

检查 exporter 可抓取时，已知目标是否缺少延迟数据：

```promql
absent(pingprober_latency_ms{target="10.0.0.1"})
and on() (up{job="pingprober"} == 1)
```

## 从源码构建

要求：Go 1.26、Linux，以及使用原始 ICMP Socket 的权限。

```bash
GOTOOLCHAIN=local go build -o bin/pingprober ./cmd/pingprober
cp config.example.yaml config.yaml
./bin/pingprober --config ./config.yaml --check-config
sudo setcap cap_net_raw=+ep ./bin/pingprober
./bin/pingprober --config ./config.yaml
```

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

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now pingprober
```

## 许可证

PingProber 使用 [MIT License](LICENSE)。
