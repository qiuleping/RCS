# RCS 调度系统

面向跨楼层、多区域、多场景、多车型、多地图的大规模多移动机器人调度系统。
本仓库当前落地 **v1.0 第 5 步：四类调度算法插件**（任务分配、路径规划、交通管制、充电策略）。

技术约束：后端 Golang、前端 Vue、数据库 PostgreSQL、缓存 Redis。当前提交只包含后端算法包，无第三方依赖。

## 已实现

| 算法 | 插件 | 包 |
| --- | --- | --- |
| 任务分配（派单） | `dispatch-nearest@1.0.0`、`dispatch-least-tasks@1.0.0` | `internal/algo/plugins/dispatch/{nearest,leasttasks}` |
| 路径规划 | `plan-hierarchical-astar@1.0.0`（分层 A* + 电梯选择） | `internal/algo/plugins/plan/hierarchical` |
| 交通管制 | `traffic-priority-fifo@1.0.0`（优先级 + FIFO + 老化 + 死锁解除） | `internal/algo/plugins/traffic/defaultpolicy` |
| 充电策略 | `charge-threshold@1.0.0`（三段阈值 + 最近可用桩） | `internal/algo/plugins/charge/threshold` |

公共契约、枚举与宿主侧校验（DH/PH/TH/CH）在 `internal/algo`。

## 快速开始

```bash
go vet ./...
go test ./... -count=1
go test ./... -run '^$' -bench . -benchtime=20x
```

基准（Go 1.25.1，AMD EPYC 9Y24 单线程）：派单 200 候选 ≈0.10ms；路径 10k 站点 ≈25ms、跨 3 层 ≈15ms；管制 2000 竞争者 ≈2.3ms；充电 50 桩 ≈0.007ms。

## 文档

- [算法实现总览与契约缺口](docs/algo/README.md)
- [派单](docs/algo/dispatch.md)
- [路径规划](docs/algo/path-planning.md)
- [交通管制](docs/algo/traffic.md)
- [充电策略](docs/algo/charging.md)

上游契约：`algorithm-contracts.md`（RCS-ALG-CT-001 v1.1）。28 项缺口已由架构师裁定，其中 G-12（电梯缺失=不可用）、G-10（插件不声明 cacheTTLSec）与 G-17 常量清理已落实到代码；实现未修改契约。

## 边界

- 插件是纯函数：不访问数据库/缓存/网络，不修改入参，不保留引用，不起 goroutine。
- 硬约束过滤（车型、令牌、区域准入、队列上限、离线、安全线）由宿主负责，插件在候选集内做优化。
- 插件不直接生效：决策由调度核心写入世界态/任务状态/资源占用。
- 路径缓存、插件注册与降级、指标采集由宿主实现；本仓库提供可校验的输出与参考校验函数。
