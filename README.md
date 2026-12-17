# RCS 调度系统

面向跨楼层、多区域、多场景、多车型、多地图的移动机器人调度系统。本仓库落地 v1.0 第 6 步：模块化单体多进程脚手架、管理端 BFF 与四个核心页面（实时监控、任务中心、地图编辑、告警），并按 `algorithm-contracts.md` 集成四类调度算法插件。

- 技术栈：Go 1.25 / Vue 3 + Vite / PostgreSQL 15 / Redis 7
- 设计输入：[架构](docs/architecture.md)、[接口契约](docs/api-contract.md)、[数据模型](docs/data-model.md)、[算法契约](docs/algorithm-contracts.md)、[需求](docs/requirements.md)、[范围基线](docs/scope-baseline.md)、[原型交互说明](docs/prototype-interaction-spec.md)
- 实现差异与未完成项：[docs/implementation-notes.md](docs/implementation-notes.md)

## 1. 进程与端口

| 进程 | 默认端口 | 职责 |
| --- | --- | --- |
| `rcs-api` | `:8080` | 管理端 BFF（JWT/RBAC/审计）、`/api/v1/*`、`/healthz`、`/metrics` |
| `rcs-rt` | `:8081` | 实时推送：`/ws/v1`（一次性 ticket + 按地图订阅） |
| `rcs-ext` | `:8082` | 对外协议 C1：`/ep/rcs/v2.0/*`，内置 Mock 回调接收端 |
| `rcs-vgw` | `:8083` | 车辆接入网关：Redis Stream 命令消费、模拟/遥测、到达与指令 ACK |
| `rcs-sched` | `:8084` | 调度核心：派单、任务状态机、交通管制、充电策略、遥测消费（HTTP 健康端口） |
| `rcs-worker` | `:8085` | 异步任务：outbox 发布、外部回调重试、离线/低电量/资源超时/任务失败告警 |
| `rcs-web` | `:5273` | Vue 前端开发服务器（`/api` → 8080，`/ws` → 8081） |

## 2. 本地依赖服务

### 2.1 使用 Docker Compose（推荐）

```bash
docker compose up -d postgres redis
```

### 2.2 使用已有 PostgreSQL / Redis

确保 PostgreSQL 可连接（database `rcs` 由迁移程序自动创建）且 Redis 可连接，然后设置：

```bash
export RCS_PG_DSN='postgres://rcs:rcs@127.0.0.1:5432/rcs?sslmode=disable'
export RCS_REDIS_ADDR='127.0.0.1:6379'
```

其余配置见 [.env.example](.env.example)（JWT 密钥、各进程监听地址、调度周期、模拟车速等），直接 `export` 或在启动进程前 `set -a; source .env; set +a`。

## 3. 初始化数据库

```bash
make migrate     # 创建 database 并按文件名执行 migrations/*.sql（schema_migrations 幂等）
make seed        # 写入 5 张地图、584 台车、972 个任务、告警与演示账号
# 重置演示数据：RCS_SEED_FORCE=1 make seed
```

迁移入口是 Go 程序 `cmd/rcs-migrate`，不依赖本机 `psql`。数据库 schema 为 `rcs`，Redis 键前缀 `rcs:{env}:`。

演示账号（两个账号口令相同）：

| 用户名 | 口令 | 角色 |
| --- | --- | --- |
| `ops.wang` | `Rcs@12345` | ops（运行操作） |
| `admin` | `Rcs@12345` | admin（全部权限） |

## 4. 启动后端

先编译（可选）：

```bash
make build       # 输出到 bin/
```

分别在 6 个终端启动（或使用进程管理器）：

```bash
make run-api      # :8080
make run-rt       # :8081
make run-ext      # :8082
make run-vgw      # :8083
make run-sched    # :8084
make run-worker   # :8085
```

健康检查：

```bash
curl -s http://127.0.0.1:8080/healthz
curl -s http://127.0.0.1:8080/readyz
```

## 5. 启动前端

```bash
make web-install
make web-dev      # http://127.0.0.1:5273
```

前端启动后自动以 `ops.wang / Rcs@12345` 登录（见 `web/src/live/http.js`），通过 BFF 加载地图、车辆、任务、告警，并建立 WebSocket 实时通道；WS 不可用时自动降级为 3s 轮询 `/api/v1/realtime/snapshot`。

生产构建：

```bash
make web-build    # 输出 web/dist
```

## 6. 四个核心页面

| 页面 | 路由 | 主要能力 |
| --- | --- | --- |
| 实时监控 | `/monitor` | 地图/楼层切换、车辆实时位置与状态、概览计数、区域封锁/清场/恢复、电梯人工放行、车辆暂停/恢复/回待命/取消任务 |
| 任务中心 | `/tasks` | keyset 分页、状态/优先级/地图/关键词筛选、任务详情（动作/时间线/资源占用）、取消、调优先级、人工完成、导出 |
| 地图编辑 | `/editor` | 运行图/草稿加载、站点/边/区域/库位编辑、静态校验（阻断/警告）、保存草稿（`draftVersion` 乐观锁）、发布、版本列表与回滚 |
| 告警中心 | `/alarms` | 告警列表/详情（含通知记录）、确认、关闭（必填原因）、屏蔽、手动重发通知、规则启停 |

## 7. 算法插件

调度核心通过 `internal/algo` 的宿主（超时、panic 隔离、输出校验、降级、决策留痕）调用四类插件。`handoff/algorithms/` 已交付的算法实现已集成到 `internal/algo/plugins/`：

| 类别 | 插件 | 默认启用 |
| --- | --- | --- |
| 派单 | `dispatch-nearest`（另有 `dispatch-least-tasks`） | 是 |
| 路径规划 | `plan-hierarchical-astar`（分层 A* + 电梯选择） | 是（宿主 `InvokePlan` 接入点，v1.0 模拟车辆按站点直行） |
| 交通管制 | `traffic-priority-fifo`（优先级 + FIFO + 老化 + 死锁解除） | 是 |
| 充电策略 | `charge-threshold`（三段阈值 + 最近可用桩） | 是 |

插件为纯函数：不访问 DB/Redis/网络；硬约束过滤由宿主完成。若插件超时、panic 或输出不符合契约，宿主记录 `plugin_degrade_event` 并回退到 `internal/algo/fallback.go` 的内置实现。

## 8. 对外协议（rcs-ext）

```bash
curl -s -X POST http://127.0.0.1:8082/ep/rcs/v2.0/task \
  -H 'Content-Type: application/json' \
  -H 'X-Client-Id: WMS-SH-01' \
  -d '{"ReqId":"demo-1","Data":{"ExtTaskId":"EXT-1","MapId":"WH-MAIN","Type":"load","Priority":"normal"}}'
```

- 信封为 PascalCase：`{ReqId,IsSuccess,ErrorCode,Message,Data}`，业务错误仍返回 HTTP 200；限流返回 429。
- 幂等：Redis `rcs:{env}:idem:req:{clientId}:{reqId}` + PG `idempotency_record`。
- 回调由 `rcs-worker` 按 `ext_callback` 重试；`/mock/external/task-status` 为本地 Mock 接收端。

## 9. 质量检查

```bash
make check        # go build ./... + go vet ./... + go test ./... + 前端 npm run build
```

当前结果：`go build ./...`、`go vet ./...`、`go test ./...` 与 `npm run build` 均通过；单元测试覆盖任务状态机、地图静态校验、路径搜索、JWT/PBKDF2 与算法输出校验/降级。

## 10. 目录结构

```
cmd/                 六个进程 + rcs-migrate / rcs-seed 入口
internal/
  api/               管理端 BFF
  extgw/             对外协议 C1
  sched/             调度核心（任务状态机唯一写者）
  vgw/               车辆接入与模拟
  realtime/          WebSocket Hub / ticket / 快照
  worker/            outbox、回调、告警规则
  algo/              算法契约、宿主、降级 + plugins/（四个算法实现）
  store/             PostgreSQL 访问与地图校验
  space/             地图图结构、Dijkstra、ETA
  domain/            状态机与枚举
  platform/          配置、日志、PG/Redis、HTTP 信封、鉴权、指标
  seed/              演示数据生成与写入
migrations/          PostgreSQL schema 与静态种子
web/                 Vue 3 前端（原型对齐）
docs/                架构/契约/需求/算法/实现说明
```
