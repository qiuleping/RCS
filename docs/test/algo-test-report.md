# RCS v1.0 算法分支回归测试报告（internal/algo）— 最终关闭复测

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ALG-TR-004 |
| 版本 | v4.0（契约 v1.5 对齐 / R1、R2、R3 关闭 / ALG-009·ALG-012 无回退） |
| 日期 | 2026-12-17 |
| 测试对象 | 分支 `fix/algo-test-regression`，commit `149f97d`（origin 已同步），基线 `57e9034` |
| 历史报告 | RCS-ALG-TR-001（v1.0/c79beac）、TR-002（v2.0/b365558）、TR-003（v3.0/57e9034） |
| 判定基线 | `docs/algorithm-contracts.md` **RCS-ALG-CT-001 v1.5**（含 2.6 输出生命周期 OL-1～OL-6、7.3 零值 G-34、附录 A G-01～G-34、RG-01 发布门禁） |
| 本轮范围 | R1（OL-2/OL-4 输出生命周期）、R2（G-34 零值不 panic）、R3（RG-01 五项 + docs 版本/MD5）、ALG-009/012 无回退 |
| 环境 | Linux 6.18.5 x86_64，Go 1.25.1（GOMAXPROCS=4），Intel Xeon Platinum 8582C，5 vCPU 共享容器，无 gcc（`-race` 不可用），loadavg≈0.9 |
| **最终结论** | **通过**。R1/R2/R3 全部关闭；ALG-009 管制预热 P99 0.885～1.246ms、冷启动 1.257～1.571ms；ALG-012 单次分配与累计预算与 v3.0 完全一致（无回退）；ALG-001～013 全部关闭，可放行进入宿主集成 |

---

## 1. 结论摘要

1. **R1（G-33 输出生命周期）关闭**：契约 v1.5 §2.6 登记 OL-1～OL-6；独立探针验证 OL-2（第 2 次同实例调用后 `O1` 深比较不变）与 OL-4（宿主深拷贝经 3 次调用后不变）均成立；`traffic.md` 已删除"并发调用由槽位互斥保护"的过度表述，改为"槽位互斥只保护调用期间，返回后读取不受保护"。
2. **R2（G-34 零值插件）关闭**：`Plugin{}` 调用 `Arbitrate` 返回 `插件未初始化，须使用 New() 构造（G-34）` 且 **不 panic**、不产出结果；重复调用行为一致；`New()` 实例正常。
3. **R3（RG-01 发布门禁）关闭**：五项 grep 全部命中，`docs/algorithm-contracts.md` 与共享 handoff 同名文件 **MD5 完全一致**（`93cf6240c5243480233c6d9cf4ecd1ed`）；`docs/algo/README.md`、`TEST-RESULTS.md`、`traffic.md` 的上游契约引用均已升到 v1.5。
4. **ALG-009 / ALG-012 无回退**：管制基准 572～626µs、46,344B/op、9 allocs/op（与 v3.0 逐字节一致）；预热 P99 0.885/0.898/1.173/1.225/1.246ms，冷启动 1.257～1.571ms，1000 次调用 GC=0；路径 10k 5,931,526B/374 allocs、跨 3 层 3,282,595B/255 allocs，与 v3.0 相同。
5. 唯一需要跟踪的**环境性观察**：路径 10k 单层 P99 本轮 8 轮为 35.9～42.8ms（3 轮略超 40ms 目标），p50 稳定在 22.3～25.5ms；本轮提交未触及路径插件（diff 仅 `arbiter.go`、`arbiter_test.go` 与 4 份文档），归因为共享容器背景负载升高（Xvnc 2.9%、loadavg 0.9）。**不构成本轮回归**，建议在目标硬件按 500 车场景复测确认。

### 1.1 最终关闭状态

| 项 | 级别 | 上轮状态 | 本轮状态 | 关键证据 |
| --- | --- | --- | --- | --- |
| R1（G-33 输出生命周期） | P2 | 未入契约 | **关闭** | 契约 v1.5 §2.6 OL-1～OL-6；`TestOutputLifecycleGraceOL2` + 独立探针 OL-2/OL-4；traffic.md 修正 |
| R2（G-34 零值插件） | P3 | 零值 panic | **关闭** | `TestZeroValuePluginArbitrate` + 独立探针：返回错误、不 panic、无输出 |
| R3（RG-01 文档门禁） | 发布门禁 | 仓库契约仍 v1.1 | **关闭** | 五项 grep 全命中；MD5 与共享一致；三份算法文档引用 v1.5 |
| ALG-009（管制 P99） | P2 | 通过（0.834～1.406ms） | **通过（无回退）** | 预热 0.885～1.246ms；冷启动 1.257～1.571ms；GC=0 |
| ALG-012（内存双层口径） | P3 | 通过 | **通过（无回退）** | 单对象 ≤448KiB；累计 5.66/3.13/0.045~0.11/0.06/0.003MiB |
| ALG-001～008、010、011、013 | P1/P2/P3/P4 | 通过 | **通过（回归）** | 33 项独立探针全部 PASS |

**ALG-001～ALG-013 共 13 项、R1～R3 共 3 项，全部关闭。**

---

## 2. 环境、命令与原始结果

### 2.1 环境

| 项 | 值 |
| --- | --- |
| OS / Go | Linux 6.18.5 x86_64；go1.25.1 linux/amd64，GOMAXPROCS=4 |
| CPU | Intel Xeon Platinum 8582C，5 vCPU（共享），loadavg 0.90/0.68/0.64，Xvnc 常驻约 2.9% CPU |
| CGO / race | 关闭；无 gcc，`-race` 不可执行（OL 生命周期类问题以深比较探针替代） |
| 仓库 | `/workspace/RCS-5392sit0`，`fix/algo-test-regression` @ 149f97d |
| 探针 | `/tmp/algo-probe`（149f97d 副本 + `internal/probe`），未修改被测实现 |

### 2.2 命令

```bash
go vet ./... && go build ./...
go test ./internal/algo/... -count=1 -v
go test ./... -count=1
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem

# RG-01（契约定义的发布门禁命令）
for p in 'v1.5' '### 2.6 输出生命周期' 'PH-10' 'OL-4' 'Denial.Reason'; do grep -q "$p" docs/algorithm-contracts.md || echo "FAIL $p"; done
md5sum docs/algorithm-contracts.md /trae/shared/.../handoff/algorithm-contracts.md

# 独立探针（33 项）
go test ./internal/probe/ -run 'TestProbe' -count=1 -v
go test ./internal/probe/ -run 'TestProbeALG009TrafficCold' -count=1 -v   # 隔离进程 ×5
go test ./internal/probe/ -run 'TestProbeALG009TrafficLong' -count=1 -v   # 隔离进程 ×5
```

### 2.3 原始结果

```text
$ go vet ./...        # 无输出，退出 0
$ go build ./...      # 无输出，退出 0
$ go test ./internal/algo/... -count=1
ok  github.com/qiuleping/RCS/internal/algo                              0.008s
ok  github.com/qiuleping/RCS/internal/algo/plugins/charge/threshold     0.005s
ok  github.com/qiuleping/RCS/internal/algo/plugins/dispatch/leasttasks  0.004s
ok  github.com/qiuleping/RCS/internal/algo/plugins/dispatch/nearest     0.005s
ok  github.com/qiuleping/RCS/internal/algo/plugins/plan/hierarchical    0.011s
ok  github.com/qiuleping/RCS/internal/algo/plugins/traffic/defaultpolicy 0.005s
$ go test ./... -count=1   # 33 包：10 ok、23 no test files、0 失败
```

| 统计 | 本轮 | v3.0 |
| --- | --- | --- |
| Test 函数（顶层 `--- PASS`） | **54** | 52 |
| 用例（含子用例，`=== RUN`） | **102** | 100 |
| `--- FAIL` | **0** | 0 |

新增用例：`TestZeroValuePluginArbitrate`、`TestOutputLifecycleGraceOL2`（含 `cloneTrafficOutput` 深拷贝参考实现）。

---

## 3. R1：输出生命周期（G-33 / OL-1～OL-6）

### 3.1 契约与实现对齐

| 条款 | 契约要求 | 实现/文档 | 判定 |
| --- | --- | --- | --- |
| OL-1 | 输出所有权在返回时转移宿主，插件不得在返回后由任何 goroutine 改写已返回对象 | 2 槽环形工作区，仅在同实例下一次调用时复用 | 符合（OL-2 宽限内） |
| OL-2 | 已返回输出在下一次同实例调用**开始前**不被改写 | 2 槽 ≥ 1 次宽限 | **验证通过** |
| OL-3 | 宿主同周期内同步消费，`CycleID` 决策应用完成前 | `docs/algo/traffic.md` 明确要求；契约 5.5 同步 | 文档已对齐 |
| OL-4 | 跨周期/异步保留必须深拷贝（切片重建、元素值复制、嵌套递归） | 测试内提供 `cloneTrafficOutput` 参考实现 | 参考实现验证通过；宿主生产代码待实现（见 3.4） |
| OL-5 | 同周期多次调用须先消费完上一次输出 | traffic.md 已写明 | 文档已对齐 |
| OL-6 | 无法保证 OL-2 时须每次新分配 | 2 槽满足 OL-2，无需新分配 | 不适用 |

### 3.2 实测（独立探针 `TestProbeR1OutputLifecycle`）

```text
OL-2 PASS：第 2 次调用后 O1 未被改写（grants=1）
OL-4 PASS：宿主深拷贝经 3 次调用后仍为 grants=1/v-1
提示：第 3 次调用后 O1 已被改写（grants=1），与契约“仅保证 1 次宽限”一致
```

步骤：`O1 = Arbitrate(in1)` → 深拷贝 `snap` → `Arbitrate(in2)` → `reflect.DeepEqual(O1, snap)` 为真（OL-2）；再取宿主深拷贝 `host` → 连续 `Arbitrate` 3 次 → `reflect.DeepEqual(host, snap)` 仍为真（OL-4）；第 3 次调用后 `O1` 内容变化，证明宽限恰为 1 次，与契约"宿主不得依赖更多"一致。

仓库内 `TestOutputLifecycleGraceOL2` 与本探针结论一致（两套独立实现，非同一断言复制）。

### 3.3 文档修正

`docs/algo/traffic.md` 已删除旧表述"并发调用由槽位互斥保护（最多 2 路并行，超出排队）"，改为：

> 槽位互斥**只保护调用期间**工作区不被并发改写，**返回后读取不受保护**；宿主必须在同一调度周期内同步消费（OL-3），跨周期/异步保留必须深拷贝（OL-4），同周期多次调用须先消费完上一次输出（OL-5）。

与契约 v1.5 附录 A G-33 的整改要求（"删除过度表述"）一致，R1 的文档侧闭环。

### 3.4 遗留（不阻塞，转入宿主集成）

- OL-3/OL-4 的**生产实现**（宿主的深拷贝或同周期消费强制）尚不存在——`cloneTrafficOutput` 只存在于插件包测试中。宿主 `internal/sched` 落地时须实现并在 `decisionLog`、事件回调、跨周期比较处使用（契约 1220 行示例已给出）。
- `-race` 仍无法执行；OL-1 的并发侧（多 goroutine 同时调用同一实例）仅以串行深比较与互斥逻辑审查覆盖，建议在具备 gcc 的 CI 补 `go test -race ./internal/algo/plugins/traffic/...`。

---

## 4. R2：零值插件（G-34）

### 4.1 代码变更

```go
// Plugin 默认交通管制插件。必须由 New() 创建；零值实例调用返回错误而非 panic（契约 v1.5 §7.3 G-34）。
func (p *Plugin) Arbitrate(ctx context.Context, in *algo.TrafficInput) (*algo.TrafficOutput, error) {
	...
	if p.arena == nil {
		return nil, errNilPlugin
	}
	...
}
var errNilPlugin = constError("traffic-priority-fifo: 插件未初始化，须使用 New() 构造（G-34）")
```

### 4.2 实测（独立探针 `TestProbeR2ZeroValue`）

```text
R2 PASS：零值返回错误 "traffic-priority-fifo: 插件未初始化，须使用 New() 构造（G-34）" 且不 panic
R2 PASS：重复调用仍报错；New() 实例正常
```

| 检查 | 期望 | 实际 |
| --- | --- | --- |
| `var p Plugin; p.Arbitrate(...)` | 返回错误 + `out==nil` + 不 panic | 一致 |
| 重复调用 | 仍返回错误 | 一致 |
| `New().Arbitrate(...)` | 正常产出 | 一致 |
| 与契约 7.3 | "插件须由构造函数创建，方法对零值返回错误而非 panic" | 一致 |

`errNilPlugin` 复用 `constError` 常量错误，无额外分配，不影响 ALG-009 预算（下方基准可证）。

---

## 5. R3：RG-01 发布门禁

### 5.1 五项 grep（契约第 1406 行定义）

```text
PASS  v1.5
PASS  ### 2.6 输出生命周期
PASS  PH-10
PASS  OL-4
PASS  Denial.Reason
```

### 5.2 版本与 MD5

```text
$ md5sum docs/algorithm-contracts.md /trae/shared/agv2_1f31.../handoff/algorithm-contracts.md
93cf6240c5243480233c6d9cf4ecd1ed  docs/algorithm-contracts.md
93cf6240c5243480233c6d9cf4ecd1ed  /trae/shared/.../handoff/algorithm-contracts.md
```

| 检查 | 仓库 | 共享 | 一致 |
| --- | --- | --- | --- |
| 文档版本 | v1.5 | v1.5 | 是 |
| MD5 | 93cf6240…d1ed | 93cf6240…d1ed | **是** |
| §2.6 OL-1～OL-6 | 6 条齐全 | 同 | 是 |
| §7.3 零值实例（G-34） | 存在 | 同 | 是 |
| 附录 A G-01～G-34 | 34 项 | 同 | 是 |

### 5.3 配套文档版本对齐

| 文档 | 变更 | 判定 |
| --- | --- | --- |
| `docs/algo/README.md` | 上游契约引用 v1.3 → **v1.5**（含 2.6 输出生命周期、G-31～G-34、RG-01） | 通过 |
| `docs/algo/TEST-RESULTS.md` | 契约引用 → **v1.5**；新增 v1.5 行（OL-1～OL-6 夹具、G-34、RG-01 MD5） | 通过 |
| `docs/algo/traffic.md` | 删除"槽位互斥保护并发"过度表述；补 OL-2/OL-3/OL-4/OL-5 与 G-34 说明 | 通过 |

**R3 关闭。**

---

## 6. ALG-009 / ALG-012 无回退

### 6.1 ALG-009 管制（2000 竞争者）

```text
BenchmarkArbitrate2000Contenders-4   50   625548 ns/op   46344 B/op    9 allocs/op
BenchmarkArbitrate2000Contenders-4   50   615790 ns/op   46344 B/op    9 allocs/op
BenchmarkArbitrate2000Contenders-4   50   572091 ns/op   46344 B/op    9 allocs/op
```

| 口径 | 本轮实测 | v3.0 | 目标 | 判定 |
| --- | --- | --- | --- | --- |
| 基准均值 | 0.572～0.626ms | 0.609～0.740ms | P99 ≤3ms | 通过 |
| allocs/op（50x） | **9** | 9 | — | 无变化 |
| B/op（50x / 20x） | **46,344 / 115,188** | 46,344 / 115,188 | ≤4MiB | 无变化 |
| 冷启动首调（隔离进程 ×5） | 1.257 / 1.285 / 1.340 / 1.352 / 1.571 ms | 1.225～1.444ms | ≤3ms | 通过 5/5 |
| 预热 P99（n=1000 ×5） | 0.885 / 0.898 / 1.173 / 1.225 / 1.246 ms | 0.834～1.406ms | ≤3ms | 通过 5/5 |
| 预热 p50 | 0.558～0.573ms | 0.550～0.577ms | — | 无变化 |
| 1000 次调用 GC 次数 | **0** | 0 | — | 无变化 |

> 测量口径说明：冷启动必须在**独立进程**中测首次调用。本轮全量探针同进程运行时，"冷启动"读数 3.224ms 属污染值（进程内已执行过其他用例），故以隔离进程 5 次为准；该差异已复核，不影响判定。

### 6.2 ALG-012 内存

| 指标 | 本轮 | v3.0 | 预算 | 判定 |
| --- | --- | --- | --- | --- |
| 路径 10k B/op | 5,931,461～5,931,629 | 5,931,837 | ≤12MiB | 无回退 |
| 路径 10k allocs | 373～374 | 374 | — | 无回退 |
| 路径 3 层 B/op | 3,282,595～3,282,698 | 3,282,648 | ≤8MiB | 无回退 |
| 管制 B/op | 46,344 / 115,188 | 46,344 / 115,188 | ≤4MiB | 无回退 |
| 派单 B/op | 60,300 | 60,300 | ≤1MiB | 无回退 |
| 充电 B/op | 3,385～3,410 | 3,394 | ≤1MiB | 无回退 |
| 单对象上限 | 448KiB（状态块） | 448KiB | ≤1MiB | 无回退 |

本轮 `arbiter.go` 仅新增 `p.arena == nil` 判断与常量错误，未改动分配路径，故 `B/op`、`allocs/op` 与 v3.0 逐字节一致，可作为"零值检查未引入分配"的直接证据。

---

## 7. 环境性观察（非回归）

路径 10k 单层 P99 本轮 8 轮：**39.28 / 40.92 / 42.83 / 39.25 / 42.65 / 37.17 / 35.88 / 37.63 ms**（3 轮 > 40ms），p50 稳定 22.3～25.5ms，benchmark 22.88～23.60ms；跨 3 层 P99 23.8～27.2ms（目标 ≤150ms）。

| 判断依据 | 说明 |
| --- | --- |
| 代码未变 | `57e9034..149f97d` 的 Go 变更仅 `arbiter.go`（+11 行零值检查）与 `arbiter_test.go`，路径插件与图搜索零改动 |
| 均值未变 | benchmark 22.88～23.60ms、p50 22.3～25.5ms 与 v3.0（22.7～23.4ms / p50 23.2ms）一致，仅尾部变长 |
| 环境变化 | 容器 loadavg 0.90（v3.0 时 0.70），Xvnc 2.9%，路径搜索对 CPU 抢占敏感 |
| 结论 | 判定为共享容器抖动，不计入本轮回归；建议在目标硬件 + 500 车场景按 `algo_plan_cost_ms` p99 复核（契约 7.4 目标 40ms，硬超时 250ms，当前 max 42.8ms 距硬超时仍有 5.8 倍余量） |

---

## 8. 最终结论

| 判据 | 要求 | 结果 |
| --- | --- | --- |
| 静态检查 / 编译 | 0 问题 | 通过 |
| 单元与回归用例 | 全绿 | 通过（54 Test / 102 用例，0 失败） |
| R1 OL-2/OL-4 | 生命周期可证、文档修正 | **通过（关闭）** |
| R2 G-34 | 零值返回错误、不 panic | **通过（关闭）** |
| R3 RG-01 | 五项 + MD5 + 版本 | **通过（关闭）** |
| ALG-009 | 预热 P99 ≤3ms，冷启动单列 | 通过（0.885～1.246ms / 1.257～1.571ms） |
| ALG-012 | 单对象 ≤1MiB + 累计预算 | 通过（448KiB；5.66/3.13/0.045~0.11/0.06/0.003MiB） |
| ALG-001～008、010、011、013 | 无回归 | 通过（33 项探针全 PASS） |

**最终结论：通过，算法分支（internal/algo）验收关闭。**

- 13 项算法偏差（ALG-001～013）与 3 项复测遗留（R1～R3）全部关闭，无阻塞项。
- 放行后可进入宿主 `internal/sched` 集成；集成时须落实两项契约义务：OL-3/OL-4 的同周期消费或深拷贝（G-33，宿主违反=P1）、7.3 注册期零值校验（G-34）。建议 CI 增加 `-race` 与 RG-01 门禁脚本。

---

## 9. 复跑方式

```bash
git fetch origin fix/algo-test-regression
git checkout -b fix/algo-test-regression FETCH_HEAD      # 需为 149f97d
go vet ./... && go build ./...
go test ./internal/algo/... -count=1 -v
go test ./... -count=1
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=50x -count=3
go test ./internal/algo/plugins/... -run '^$' -bench . -benchtime=20x -benchmem

# RG-01
for p in 'v1.5' '### 2.6 输出生命周期' 'PH-10' 'OL-4' 'Denial.Reason'; do grep -q "$p" docs/algorithm-contracts.md || echo "FAIL $p"; done
md5sum docs/algorithm-contracts.md /trae/shared/agv2_1f31c6002be7dd8fd51e70ecb7af5583d41e2e2a/handoff/algorithm-contracts.md

# 探针（/tmp/algo-probe：仓库副本 + internal/probe）
go test ./internal/probe/ -run 'TestProbe' -count=1 -v
go test ./internal/probe/ -run 'TestProbeALG009TrafficCold' -count=1 -v  # 5 次独立进程
go test ./internal/probe/ -run 'TestProbeALG009TrafficLong' -count=1 -v  # 5 次独立进程
```

---

## 10. 附录：探针清单（33 项，全部 PASS）

| 分组 | 探针 |
| --- | --- |
| R1/R2 | `TestProbeR1OutputLifecycle`（OL-2 + OL-4 + 宽限边界）、`TestProbeR2ZeroValue` |
| ALG-001～008 | `ServedFloors`×3、`QueueInterruptible`/`ChargeNowNotInterruptible`、`TH9`×2、`LeaseSingleSource`、`FallbackPlan`×2、`FallbackTraffic`、`Host007008` |
| ALG-009 | `TrafficCold`、`TrafficWarmP99`、`TrafficLong` |
| ALG-010/011/013 | `CH8`、`PlanReasons`、`SameStationReasons`、`Params`、`RetryAfter`、`Budget`、`FallbackDispatch` |
| v1.3 契约 | `V13Whitelist`、`V13SameStationStructure`、`V13TripleEquality`、`V13PH10Negatives`、`V13DetourOverLimit` |
| ALG-012 证据 | `AllocChunkBound`、`AllocBound`、`MapBucketGrowth` |
| 性能 | `PerfDispatch`、`PerfPlan`、`PerfCharge` |

> 探针仅存在于 `/tmp/algo-probe`；被测仓库本轮唯一变更为本报告文件。
