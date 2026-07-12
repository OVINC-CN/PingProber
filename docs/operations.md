# 运维部署

## Linux 权限

PingProber 使用原始 ICMP Socket，需要 `CAP_NET_RAW`。建议授予最小 Capability，不要长期以 root 身份运行。

二进制部署：

```bash
sudo setcap cap_net_raw=+ep /usr/local/bin/pingprober
sudo -u pingprober /usr/local/bin/pingprober --config /etc/pingprober/config.yaml
```

更新二进制后需要重新执行 `setcap`，文件替换会丢失原 Capability。

## Docker

构建：

```bash
docker build -t pingprober:local .
```

运行：

```bash
docker run --rm \
  --cap-drop ALL \
  --cap-add NET_RAW \
  -p 9115:9115 \
  -v "$PWD/config.yaml:/etc/pingprober/config.yaml:ro" \
  pingprober:local
```

镜像使用非 root UID `65532` 和只读配置文件。

## Kubernetes

容器安全上下文至少需要：

```yaml
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
    add: ["NET_RAW"]
```

健康检查示例：

```yaml
ports:
  - name: metrics
    containerPort: 9115
livenessProbe:
  httpGet:
    path: /healthz
    port: metrics
readinessProbe:
  httpGet:
    path: /readyz
    port: metrics
```

建议使用 NetworkPolicy 仅允许 Prometheus 访问 9115 端口，因为 Source/Target 地址及 Tags 会通过指标暴露。

## 容量与周期

- 单实例最大 1,000 个目标。
- 首轮请求在一个 `interval` 内均匀错峰，避免启动时同时发包。
- 每目标每周期发送一个 Echo Request。
- `timeout` 必须小于 `interval`，建议为周期的 20%–50%。
- Prometheus `scrape_interval` 建议不大于探测周期，否则可能错过短暂恢复后的最新值。

## 健康语义

- `/healthz` 返回 200：HTTP 进程仍然存活。
- `/readyz` 返回 200：配置、Socket、Scheduler 与 HTTP Listener 已完成初始化。
- `/metrics` 中没有某个目标：目标尚未成功、最近一轮失败，或数据尚未完成下一次抓取。
- Prometheus `up == 0`：Prometheus 无法抓取 PingProber，应优先排查进程或网络。

## 常见问题

### `operation not permitted`

进程缺少 `CAP_NET_RAW`。检查二进制 Capability、容器 `cap_add` 或 Kubernetes SecurityContext。

### IPv6 Socket 启动失败

配置包含 IPv6 目标时，PingProber 会要求系统可打开 IPv6 ICMP Socket。检查节点是否禁用了 IPv6；若环境不支持，移除 IPv6 目标。

### 指标没有固定显示三位小数

内部值已四舍五入到 `0.001 ms`，Prometheus 文本编码会省略无意义的末尾零，例如 `1.200` 显示为 `1.2`。

### 连续失败日志只有一条

这是预期行为。PingProber 只记录首次失败或健康状态变化，避免周期性超时导致日志洪泛；恢复时会输出一条 Info 日志。
