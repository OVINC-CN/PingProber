# 架构设计

## 设计目标

PingProber 将配置、网络 I/O、调度、指标和服务生命周期拆分为独立模块。内部模块通过明确的构造函数组装，只有进程入口决定退出，避免业务代码直接调用 `os.Exit` 或全局日志函数。

## 模块职责

| 模块 | 职责 | 不负责 |
| --- | --- | --- |
| `config` | 严格解析、默认值和配置约束 | 文件监听、热更新 |
| `prober` | Socket 生命周期、请求编码、回复匹配、RTT | 调度、指标和重试策略 |
| `scheduler` | 错峰、周期、目标状态变化 | ICMP 协议解析、HTTP |
| `metrics` | 标签确定、舍入、发布/删除时间序列 | 探测与可用性判断 |
| `httpserver` | HTTP 超时、路由、健康状态 | 应用生命周期决策 |
| `logging` | 稳定日志接口与 stdout 实现 | 进程退出 |
| `app` | 模块组装、信号传播和关闭顺序 | 具体协议逻辑 |

## 探测流程

1. 配置模块解析并规范化目标地址，计算固定的 Source/Target 标签集合。
2. Prober 按已配置的协议族分别打开一个共享原始 Socket，只接受 Echo Reply 类型，并启动接收循环。
3. Scheduler 为每个目标启动一个串行循环，首轮在一个探测周期内均匀错峰。
4. 每次探测分配全局序列号和 16 字节随机 nonce，在发送前登记待处理请求。
5. 接收循环校验 ICMP 类型、Echo ID、序列号、来源地址和 nonce，再将 RTT 返回对应目标。
6. 成功时将 RTT 换算为毫秒并四舍五入到三位小数；失败时删除目标指标。

一个目标的下一轮探测以本轮开始时间为基准。由于 `timeout < interval`，同一目标不会产生重叠请求。

## 并发与资源边界

- IPv4 与 IPv6 Socket 相互独立，同协议族的所有目标共享连接。
- 待处理请求 Map 由互斥锁保护；Prometheus GaugeVec 本身支持并发更新和删除。
- 每个目标最多存在一个待处理请求，因此 1,000 个目标最多产生约 1,000 个等待协程和请求记录。
- ICMP 序列号只有 16 位；分配时会跳过仍在使用的序列号，nonce 进一步防止陈旧或伪造回复被误匹配。
- 目标 Tag Key 的并集在启动时固定，缺失值填充为空字符串，保证所有指标描述拥有相同标签集合。

## 失败语义

- 探测超时或发送失败：删除目标序列，仅在首次失败或状态切换时输出 Warn 日志。
- 后续探测恢复：重新创建序列，并输出一条 Info 日志。
- Socket 无法初始化：启动失败。
- Socket 接收循环出现不可恢复错误：应用标记 Not Ready 并触发全局关闭。
- HTTP 监听或服务出现不可恢复错误：触发全局关闭。

指标缺失不是独立的可用性信号。Prometheus 查询必须结合抓取目标的 `up` 指标区分“远端目标失败”和“PingProber 不可抓取”。

## 生命周期

启动顺序：配置校验 → ICMP Socket → HTTP Listener → Scheduler → Ready。

关闭顺序：Not Ready → 取消 Scheduler → HTTP 优雅关闭 → 等待目标循环 → 关闭 ICMP Socket。

所有组件共享 Context 取消信号。HTTP 关闭最大等待 10 秒，底层包返回错误而不直接退出进程。

## Logger 边界

业务模块仅依赖：

```go
type Logger interface {
    Infof(format string, args ...any)
    Warnf(format string, args ...any)
    Errorf(format string, args ...any)
}
```

当前实现使用 `log.Logger` 写入 stdout。未来替换结构化日志实现时，只需提供此接口并在入口注入，无需修改探测、调度或 HTTP 逻辑。
