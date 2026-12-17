# RCS v1.0 算法分支回归测试报告（internal/algo）— v1.3 复测

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ALG-TR-003 |
| 版本 | v3.0（v1.3 契约对齐复测 / ALG-009、ALG-012 关闭验证） |
| 日期 | 2026-12-17 |
| 测试对象 | 分支 `fix/algo-test-regression`，commit `57e9034`（57e9034f80fab7ff2f9c429ebcd837ce2de23848），基线 `b365558` |
| 历史报告 | RCS-ALG-TR-001（v1.0，c79beac）、RCS-ALG-TR-002（v2.0，b365558） |
| 判定基线 | 共享 handoff `algorithm-contracts.md` **RCS-ALG-CT-001 v1.4**（含 v1.2/v1.3 变更记录：白名单、PH-10、7.4 双层内存口径） |
| 仓库文档基线 | 仓库内 `docs/algorithm-contracts.md` 仍为 **v1.1**（未同步 v1.2～v1.4），见 6.3 |
| 测试范围 | `internal/algo` 契约/校验/宿主/fallback、5 个插件；本轮重点 ALG-009、ALG-012、v1.3 白名单/三元组/PH-10、ALG-001～008 回归 |
| 环境 | Linux 6.18.5 x86_64，Go 1.25.1（GOMAXPROCS=4），Intel Xeon Platinum 8582C，5 vCPU（共享云容器），无 gcc（`-race` 不可用） |
| 结论 | **通过**。ALG-009 管制预热 P99 0.83～1.41ms（目标 ≤3ms）、冷启动 1.23～1.44ms；ALG-012 单次分配最大 448KiB（≤1MiB）、累计分配均在预算内；v1.3 白名单/三元组/PH-10 全部落地；ALG-001～008 无回归。遗留 1 项 P2 集成风险（输出复用生命周期未入契约）与 2 项 P3，均不阻塞本轮验收 |

---

## 1. 结论摘要

1. **ALG-009（管制 P99）已关闭**：2000 竞争者预热后 P99 五轮 **0.834 / 0.932 / 0.948 / 1.099 / 1.406 ms**（均值 p50 0.550～0.577ms），冷启动首调 **1.225～1.444ms**，均远低于 3ms 目标与 10ms 硬超时；较 v2.0（预热 P99 中位 3.36ms、p50 1.2ms）再降约 70%。1000 次调用期间 **GC 次数为 0**，上一轮"GC assist 拖尾"已消除。
2. **ALG-012（内存）已关闭**：单次分配上限实测/核算最大 **448KiB**（A* 状态块 4096×112B），管制最大 375KiB（`lockBuf` 8000×48B），Go map 索引单次增长实测 ≤53.8KiB；累计分配 5.66MiB（10k 单层，预算 12MiB）、3.13MiB（跨 3 层，预算 8MiB）、45～113KiB（管制，预算 4MiB）、0.06MiB（派单）/0.003MiB（充电）（预算 1MiB）**全部达标**。已附 `-benchmem`、`-memprofile` 与代码常量核算三类证据。
3. **v1.3 契约项全部落地**：4.3 白名单 5 值（移除 `no_path`、补回 `detour_over_limit`、新增 `same_station`）与实现一致；`same_station` 按 `(mapId,stationId,floorId)` 三元组判等（同名站不同楼层不算同站）；PH-10 的"≥1 条 + 白名单 + 同站单段零边 + 非全同不得含 same_station + detour_over_limit 三键 Detail"七类反例全部被拦截。
4. **无回归**：go vet / go build / go test 全绿（**52 个 Test 函数 / 100 个用例，0 失败**）；ALG-001～008 的独立探针逐项复跑通过；派单/路径/充电预算保持达标。
5. 遗留 3 项**非阻塞**问题，见第 6 章：输出复用生命周期未入契约（P2 集成风险）、`Plugin{}` 零值 panic（P3）、仓库契约文档未同步 v1.4（P3）。

### 1.1 ALG-001～ALG-013 当前状态

| 编号 | 级别 | v2.0 状态 | 本轮状态 | 依据 |
| --- | --- | --- | --- | --- |
| ALG-001 | P1 | 通过 | **通过（回归）** | 探针：不服务目标层的梯被跳过，改选 EL-1 且过 `ValidatePlan`；全不服务→`无可用电梯` |
| ALG-002 | P2 | 通过 | **通过（回归）** | queue + `interruptible=true`，`ValidateCharging` 通过 |
| ALG-003 | P2 | 通过 | **通过（回归）** | 同批释放锁不再授权 + 校验器返回 `[TH-9]` |
| ALG-004 | P2 | 通过 | **通过（回归）** | Policy=5000/Params=30000 → 5000；Params=1200 → 1200 |
| ALG-005 | P2 | 通过 | **通过（回归）** | halls-only / inside-only fallback 均 2 段合法 |
| ALG-006 | P2 | 通过 | **通过（回归）** | fallback TH-8/TH-9 合规，均过 `ValidateTraffic` |
| ALG-007 | P2 | 通过 | **通过（回归）** | 名称错误/未注册均记录 `plugin_not_found` |
| ALG-008 | P2 | 通过 | **通过（回归）** | 插件 cost=32.96µs，非 0 |
| ALG-009 | P2 | **未通过** | **通过** | 预热 P99 0.834～1.406ms；冷启动 1.225～1.444ms |
| ALG-010 | P3 | 通过 | **通过（回归）** | 空 Reasons/未知 code（含已移除的 `no_path`）/未知 Denial/CH-8 均被拒 |
| ALG-011 | P3 | 通过 | **通过（增强）** | 同站改为 `same_station` 单段零边，三元组判等，PH-10 结构校验 |
| ALG-012 | P3 | 未闭合 | **通过** | 单对象 ≤448KiB；累计 5.66/3.13/0.045~0.11/0.06MiB 达标；附 pprof 证据 |
| ALG-013 | P4 | 通过 | **通过（回归）** | Params 9 项无 `maxExpansions`；`retry_after` 白名单；Budget 生效；fallback §8 公式 |

---

## 2. 环境、命令与原始结果

### 2.1 环境

| 项 | 值 |
| --- | --- |
| OS / Go | Linux 6.18.5 x86_64；go1.25.1 linux/amd64 |
| CPU | Intel Xeon Platinum 8582C，5 vCPU（共享），`GOMAXPROCS`=4，背景负载 loadavg≈0.7 |
| CGO | 关闭；无 gcc，`-race` 不可执行 |
| 仓库 | `/workspace/RCS-5392sit0`，`fix/algo-test-regression` @ 57e9034（origin 已同步） |
| 探针目录 | `/tmp/algo-probe`（57e9034 副本 + `internal/probe` 独立探针），**未修改被测仓库实现代码** |

### 2.2 命令

```bash
go vet ./... && go build ./...
go test ./internal/algo/... -count=1 -v
go test ./... -count=1
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem
# 分配证据
go test .../hierarchical -bench BenchmarkPlan10kSingleFloor -benchtime=20x -memprofile=/tmp/plan10k.mem -memprofilerate=1
go tool pprof -sample_index=alloc_space -list stateID /tmp/plan10k.mem
# 独立探针
go test ./internal/probe/ -run 'TestProbe' -count=1 -v
```

### 2.3 原始结果

```text
$ go vet ./...      # 无输出，退出码 0
$ go build ./...    # 无输出，退出码 0
$ go test ./internal/algo/... -count=1
ok  	github.com/qiuleping/RCS/internal/algo	0.012s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks	0.008s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest	0.005s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical	0.011s
ok  	github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy	0.005s
$ go test ./... -count=1   # 33 包：10 ok、23 no test files、0 失败
```

| 包 | RUN | 顶层 PASS |
| --- | --- | --- |
| `internal/algo` | 28 | 20 |
| `plugins/charge/threshold` | 16 | 13 |
| `plugins/dispatch/nearest` | 13 | 3 |
| `plugins/dispatch/leasttasks` | 2 | 2 |
| `plugins/plan/hierarchical` | 30 | 3 |
| `plugins/traffic/defaultpolicy` | 11 | 11 |
| **合计** | **100** | **52** |

`--- FAIL` 计数 0。v1.3 新增用例：`TestValidatePlanPH10`（5 子用例）、`TestPlanFixtures/{同站路径输出_same_station, 同名站不同楼层不算同站, 绕行超限输出_detour_over_limit}`、两个包的 `TestSingleAllocationBound`。

---

## 3. ALG-009 管制 P99 复测（冷启动 / 预热）

方法：2000 竞争者（每车独占 1 站点锁，两人共享同一锁键，优先级 3 档均匀，`WaitedMs` 0～4999），预热固定调用 10 次后连续采样；冷启动在**独立进程**内只调用 1 次。

### 3.1 冷启动（5 个独立进程，各 1 次首调）

```text
COLD traffic first-call=1.444ms / 1.375ms / 1.297ms / 1.225ms / 1.293ms
```

| 样本 | 1 | 2 | 3 | 4 | 5 | 目标 | 判定 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 首调耗时 | 1.444ms | 1.375ms | 1.297ms | 1.225ms | 1.293ms | ≤3ms | **通过 5/5** |

### 3.2 预热后（n=1000 × 5 轮）

```text
LONG n=1000 p50=0.568ms p90=0.606ms p95=0.664ms p99=0.948ms p99.9=1.735ms max=1.735ms numGC=0
LONG n=1000 p50=0.577ms p90=0.731ms p95=0.818ms p99=1.099ms p99.9=2.173ms max=2.173ms numGC=0
LONG n=1000 p50=0.564ms p90=0.765ms p95=0.831ms p99=1.406ms p99.9=2.638ms max=2.638ms numGC=0
LONG n=1000 p50=0.562ms p90=0.605ms p95=0.637ms p99=0.834ms p99.9=1.066ms max=1.066ms numGC=0
LONG n=1000 p50=0.550ms p90=0.588ms p95=0.623ms p99=0.932ms p99.9=1.169ms max=1.169ms numGC=0
```

| 轮次 | p50 | p95 | p99 | p99.9 | max | numGC | 判定 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | 0.568 | 0.664 | **0.948** | 1.735 | 1.735 | 0 | 通过 |
| 2 | 0.577 | 0.818 | **1.099** | 2.173 | 2.173 | 0 | 通过 |
| 3 | 0.564 | 0.831 | **1.406** | 2.638 | 2.638 | 0 | 通过 |
| 4 | 0.562 | 0.637 | **0.834** | 1.066 | 1.066 | 0 | 通过 |
| 5 | 0.550 | 0.623 | **0.932** | 1.169 | 1.169 | 0 | 通过 |
| 目标 | — | — | **≤3ms** | — | — | — | **5/5 通过** |

n=300 交叉验证（3 轮）：p99 = 1.041 / 1.064 / 1.188 ms，max ≤2.24ms。

### 3.3 与历史对比

| 版本 | 均值/次 | allocs/op | B/op | 预热 P99 | 冷启动 |
| --- | --- | --- | --- | --- | --- |
| c79beac（v1.0） | 2.90～3.36ms | 9,150 | 2.18MB | 4.91～6.17ms | 未测（算法侧记录首轮 4.07ms） |
| b365558（v1.2） | 1.05～1.14ms | 1,064 | 1.23MB | 2.77～3.64ms | 1.24～2.40ms |
| **57e9034（v1.3）** | **0.61～0.74ms** | **9～13** | **46～115KB** | **0.83～1.41ms** | **1.23～1.44ms** |

尾部消失的原因：稳态分配降至约 1KB/次，1000 次调用 **0 次 GC**，调用方 goroutine 不再承担 GC assist；`slices.SortStableFunc`、锁键整数化与 2 槽环形工作区共同降低了单次 CPU（0.57～0.61ms/次）。

---

## 4. ALG-012 内存证据（单对象 ≤1MiB + 累计预算）

### 4.1 单对象上限（契约 7.4-1，硬，P1 判据）

| 分配点 | 单次上限 | 核算依据 |
| --- | --- | --- |
| A* 状态块 `stateChunks` | **448.0 KiB** | `make([]stateRec, 4096)`，`sizeof(stateRec)=112B` → 458,752B |
| A* 路径步块 `appendStepChunk` | 128.0 KiB | 2048 × `sizeof(pathStep)=64B` |
| A* 开放集 `queueChunk` | 96.0 KiB | 4096 × `sizeof(item)=24B` |
| 管制 `grants` | 125.0 KiB | 2000 × `sizeof(Grant)=64B` |
| 管制 `denials` | 171.9 KiB | 2000 × `sizeof(Denial)=88B` |
| 管制 `lockBuf`/`releaseBuf` | **375.0 KiB** | 8000 × `sizeof(LockRef)=48B`（2000 车 × 4 锁） |
| 管制 `owners` 切片头 | 187.5 KiB | 8000 × 24B |
| map 索引（`ids`/`hcache`/`floorCache`/`bearCache`） | **≤53.8 KiB/次** | Go 1.25 实测：逐条插入 3 万条 `map[string]float64`，`TotalAlloc` 单次增量最大 55,104B（第 26,268 条时），说明 map 扩容按小块分配而非一次性大表 |

```text
stateChunk(4096×stateRec)    =  458752 B ( 448.0 KiB)
stepChunk(2048×pathStep)     =  131072 B ( 128.0 KiB)
queueChunk(4096×item)        =   98304 B (  96.0 KiB)
grants(2000×Grant)           =  128000 B ( 125.0 KiB)
denials(2000×Denial)         =  176000 B ( 171.9 KiB)
lockBuf(8000×LockRef)        =  384000 B ( 375.0 KiB)
map[string]float64 n=30000：最大单次分配(TotalAlloc 增量) 55104 B (53.8 KiB)，出现在插入第 26268 条
```

`-memprofile`（`-memprofilerate=1`）交叉验证：

```text
$ go tool pprof -sample_index=alloc_space -list stateID /tmp/plan10k.mem
   16.77MB    16.77MB    271:	s.ids[station] = id              # map 分块增长（1357 次）
   30.19MB    30.19MB    274:		s.stateChunks = append(..., make([]stateRec, stateChunkSize))
# 138 次对象分配 / 20 轮 = 6.9 次/轮；其中 69 次为 4096×112B 状态块（69×458,752B ≈ 30.2MiB），
# 其余 69 次为 stateChunks 切片自身扩容（各 24B 量级）：单块恒为 448KiB
```

高密度压力验证（100×100 网格 + 对角边 ≈ 2.96 万边，且隔离终点迫使 A* 穷尽连通分量）：

```text
BenchmarkProbeDenseExhaust-4   2   37324866 ns/op   7143096 B/op   454 allocs/op
# pprof: bearCache 行 8.86MB / 2 轮；单次分配仍为 map 小块（≤54KiB），未出现 >1MiB 对象
```

**判定：单对象上限满足（最大 448KiB，占 1MiB 的 43.75%）。**

> 说明：算法侧自带的 `TestSingleAllocationBound` 仅核算 3 个切片的 `sizeof×n`，未覆盖 map 索引；本报告补测 map 增长与高密度穷尽场景，结论一致。

### 4.2 累计分配预算（契约 7.4-2，P2 判据，超预算不降级）

| 算法 | 场景 | 预算 | 实测 `B/op` | 折算 | 判定 |
| --- | --- | --- | --- | --- | --- |
| 派单 | 200 候选 | ≤1MiB | 60,300 | 0.06MiB | 通过 |
| 路径 | 10k 单层 | ≤12MiB | 5,931,837 | 5.66MiB | 通过（v1.2 为 8.36MiB） |
| 路径 | 跨 3 层 | ≤8MiB | 3,282,648 | 3.13MiB | 通过（v1.2 为 5.18MiB） |
| 管制 | 2000 竞争者 | ≤4MiB | 115,188（20x 含首轮填充）/ 46,344（50x） | 0.04～0.11MiB | 通过（v1.2 为 2.08MiB） |
| 充电 | 单车 ≤50 桩 | ≤1MiB | 3,394 | 0.003MiB | 通过 |
| 充电 | 批量 ≤50 车 | ≤4MiB | 未启用批量接口 | — | 不适用（宿主逐车调用） |

---

## 5. v1.3 白名单 / 三元组 / PH-10 与回归

### 5.1 白名单（契约 4.3，5 值）

```text
v1.3 白名单 PASS: 5 值合法，no_path/未知名被拒
```

| 检查 | 结果 |
| --- | --- |
| `road_class_preferred` / `detour_congestion` / `detour_over_limit` / `elevator_low_wait` / `same_station` | 全部 `ValidPlanReason=true` |
| `no_path`（v1.3 移除） | 被拒（`false`） |
| 任意未知名 | 被拒 |
| 常量值 | `same_station` / `detour_over_limit` 与契约一致 |

### 5.2 `same_station` 结构与三元组判等

```text
插件同站 PASS: {Code:same_station Message:起点与终点相同，无需移动}
fallback 同站 PASS
三元组判等 PASS: floorId 不同判为不同站
```

| 用例 | 期望 | 实际 | 判定 |
| --- | --- | --- | --- |
| 插件 S→S | 单段、单站、0 边、代价 0、无电梯选择、`same_station` | 一致，过校验 | 通过 |
| fallback S→S（空注册表） | 同上 | 一致，过校验 | 通过 |
| S(stationId 相同, floorId=1) → S(floorId=2) | 不算同站，不得输出 `same_station` | 未输出；校验器拒绝人为注入的 `same_station` | 通过 |

### 5.3 PH-10 反例（七类全部拦截）

```text
PH-10 拦截 两段        → [PH-10] 同站路径必须为单段，实际 2 段
PH-10 拦截 含边        → [PH-10] 同站路径必须为单站零边
PH-10 拦截 代价非0     → [PH-10] 同站路径 Cost/EtaSec/LengthM 必须为 0
PH-10 拦截 有电梯选择  → [PH-10] 同站路径不得有 ElevatorChoice
PH-10 拦截 空 Reasons  → [PH-10] Reasons 至少 1 条
非全同含 same_station  → [PH-10] 途经点并非全部相同，不得返回 same_station
detour_over_limit 缺 Detail → [PH-10] detour_over_limit 缺少 Detail.baselineLengthM
```

### 5.4 `detour_over_limit` 真实场景

构造主线 172.0m（E-SM 拥堵 0.2）、支线 100.5m 但限速 0.05m/s 的网络，`maxDetourRatio=1.5`：

```text
detour_over_limit PASS: Detail={baselineLengthM:100.5, actualLengthM:172.04, maxDetourRatio:1.5}，LengthM=172.0
```

原因码可真实产出，三键 Detail 齐备，整体过 `ValidatePlan`（该码在 v1.3 前因白名单缺失会被判非法）。

### 5.5 ALG-001～008 回归（独立探针）

| 编号 | 探针 | 结果 |
| --- | --- | --- |
| ALG-001 | 服务楼层过滤 / `ServedFloors` 为空不过滤 / 全不服务无解 | PASS（选 EL-1，ETA 63.3s；空列表选 EL-2；无解返回 `无可用电梯`） |
| ALG-002 | `AllowInterrupt=false` 排队 / 强制充电对照 | PASS（queue 且 `interruptible=true`；`charge_now` 不可中断） |
| ALG-003 | 同批释放不再授权 / 校验器 TH-9 | PASS（v-5 未获 S-4；`[TH-9]` 拒绝） |
| ALG-004 | 租约单源（明松暗紧两向） | PASS（5000 / 1200） |
| ALG-005 | fallback 跨层（halls-only、inside-only） | PASS（2 段 + `ExitVia/EnterVia`，过校验） |
| ALG-006 | fallback TH-8 / TH-9 | PASS（他人持有不授予；回退释放本批不授权） |
| ALG-007 | 名称错误 / 未注册 | PASS（`plugin_not_found`，仍返回内置结果） |
| ALG-008 | 决策耗时 | PASS（插件 32.96µs；fallback 路径断言非 0） |

---

## 6. 遗留问题（非阻塞）

### 6.1 R1（P2，集成/契约）输出复用生命周期未入契约

- 现象：v1.3 将管制插件改为 **2 槽环形工作区**，返回的 `*TrafficOutput` 会在第 3 次调用时被原地改写。实测：

```text
ALIAS：第 3 次调用返回与第 1 次同一对象；out1.Grants 由 1000 变为 1（宿主跨 2 周期持有会被静默改写）
```

- 影响面：
  1. 宿主若跨周期持有输出（异步审计、延迟应用、批量写库、异步指标上报），数据会被静默篡改；
  2. `docs/algo/traffic.md` 称“并发调用由槽位互斥保护”，该表述**不准确**：互斥只保证调用期间槽位独占，**不保护返回后对输出的读取**。若宿主以多 worker 并发调用同一插件实例（契约 7.4 提到“宿主并发上限=CPU 核数”），第 3 个并发调用会改写其他协程仍在读取的输出，构成数据竞争（本环境无 gcc，`-race` 未能验证）。
  3. 契约 v1.4 第 1 章“插件是纯函数……不在返回后保留引用”未覆盖“输出跨调用复用”这一语义，属契约缺口（建议登记为 G-33）。
- 建议：
  - 契约 owner 登记“插件输出生命周期 = N 个周期”条款，并明确宿主必须同周期消费或自行复制；
  - 或宿主侧在 `OnDecision`/应用决策时立即深拷贝（代价约 128KB/周期）；
  - 或插件提供 `ArbitrateInto(in, out)` 显式由宿主提供缓冲，把生命周期责任显式化；
  - 修正 `traffic.md` 中“并发调用由槽位互斥保护”的表述。
- 判定：**不改变本轮算法验收结论**（功能与性能判据全部通过，宿主尚未实现），但需在宿主集成前闭环。

### 6.2 R2（P3，健壮性）`Plugin{}` 零值不可用

```text
ZERO-VALUE PANIC：defaultpolicy.Plugin{} 直接调用 Arbitrate 触发 nil pointer dereference（必须使用 New()）
```

- 原因：`arena` 在 `New()` 中初始化，零值 `Plugin` 的 `arena` 为 nil。
- 影响：调用方误用零值会 panic 而非降级。当前仓库内部统一用 `New()`，未触发。
- 建议：`Arbitrate` 内对 `p.arena == nil` 做 lazy 初始化（并发安全），或在 `Meta`/文档中强制“必须 New()”。

### 6.3 R3（P3，文档）仓库契约文档未同步 v1.2～v1.4

| 项 | 仓库 `docs/algorithm-contracts.md` | 共享 handoff 契约 | 代码实现 |
| --- | --- | --- | --- |
| 版本 | v1.1 | **v1.4** | — |
| 4.3 白名单 | 4 值，含 `no_path`，无 `same_station`/`detour_over_limit` | 5 值（v1.2/v1.3 修订） | 5 值，与共享版一致 |
| PH-10 | 不存在（PH-1～PH-9） | 存在 | 已实现 |
| 7.4 内存 | 单条“>1MB/次”模糊表述 | 双层口径（单对象 + 累计预算） | 按双层口径实现 |

- 影响：契约被称为“唯一事实源”，但仓库内版本落后 3 个修订，评审/新人按仓库文档会得出“实现违反契约”的错误结论（本轮即出现：仓库文档的 4 值白名单与代码 5 值不一致）。
- 建议：把 v1.4 契约合入仓库 `docs/`，并在 `docs/algo/README.md` 的上游契约处标注版本来源。

---

## 7. 放行结论

| 判据 | 要求 | 结果 |
| --- | --- | --- |
| 静态检查 / 编译 | 0 问题 | 通过 |
| 单元与回归用例 | 全绿 | 通过（52 Test / 100 用例，0 失败） |
| ALG-009 管制 P99 | 预热 ≤3ms，冷启动单列 | **通过**（预热 0.834～1.406ms；冷启动 1.225～1.444ms） |
| ALG-012 单对象 | ≤1MiB | **通过**（最大 448KiB，附 pprof 与常量核算） |
| ALG-012 累计预算 | 派单/充电 ≤1MiB、路径 12/8MiB、管制 4MiB | **通过**（0.06 / 5.66 / 3.13 / 0.04~0.11 / 0.003MiB） |
| v1.3 白名单/三元组/PH-10 | 与契约 v1.4 一致 | **通过**（5 值 + 三元组 + 六类 PH-10 反例拦截） |
| ALG-001～008 | 无回归 | **通过**（8/8） |
| 功能与性能综合 | 全部达标 | **通过** |

**最终结论：通过。**

- ALG-001～ALG-013 共 13 项**全部关闭**（ALG-009、ALG-012 本轮关闭）。
- 建议按常规节奏进入宿主（`internal/sched`）集成；集成前须完成 R1 的契约登记与宿主消费约束（同周期消费或复制），否则管制输出可能被跨周期改写。R2、R3 可随下个迭代处理。

---

## 8. 复跑方式

```bash
git fetch origin fix/algo-test-regression
git checkout -b fix/algo-test-regression FETCH_HEAD   # 需为 57e9034
go vet ./... && go build ./...
go test ./internal/algo/... -count=1 -v
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem

# 分配证据
go test ./internal/algo/plugins/plan/hierarchical/ -run '^$' \
  -bench 'BenchmarkPlan10kSingleFloor' -benchtime=20x \
  -memprofile=/tmp/plan10k.mem -memprofilerate=1
go tool pprof -sample_index=alloc_space -list stateID /tmp/plan10k.mem

# P99 与功能探针（/tmp/algo-probe：仓库副本 + internal/probe）
go test ./internal/probe/ -run 'TestProbeALG009TrafficCold' -count=1 -v   # 重复 5 次（冷启动）
go test ./internal/probe/ -run 'TestProbeALG009TrafficLong' -count=1 -v   # 重复 5 次（预热 n=1000）
go test ./internal/probe/ -run 'TestProbe' -count=1 -v                    # 全部功能探针
```

---

## 9. 附录：本轮探针清单（31 项，全部 PASS）

| 探针 | 覆盖 |
| --- | --- |
| `TestProbeALG001{ServedFloors,EmptyServedFloors,NoServingElevator}` | ALG-001 电梯服务楼层 |
| `TestProbeALG002{QueueInterruptible,ChargeNowNotInterruptible}` | ALG-002 排队可中断 / CH-3 |
| `TestProbeALG003{TH9SameBatch,TH9Validator}` | ALG-003 TH-9 |
| `TestProbeALG004LeaseSingleSource` | ALG-004 租约单源 |
| `TestProbeALG005FallbackPlan`（2 子用例） | ALG-005 fallback 跨层 |
| `TestProbeALG006FallbackTraffic` | ALG-006 fallback TH-8/TH-9 |
| `TestProbeALG007And008Host` | ALG-007/008 降级留痕与耗时 |
| `TestProbeALG009{TrafficCold,TrafficWarmP99,TrafficLong}` | ALG-009 P99 |
| `TestProbeALG010{CH8,PlanReasons}` | ALG-010 校验白名单 / CH-8 |
| `TestProbeALG011SameStationReasons` | ALG-011 同站原因码 |
| `TestProbeALG013{Params,RetryAfter,Budget,FallbackDispatch}` | ALG-013 参数/常量/Budget/§8 公式 |
| `TestProbeV13{Whitelist,SameStationStructure,TripleEquality,PH10Negatives,DetourOverLimit}` | v1.3 白名单/三元组/PH-10/绕行超限 |
| `TestProbeV13{OutputAliasing,ZeroValuePlugin}` | R1 输出复用 / R2 零值（记录问题） |
| `TestProbeAllocChunkBound`、`TestProbeAllocBound` | ALG-012 单对象核算（plan / traffic） |
| `TestProbeMapBucketGrowth` | ALG-012 map 索引单次分配实测 |
| `TestProbePerf{Dispatch,Plan,Charge}` | 派单/路径/充电 P99 |

> 探针仅存在于 `/tmp/algo-probe`；被测仓库本轮唯一变更为本报告文件。
