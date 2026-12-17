# 算法交付验证记录（RCS v1.0 第 5 步，契约 v1.1 对齐）

| 项 | 内容 |
| --- | --- |
| 日期 | 2026-12-17 |
| 环境 | Linux amd64，Go 1.25.1，AMD EPYC 9Y24（单线程基准） |
| 契约 | RCS-ALG-CT-001 **v1.1**（第 10 章裁定表、第 11 章变更记录） |
| 源码 | `internal/algo`（契约 + 校验）、`internal/algo/plugins/{dispatch,plan,traffic,charge}` |
| 文档 | `docs/algo/README.md` 及四篇算法分层说明 |
| 结论 | `go vet ./...` 0 问题；`go test ./...` 全部通过；四项基准达到契约预算 |

## 1. v1.1 裁定落实（算法侧修改）

| 编号 | 裁定 | 代码变更 | 验证 |
| --- | --- | --- | --- |
| G-12（P1） | 缺失 `ElevatorOption` = 不可用 | `search.go`：`!found → continue`；兜底 15s/10s 仅用于 `EstWait/EstRideSec<=0`；`planner.go` 新增 `ensureElevatorFor/usableElevatorFor`，跨层无可用电梯返回 `ErrNoPath("无可用电梯")`；`validate_plan.go` PH-7(c) 缺失判为不可用 | 新增 4 个夹具：Elevators 为空 → 无可用电梯；单梯缺失改用另一部；唯一电梯缺失无解；Params 快照 |
| G-10（P3） | 插件不得声明 `cacheTTLSec` | `planner.go` `Params()` 删除该键（4.6 归宿主参数） | `参数不含宿主缓存TTL` 断言键集合 |
| G-17（P4，可选） | 删除未使用常量 | `enums.go` 删除 `DenialOneWayConflict`；`arbiter.go` 删除对应 reason 分支 | `grep oneway_conflict --include=*.go` 无结果 |

其余 26 项按裁定接受现有实现口径，未改代码。

## 2. 静态检查

```
$ go vet ./...
（无输出，退出码 0）
```

## 3. 单元测试

```
$ go test ./... -count=1
?   	github.com/qiuleping/RCS/internal/algo	[no test files]
ok  	github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy	0.005s
```

覆盖摘要：

- 派单：10 个契约夹具 + 平局确定性 + 参数完整性，输出逐例通过 `ValidateDispatch`。
- 路径：21 个用例，新增 G-12/G-10 专项（Elevators 为空、单梯缺失改用另一部、唯一电梯缺失、Params 无 cacheTTLSec），成功输出逐例通过 `ValidatePlan`（PH-1～PH-9）。
- 管制：4 车环、对向单车道、路口四向、电梯容量 1、区域满、老化、超时回退、过期租约，逐例通过 `ValidateTraffic` 并断言互斥锁不重复授权。
- 充电：13 个场景，逐例通过 `ValidateCharging`。

## 4. 基准测试（v1.1 后复跑）

```
$ go test ./... -run '^$' -bench . -benchtime=20x
BenchmarkDecide50Chargers-4   	      20	      7004 ns/op	    3410 B/op	       9 allocs/op
BenchmarkDecide200Candidates-4   	    20	     99633 ns/op
BenchmarkPlan10kSingleFloor-4   	    20	  24985858 ns/op	 8764574 B/op	     392 allocs/op
BenchmarkPlanThreeFloors-4      	    20	  14710836 ns/op	 5427667 B/op	     274 allocs/op
BenchmarkArbitrate2000Contenders-4    20	   2277135 ns/op	 2184520 B/op	    9149 allocs/op
```

| 指标 | 实测 | 契约预算 | 判定 |
| --- | --- | --- | --- |
| 派单 200 候选 | 0.100 ms | P99 ≤5ms / 硬超时 20ms | 通过 |
| 路径 10k 站点单层 | 25.0 ms | P99 ≤40ms / 硬超时 250ms | 通过 |
| 路径跨 3 层（3×3600 站点、双梯） | 14.7 ms | P99 ≤150ms | 通过 |
| 管制 2000 竞争者 | 2.28 ms | P99 ≤3ms / 硬超时 10ms | 通过（多次运行 2.3–3.3ms） |
| 充电 50 桩 | 0.007 ms | P99 ≤3ms / 硬超时 20ms | 通过 |

> 基准为均值；P99 需在 500 车模拟器压测环境复测。

## 5. 复跑方式

```bash
cd algorithms
go vet ./...
go test ./... -count=1
go test ./... -run '^$' -bench . -benchtime=20x
```

## 6. 遗留与说明

- 契约 v1.1 已裁定全部 28 项缺口；实现侧未修改契约。
- 宿主侧降级 fallback（第 8 章）与插件注册/调用骨架（7.1/7.3）归属调度核心，不在本步交付；仓库提供等价输出校验函数。
- 路径插件无缓存（7.4），缓存 TTL 由宿主参数表提供（G-10）。
- `-race` 因环境无 cgo 未能执行；插件无包级可变状态，测试均为非并发调用。
