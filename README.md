# PingProber

PingProber 是一个面向 Linux 的轻量级 ICMP 延迟探测器。它按固定周期探测配置中的 IPv4/IPv6 地址，并通过 Prometheus `/metrics` 接口暴露最近一次成功探测的往返延迟。

## 功能

- IPv4 与 IPv6 ICMP Echo 探测
- 每个协议族共享一个原始 ICMP Socket
- 单一逻辑 Source，以及 Source/Target 双侧静态 Tags
- 目标错峰调度，同一目标不会并发探测
- 唯一业务指标 `pingprober_latency_ms`
- 配置严格校验、健康检查和优雅退出
- 可替换 Logger 接口，当前日志输出到 stdout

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

启动：

```bash
sudo setcap cap_net_raw=+ep ./bin/pingprober
./bin/pingprober --config ./config.yaml
```

配置中的 `server.listen` 默认为 `:9115`。启动后可访问：

- `GET /metrics`
- `GET /healthz`
- `GET /readyz`

## systemd 部署

生产环境建议通过 systemd 以非 root 用户运行，并由 systemd 仅向进程授予 `CAP_NET_RAW`。

创建服务用户并安装文件：

```bash
sudo useradd --system --home-dir /var/lib/pingprober --create-home \
  --shell /usr/sbin/nologin pingprober
sudo install -D -m 0755 ./bin/pingprober /usr/local/bin/pingprober
sudo install -D -m 0640 config.example.yaml /etc/pingprober/config.yaml
sudo chown root:pingprober /etc/pingprober/config.yaml
sudo -u pingprober /usr/local/bin/pingprober \
  --config /etc/pingprober/config.yaml --check-config
```

创建 `/etc/systemd/system/pingprober.service`：

```ini
[Unit]
Description=PingProber ICMP latency exporter
Documentation=https://github.com/OVINC-CN/PingProber
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User=pingprober
Group=pingprober
ExecStart=/usr/local/bin/pingprober --config /etc/pingprober/config.yaml
Restart=on-failure
RestartSec=5s

AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
NoNewPrivileges=true

ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
LockPersonality=true
RestrictRealtime=true
RestrictAddressFamilies=AF_INET AF_INET6
UMask=0027
LimitNOFILE=4096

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

修改配置后先执行 `--check-config`，再运行 `sudo systemctl restart pingprober`。升级二进制时无需执行 `setcap`，Capability 由 systemd Unit 在每次启动时授予。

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

字段说明：

| 字段 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `server.listen` | 否 | `:9115` | HTTP 监听地址，端口范围为 1–65535 |
| `source.name` | 是 | - | UTF-8 逻辑来源标识，最长 128 字节，不允许控制字符 |
| `source.tags` | 否 | `{}` | Source 静态 Tags，最多 16 个 Key |
| `probe.interval` | 是 | - | 每个目标两次探测开始时间的间隔 |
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

## 日志

日志写入 stdout，格式示例：

```text
2026/07/12 10:00:00.123456 [INFO] PingProber started source=prober-shanghai-a targets=2 listen=:9115
2026/07/12 10:00:03.123456 [WARN] ICMP probe failed target=10.0.0.1 error=icmp probe timed out
2026/07/12 10:00:10.123456 [INFO] ICMP probe recovered target=10.0.0.1
```

探测失败只在首次失败或状态变化时记录，连续失败不会每周期刷屏。业务模块依赖 `Logger` 接口，后续可以替换日志实现。

## 工程结构

```text
cmd/pingprober       CLI 与进程入口
internal/config      YAML 解码与严格校验
internal/prober      共享 ICMP Socket 与回复匹配
internal/scheduler   目标调度和健康状态转换
internal/metrics     Prometheus 延迟指标
internal/httpserver  Metrics 与健康检查 HTTP 服务
internal/logging     可替换 Logger 契约
internal/app         生命周期编排与优雅退出
```

更详细的实现与部署说明：

- [架构设计](docs/architecture.md)
- [运维部署](docs/operations.md)

## 发布

Tag 与 Release 由发布工作流一次性创建，不要提前手动创建或推送 Tag。在 GitHub 的 **Actions → release → Run workflow** 中选择要发布的分支并输入版本号，例如 `v1.0.0`。

也可以使用 GitHub CLI 触发：

```bash
gh workflow run release.yml --ref main -f version=v1.0.0
```

工作流会对所选分支的当前提交执行静态校验，构建 Linux amd64/arm64 二进制并生成 `SHA256SUMS`。全部资产准备完成后，工作流会在该提交上同时创建 Tag 和带 Release Notes 的 GitHub Release，兼容 GitHub Immutable Releases。支持稳定版本（如 `v1.0.0`）和预发布版本（如 `v1.1.0-rc.1`）；预发布版本会创建 Pre-release。

## 当前限制

- 只支持 IP 字面量，不解析域名。
- 每个进程只有一个逻辑 Source。
- Source 不支持绑定指定本地 IP。
- 配置变更需要重启，不支持热更新。
- 每周期只发送一个 Echo Request，不在进程内计算丢包率。
- `/metrics` 不提供应用层鉴权，应在网络层限制访问。
