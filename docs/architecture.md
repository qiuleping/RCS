# 中力 RCS 调度系统 v1.0 系统架构设计

| 项目 | 内容 |
| --- | --- |
| 文档编号 | RCS-ARC-001 |
| 版本 | v1.0（方案稿，待评审确认） |
| 日期 | 2026-12-17 |
| 上游依据 | 《中力 RCS 调度系统需求文档》RCS-SRS-001 v1.0（144 条）<br>《中力 RCS 调度系统 v1.0 范围基线》RCS-SCOPE-001（116 条锁定）<br>《需求梳理与版本规划》 |
| 技术约束 | 后端 Golang；前端 Vue；数据库 PostgreSQL；缓存 Redis |
| 配套文档 | [接口契约](api-contract.md) RCS-API-001 ｜ [数据模型](data-model.md) RCS-DATA-001 ｜ [算法契约](algorithm-contracts.md) RCS-ALG-CT-001 ｜ [需求落位](traceability.md) RCS-TRC-001 |
| 效力 | 本文件是 v1.0 研发的架构唯一事实源；与代码不一致时须同步修订，不得只改代码 |

> 阅读顺序建议：第 2 章（约束）→ 第 3 章（总体架构）→ 第 6 章（模块边界）→ 第 7 章（关键机制）→ 第 8 章（指标支撑）。接口实现看 api-contract.md，建表看 data-model.md，算法实现看 algorithm-contracts.md，需求对账看 traceability.md。

---

## 1. 架构目标与设计立场

### 1.1 架构目标（按优先级）

| 优先级 | 目标 | 判定线 | 来源 |
| --- | --- | --- | --- |
| G1 | 500 车规模下的实时调度 | 调度周期 P99 ≤200ms，无长尾 >1s | NFR-001/002、VEH-010 |
| G2 | 对外接口稳定可验收 | 50 TPS×10min P99 ≤300ms、错误率 <0.1%；200 TPS 限流而非超时 | NFR-003 |
| G3 | 可用性与不丢状态 | 调度核心 ≥99.9%/月，接管 ≤10s，RTO ≤60s、RPO ≤5s | NFR-006/007 |
| G4 | 一致性边界清晰 | PostgreSQL 唯一事实源，Redis 可整体删除后重建 | SYS-005、NFR-009/024 |
| G5 | 能力可扩展 | 新增资源类型/车辆协议/调度算法/地图不改内核 | SYS-001/002、VEH-003、ALG-001、NFR-012 |
| G6 | 可观测与可交付 | 全链路可还原、审计只追加、指标可复算 | NFR-014/015/018 |

### 1.2 四条设计立场（决定了后续所有取舍）

1. **单一事实源、多级加速**：业务状态只认 PostgreSQL；Redis 是缓存、协调与广播通道，任何键可删。这条立场直接决定"调度核心必须能仅凭 PG 重建世界状态"。
2. **写路径单写者、读路径无状态**：调度核心按地图分片，一片一主（单写者）消除并发锁竞争；API/接入/推送层无状态，可任意水平扩容。
3. **实时链路与规划链路分离**：200ms 调度周期内**不做**全图搜索；规划是独立预算（300ms）且结果缓存。这是同时满足 200ms 与 300ms 两条判据的关键结构。
4. **决策与执行解耦、事件可靠**：所有对外回调、车端指令、跨模块通知都走"事务内写 outbox → 异步投递 → 幂等消费"，Redis 丢失不影响"终态必达"。

### 1.3 明确的架构级"不做"

| 不做 | 原因 | 归属 |
| --- | --- | --- |
| 跨地图任务衔接（任务串联） | v1.1，MAP-010；v1.0 显式拒绝并给原因 | 后续版本 |
| 多租户/多现场聚合 | A-01/A-09，一部署一现场，`site` 不建顶层实体 | 待定 |
| 车端导航/避障算法 | 车端职责，本系统只下发行驶订单 | 车端 |
| 流程编排引擎 | v1.1 FLOW；v1.0 用多动作任务 + 人工操作覆盖 | v1.1 |
| 算法运行时灰度切换 | v1.1 ALG-002；v1.0 启动期静态注册 + 参数热生效 | v1.1 |

---

## 2. 约束输入与架构含义

| 约束 | 原文要求 | 架构含义（必须落到结构上） |
| --- | --- | --- |
| Golang | 调度核心、接入层、对外 API 统一 Golang | 单一进程内可共享领域模型与插件接口；调度核心与接入层仍分进程，避免 GC/阻塞互相拖累 |
| Vue | Web 端统一 Vue | 契约先行：OpenAPI 生成 TS 类型；500 车渲染必须 Canvas 而非 DOM/SVG |
| PostgreSQL | 唯一事实源，依赖事务/唯一约束/分区/timestamptz | 任务、事件、占用、审计、补偿全部落库；用唯一约束兜底幂等与"终态仅一次" |
| Redis | 共享临时状态、热点缓存、限流、幂等窗口、实时广播，可丢可重建 | 所有键带 TTL；键按"可删除"设计；实时推送用 Stream 且允许回源快照 |
| 500 车/5 图/10 层/50 区/20000 站点 | NFR 18.1 | 地图快照常驻内存（约 20k 站点 × 数百字节，单图 <100MB）；着色/图层按需 |
| 2000 车为扩展目标 | A-02 | 分片键=地图，单片多实例主备；不允许"全局单写者" |

---

## 3. 总体架构

### 3.1 分层视图

沿用范围基线的 L0–L5 依赖分层，映射到运行单元与代码包：

| 层 | 职责 | 运行单元 | 代码位置（规划） | 层间契约 |
| --- | --- | --- | --- | --- |
| L0 约束层 | 空间模型、无状态、缓存边界、一致性 | 库 `internal/space`、`internal/platform` | — | 被所有层引用，不反向依赖 |
| L1 模型层 | 地图模型、资源抽象、领域实体 | `internal/space`、`internal/domain` | — | 纯 Go 结构体，无 I/O |
| L2 能力层 | 地图版本/校验、区域、电梯、车型、设备资源 | `rcs-api`（管理面）、`rcs-vgw`（设备面） | `internal/mapdoc`、`fleet`、`res`、`are` | gRPC + Redis Stream 事件 |
| L3 调度层 | 路径规划、管制、死锁、派单、预约释放 | `rcs-sched` | `internal/plan`、`traffic`、`dispatch`、`res` | 进程内调用 + 插件宿主 |
| L4 业务层 | 任务类型/多动作、状态机、充电、跨层执行 | `rcs-sched`、`rcs-ext` | `internal/task`、`charge`、`elev`、`scn` | 事件 + gRPC |
| L5 接口与观测层 | 对外接口、前端、告警、指标 | `rcs-ext`、`rcs-api`、`rcs-rt`、`rcs-worker` | `internal/extgw`、`realtime`、`alarm`、`obs` | HTTPS / WSS / OpenAPI |

**边界规则（强制）**：L5 不得直接读写 L3 的运行时状态（SYS-003 判据 3）；跨层只允许 `gRPC 只读查询` 与 `Redis Stream 事件`；任何层不得绕过所属模块直接写他人拥有的表（见 6.2）。

### 3.2 组件视图

```mermaid
flowchart TB
  subgraph EXT[外部]
    WMS[WMS / MES / ERP]
    AGV[AGV 500 台]
    BROWSER[浏览器 Vue]
  end

  subgraph EDGE[接入层 无状态]
    LB[Ingress / NLB]
    EXTGW[rcs-ext<br/>协议接口 + 回调 + 对账]
    VGW[rcs-vgw<br/>VDA5050 / 适配插件]
    API[rcs-api<br/>BFF + 认证]
    RT[rcs-rt<br/>WebSocket 推送]
  end

  subgraph CORE[调度核心 有状态 单写者]
    SCH[rcs-sched<br/>按地图分片，主备]
    ALGO[算法宿主<br/>派单/规划/管制/充电]
    WORLD[世界状态<br/>车辆/任务/锁/资源]
  end

  subgraph WORK[异步任务]
    WK[rcs-worker<br/>补偿/对账/告警/清理]
  end

  subgraph DATA[数据层]
    PG[(PostgreSQL 主备)]
    RD[(Redis 主备+哨兵)]
    MQ[(MQTT Broker)]
  end

  subgraph OBS[观测]
    PROM[Prometheus]
    GRAF[Grafana]
    LOG[Loki]
    TRACE[OTel Collector]
  end

  WMS -->|HTTPS /ep/rcs/v2.0| LB --> EXTGW
  AGV -->|MQTT / WSS| MQ --> VGW
  BROWSER -->|HTTPS /api/v1 + WSS| LB --> API
  LB --> RT
  EXTGW -->|gRPC 提交/查询| SCH
  VGW -->|遥测事件 Stream| RD
  SCH -->|订单指令 Stream| RD
  VGW -->|订单确认/状态| SCH
  API -->|只读 gRPC / 读库| PG
  SCH --> WORLD --> ALGO
  SCH <--> PG
  SCH <--> RD
  RT -->|订阅 rt:stream| RD
  WK <--> PG
  WORK --> RD
  EXTGW --> PG
  SCH --> PROM
  RT --> PROM
```

### 3.3 运行单元清单

| 运行单元 | 职责 | 有状态 | 副本（基线） | 扩容方式 |
| --- | --- | --- | --- | --- |
| `rcs-ext` | 协议 9 个接口、状态反馈、资源控制、签名/白名单、报文日志、Mock | 否 | 2 | 加副本 + LB |
| `rcs-api` | 管理端 BFF、登录鉴权、地图/车辆/资源/告警/配置/审计/联调工具 | 否 | 2 | 加副本 |
| `rcs-vgw` | VDA5050 接入（MQTT）、私有协议适配插件、订单下发与确认、遥测归一化 | 否（连接态在 Redis + Broker） | 2 | 加副本；按车辆 ID 分片订阅 |
| `rcs-rt` | WebSocket 推送、订阅过滤、断线续传、降级轮询接口 | 否（游标在客户端 + Redis） | 2 | 加副本 |
| `rcs-sched` | 调度周期、世界状态、资源预约、任务状态机、电梯流程、充电决策 | **是**（内存世界态 + 租约主） | 每分片 2（1 主 1 备） | 增加地图分片 |
| `rcs-worker` | 补偿队列、对账、告警判定、通知、数据清理与归档、指标聚合 | 否（任务在 PG） | 2 | 加副本（`SKIP LOCKED` 抢占） |
| `rcs-sim` | 500 车模拟器（NFR-023），复用同一协议契约 | 否 | 1（测试命名空间） | — |

### 3.4 三类主流量（运行视图）

**(a) 外部任务流**：下发 → 幂等 → 校验/映射 → 落库 `wait` → 调度周期派单 → 车端订单 → 状态推进 → 反馈回调。

```mermaid
sequenceDiagram
  participant E as 外部系统
  participant X as rcs-ext
  participant P as PG
  participant S as rcs-sched
  participant V as rcs-vgw
  participant A as AGV
  E->>X: POST /ep/rcs/v2.0/task
  X->>X: 鉴权 + 参数校验 + 编码映射
  X->>P: INSERT task(wait) + outbox（同事务）
  X-->>E: IsSuccess=true, Id
  P-->>S: outbox 事件 task.created
  S->>S: 周期：派单→预约→规划→指令
  S-->>V: 订单指令（Stream）
  V->>A: VDA5050 order
  A-->>V: 状态/可视化
  V-->>S: 遥测事件（Stream，批量）
  S->>P: 状态变更 + task_event + outbox（同事务）
  P-->>X: 状态反馈事件
  X->>E: POST /external/v2.0/task/status（重试/补偿）
```

**(b) 车辆遥测流**：500 车 × 1Hz 心跳 + 高频可视化，峰值 5000 msg/s。入口在 `rcs-vgw`，按"终态优先、中间态可降采样"分流：任务状态/故障走可靠通道（不降采样），位置/可视化走可丢弃通道（批量合并，仅保留最新）。

**(c) 前端实时流**：`rcs-rt` 从 `rt:stream:{mapId}` 读取增量，按订阅（地图/楼层/区域/场景）过滤，合并 50ms 窗口后推送；客户端持 `lastEventId`，重连时从该 ID 之后续传，超出保留窗口则下发全量快照。

---

## 4. 部署拓扑

### 4.1 拓扑图（单现场）

```mermaid
flowchart TB
  subgraph NET1[车辆网络 VLAN]
    AGV2[500 台 AGV]
  end
  subgraph NET2[办公/外部网络]
    BR2[运维浏览器]
    WMS2[WMS/MES]
  end

  subgraph K8S[Kubernetes 命名空间 rcs-prod]
    ING[Ingress x2]
    P1[rcs-ext x2]
    P2[rcs-api x2]
    P3[rcs-vgw x2]
    P4[rcs-rt x2]
    P5[rcs-sched 主/备]
    P6[rcs-worker x2]
    MQB[MQTT Broker x2]
    MON[Prometheus/Grafana/Loki]
  end

  subgraph DATA2[数据区 独立节点]
    PGM[(PostgreSQL 主)]
    PGS[(PostgreSQL 备 同步复制)]
    RDM[(Redis 主)]
    RDS[(Redis 备 + 3 哨兵)]
  end

  AGV2 -->|MQTT 8883 TLS| MQB
  MQB --> P3
  WMS2 -->|HTTPS 443| ING
  BR2 -->|HTTPS/WSS| ING
  ING --> P1 & P2 & P4
  P1 --> P5
  P3 --> P5
  P5 --> PGM
  P2 --> PGM
  P6 --> PGM
  P5 --> RDM
  P4 --> RDM
  PGM --> PGS
  RDM --> RDS
```

### 4.2 组件与资源规格（基线，可按现场缩容）

| 组件 | 规格 | 副本 | 说明 |
| --- | --- | --- | --- |
| PostgreSQL | 8C/32G，SSD ≥500GB，PG 15+ | 1 主 1 备（同步复制） | 任务/事件分区表；`max_connections=300`，前置 PgBouncer |
| Redis | 4C/8G | 1 主 1 备 + 3 哨兵 | 不开 AOF 亦可（可重建），开 RDB 便于排障 |
| MQTT Broker | 2C/4G | 2 | VDA5050 通道；单节点 500 连接无压力 |
| rcs-sched | 8C/16G | 每分片 2 | 内存世界态；单实例可承载 ≥500 车/1 图 |
| rcs-vgw | 4C/8G | 2 | 5000 msg/s 峰值，批量写 Stream |
| rcs-ext / rcs-api | 2C/4G | 各 2 | 无状态 |
| rcs-rt | 2C/4G | 2 | 单实例支撑 ≥200 并发 WS |
| rcs-worker | 2C/4G | 2 | 补偿/对账/清理 |
| 观测栈 | 4C/8G | 1 套 | Prometheus 15s 抓取，保留 30 天 |

### 4.3 端口与协议

| 方向 | 协议/端口 | 鉴权 |
| --- | --- | --- |
| AGV → Broker | MQTT over TLS 8883 | 一车一账号 + 主题 ACL |
| 外部系统 → `rcs-ext` | HTTPS 443，POST+JSON | IP 白名单 + 可选 HMAC-SHA256 签名 + TLS |
| 浏览器 → `rcs-api` / `rcs-rt` | HTTPS/WSS 443 | JWT（Bearer）+ RBAC |
| `rcs-ext`/`rcs-api`/`rcs-rt` → `rcs-sched` | gRPC 9090（mTLS） | 服务间 mTLS |
| 服务 → PG | 5432（TLS） | 最小权限账号，按模块分角色 |
| 服务 → Redis | 6379（TLS/ACL） | 按前缀分账号 |

### 4.4 高可用与故障接管矩阵

| 故障 | 检测 | 影响 | 接管动作 | 目标时长 | 数据影响 |
| --- | --- | --- | --- | --- | --- |
| `rcs-api`/`rcs-ext`/`rcs-rt` 实例挂 | 健康探针 3s×3 | 该实例请求失败，客户端重试 | LB 摘除 + 剩余实例承接 | ≤10s | 无（无状态） |
| `rcs-sched` 主挂 | PG 租约 5s 未续 | 该地图分片调度暂停 | 备实例抢租约 → 从 PG 重建世界态 → 继续周期 | ≤10s | 状态以 PG 为准，丢失窗口 ≤5s（NFR-007） |
| Redis 主挂 | 哨兵 5s | 缓存/Stream 不可用 | 哨兵升备；期间降级：直读 PG、进程内限流、WS 转轮询 | ≤10s 切换 | 可丢，重建 |
| PostgreSQL 主挂 | Patroni/健康检查 | 写全部失败 | 备库提升；服务重连（连接池重试） | ≤30s（RTO ≤60s） | RPO 0（同步复制） |
| MQTT Broker 节点挂 | 心跳 | 该节点车辆断连 | 车端自动重连另一节点；重连后按订单续传 | ≤心跳周期 | 车端缓存订单 |
| 网络分区（车侧） | 心跳超时（可配，默认 5s） | 车辆判离线 | 释放占用、任务挂起/改派；恢复后对账 | ≤3s 状态置 offline | 以 PG 事件为准 |
| 外部系统长时间不可用 | 回调失败计数 | 终态反馈积压 | 退避重试 → 补偿队列 → 对账补发；不阻塞调度 | 恢复后全量补发 | 终态不丢 |

**99.9% 的算法**：单实例故障由多副本吸收（API/接入/推送）；调度核心主备切换 ≤10s；PG 同步复制 + 定期备份；计划内升级采用"先备后主"滚动，月度停机预算 43 分钟内不占用。

### 4.5 多环境与发布

| 环境 | 用途 | 数据 |
| --- | --- | --- |
| dev | 开发自测 + 单图闭环 | 造数 |
| test | 集成 + 模拟器 500 车压测 + 故障注入 | 造数 + 可重置 |
| staging | 现场影子环境，接真实地图与 Mock 外部系统 | 现场地图副本 |
| prod | 现场生产 | 生产 |

发布：镜像不可变（commit SHA 为 tag），`rcs-api`/`rcs-ext`/`rcs-rt`/`rcs-worker` 滚动发布；`rcs-sched` 先升级备实例、切换后再升原主（NFR-022 滚动升级在途任务不中断）；数据库迁移向前兼容（先加列后删列，两阶段）。

---

## 5. 关键技术选型与权衡

> 团队规则：空仓起步不臆测栈。下表为**建议方案**，标注"待确认"的项需在开工前由用户拍板（第 10 章汇总）。

### 5.1 决策清单（ADR）

| 编号 | 决策点 | 候选 | 建议 | 理由 | 风险/代价 | 状态 |
| --- | --- | --- | --- | --- | --- | --- |
| A-01 | 代码组织 | 微服务 / 模块化单体多进程 | **单仓库 + 模块化单体，按进程拆分** | 领域模型共享、插件接口简单；进程拆分已满足无状态与隔离要求；避免早期分布式事务 | 需靠 CI 与包依赖规则守住边界 | 建议 |
| A-02 | 内部通信 | gRPC / HTTP / 消息队列 | **同步用 gRPC，异步用 Redis Streams** | 低延迟、无新增中间件；Stream 支持消费组与游标 | Redis 不可用时异步链路需降级（有 outbox 兜底） | 建议 |
| A-03 | 事件总线 | Kafka / NATS / RabbitMQ / Redis Streams | **Redis Streams + PG outbox** | 不引入新中间件；outbox 保证不丢，Stream 只作投递通道 | Stream 容量有限，需 MAXLEN 与回源；跨机房不适用（本期单现场） | 建议 |
| A-04 | 车辆协议通道 | MQTT / HTTP+WS | **MQTT（VDA5050 标准）+ 适配插件支持 HTTP/WS 私有协议** | VDA5050 事实标准；Broker 天然支持 500 连接与 TLS | 多一个中间件需运维 | 待确认 |
| A-05 | 调度核心形态 | 无状态多实例共享锁 / 单写者分片 | **地图分片单写者 + 主备** | 消除锁竞争，200ms 周期可控；分片可扩到 2000 车 | 单片为上限，需控制单图车辆数 | 建议 |
| A-06 | 地图存储 | 全规范化 / 全 JSONB / 混合 | **草稿规范化 + 发布快照 JSONB** | 编辑期需增量与并发控制；运行时需原子加载与回滚 | 两套结构需一致性校验 | 建议 |
| A-07 | 大表治理 | 全部单表 / 按时间分区 | **主数据单表 + 事件/轨迹/报文/告警按月或日分区** | `task` 年 10 万级无需分区，唯一约束更简单；高基数写表按时间分区便于 DROP 与裁剪 | 需分区预建与归档自动化 | 建议 |
| A-08 | 前端渲染 | DOM/SVG / Canvas / WebGL | **Canvas 2D（Konva）+ 视口裁剪 + WebWorker 计算** | 500 车 ≥25fps；DOM 节点数爆炸不可行 | 需自研交互层（命中测试、图层） | 建议 |
| A-09 | 契约工具 | 手写 / OpenAPI 生成 / Proto 优先 | **OpenAPI 3（对外+BFF）+ Proto（内部）+ CI 破坏性检查** | SYS-004 要求前端类型生成、破坏性变更拦截 | 双契约需维护映射 | 建议 |
| A-10 | 数据访问 | ORM / 手写 SQL / 代码生成 | **pgx + sqlc** | 类型安全、SQL 可控、性能可预测 | 需维护查询文件 | 建议 |
| A-11 | 鉴权 | Session / 无状态 JWT | **JWT + Redis 吊销名单（降级放行并告警）** | Redis 不可用仍可鉴权（NFR-024） | 吊销有延迟 | 建议 |
| A-12 | 调度算法部署 | 进程内 / 独立服务 | **进程内插件宿主（recover+超时）+ 预留 gRPC 外置插件** | ALG-003 要求 panic 隔离；进程内满足时延 | 无法隔离内存耗尽；v1.1 可外置 | 待确认 |

### 5.2 选型理由展开（关键三项）

**为什么是"模块化单体多进程"而不是微服务**：v1.0 只有 5 类资源、9 类任务、单一现场；拆成 15 个微服务会引入分布式事务、跨服务追踪与联调成本，而性能瓶颈在调度周期而非服务拆分。用"进程级拆分（API/接入/调度/推送/异步）+ 进程内严格包边界"同时拿到隔离与效率。边界靠 6.2 的表级写权限与 CI 依赖检查守住。

**为什么必须"实时链路与规划链路分离"**：若在 200ms 周期内同步做 10000 站点跨 3 层 A*，单次最坏 300ms，必然击穿 P99。因此周期内只做"到你下一个决策点"的短决策（当前段锁、下一段预约、下一指令），全路径规划在独立协程池完成并缓存；路径未就绪时车辆按"已确认走廊段"继续行驶，不空等。这一条同时解释了 200ms 与 300ms 两个指标为何不矛盾。

**为什么禁"缓存承载业务状态"**：NFR-024 要求 Redis 整体不可用仍可调度、P99 增幅 ≤2 倍。若锁、队列、幂等只存 Redis，则不可用即停机。因此：**锁与队列是调度核心内存结构（可从 PG 重建），幂等靠 PG 唯一约束，Redis 只存"结果副本"**。

---

## 6. 模块划分与职责边界

### 6.1 模块清单

| 模块 | 代码包 | 职责 | 拥有的数据（写权限） | 对外接口 | 明确不做 |
| --- | --- | --- | --- | --- | --- |
| 空间模型 | `space` | 地图→楼层→区域→站点/库位→边→通道的统一寻址与几何计算 | 只读 | 库内 API | 不做 I/O、不做业务规则 |
| 地图文档 | `mapdoc` | 建图 CRUD、静态校验、版本发布/回滚、导入导出、点位映射、变更影响分析 | `map`、`map_version`、`map_station`、`map_edge`、`map_area`、`map_floor`、`map_location`、`map_point_mapping` | `/api/v1/maps/*` | 不做调度决策 |
| 场景与区域 | `scn`、`are` | 场景配置与隔离、区域层级/容量/准入/状态、区域权限绑定 | `scene`、`scene_binding`、`map_area`（状态列） | `/api/v1/scenes/*`、`/api/v1/areas/*` | 不做路径规划 |
| 车型与车队 | `fleet` | 车型能力模型、车辆生命周期、状态映射、令牌、控制指令 | `vehicle_type`、`vehicle`、`vehicle_command`、`vehicle_state_history` | `/api/v1/vehicles/*`；gRPC `FleetService` | 不直接连车（经 vgw） |
| 车辆接入 | `vgw` | VDA5050/私有协议适配、连接与保活、订单下发确认、遥测归一化、降级 | `vehicle_session`、`vehicle_order` | MQTT 主题、gRPC `VehicleLink` | 不做调度决策 |
| 任务 | `task` | 任务创建/幂等、多动作展开、状态机（唯一写者）、队列与阻塞原因、时间线 | `task`、`task_action`、`task_event`、`idempotency_record` | gRPC `TaskService`；`/api/v1/tasks/*` | 不做派单 |
| 调度与派单 | `dispatch` | 调度周期编排、候选集过滤（硬约束）、派单算法调用、指令生成 | `dispatch_log` | 内部 | 不做路径搜索 |
| 路径规划 | `plan` | 图构建、代价模型、单层/跨层规划、缓存、重规划触发 | `replan_event` | 插件接口 `PathPlanner` | 不做锁管理 |
| 交通管制 | `traffic` | 点/段/区锁、路口互斥、单向规则、死锁检测与解除、让行 | `traffic_lock_event`、`deadlock_event` | 插件接口 `TrafficController` | 不决定任务优先级 |
| 资源内核 | `res` | 五类资源统一语义、预约/占用/释放、泄漏检测、库位状态 | `resource`、`resource_occupancy`、`resource_state_history` | 插件接口 `ResourceDriver`；`/api/v1/resources/*` | 不做电梯流程编排 |
| 电梯 | `elev` | 电梯建模、呼梯—进梯—选层—出梯七阶段、异常处置、容量排队、人工介入 | `elevator`、`elevator_trip` | gRPC `ElevatorService` | 不实现梯控协议（适配层） |
| 充电 | `charge` | 阈值策略、桩分配与排队、充放电会话、机会充电中断 | `charging_session` | 插件接口 `ChargingPolicy` | 不做在途低电量（v1.1） |
| 对外协议 | `extgw` | 9 个协议接口、校验、幂等、错误码、签名、回调、补偿、对账、Mock | `ext_client`、`ext_callback`、`ext_message_log` | `/ep/rcs/v2.0/*`、`/external/v2.0/*` | 不做业务决策 |
| 实时推送 | `realtime` | 订阅过滤、增量合并、断线续传、降级轮询 | `rt` Stream（Redis） | `/ws/v1`、`/api/v1/realtime/*` | 不写业务表 |
| 告警与通知 | `alarm` | 规则引擎、分级、抑制、生命周期、通知渠道 | `alarm_rule`、`alarm`、`alarm_event`、`notify_*` | `/api/v1/alarms/*` | 不自动恢复任务（G-15：显式动作） |
| 配置 | `cfg` | 参数定义、校验、热生效、变更留痕 | `config_item`、`config_change_log` | `/api/v1/config/*` | 不缓存业务状态 |
| 身份与审计 | `iam` | 登录、RBAC、区域 ACL、审计只追加 | `user`、`role`、`permission`、`user_role`、`role_permission`、`area_acl`、`audit_log` | `/api/v1/auth/*`、`/api/v1/audit/*` | 审计不经 Redis |
| 观测 | `obs` | 结构化日志、指标、链路、健康检查 | — | `/internal/health`、`/metrics` | 不写业务表 |
| 算法宿主 | `algo` | 插件注册、调用、超时、panic 隔离、输出校验、降级、决策留痕 | `algo_plugin`、`plugin_degrade_event`、`plugin_decision_log` | Go 接口（见算法契约） | 不直接访问 DB/Redis |

### 6.2 边界规则（可检查的硬约束）

1. **一表一主**：只有上表"拥有的数据"列中的模块可写该表；其余模块只读或经接口。CI 用 `sqlc` 查询归属清单 + 代码评审检查跨包 SQL。
2. **状态唯一出口**：`task.status` 仅 `task` 模块可写；其他模块只能提交"状态变更请求"（带 `expected_status`、`source`、`reason`），由 `task` 做状态机校验与事务提交（SYS-005）。
3. **调度核心不暴露运行时状态**：`rcs-api` 只经 gRPC 只读查询或读 PG；不得直接读 `rcs-sched` 内存（SYS-003 判据 3）。
4. **算法插件纯函数**：不得访问 DB/Redis/网络，不得修改入参；输出必须通过宿主校验（ALG-003）。
5. **接入层不写业务表**：`rcs-vgw` 只写 `vehicle_session`/`vehicle_order` 与发事件；任务状态由 `rcs-sched` 写。
6. **审计独立事务**：危险操作（NFR-018 六类）在业务事务内写 `audit_log`，审计账号仅 INSERT。

### 6.3 调度核心内部结构

```
rcs-sched（每地图分片一个实例组）
├── ShardLeader        租约（PG advisory lock + 心跳续约），主备切换
├── WorldState         只读快照 + 单写者更新
│   ├── vehicles map[VehicleID]*VehicleRuntime
│   ├── tasks    map[TaskID]*TaskRuntime（仅活跃态）
│   ├── locks    LockTable（站点/边/区/路口）
│   ├── resources map[ResourceID]*ResourceRuntime
│   └── elevators map[ElevatorID]*ElevatorRuntime
├── CycleLoop          事件驱动 + tick（默认 100ms）
├── AlgoHost           派单/规划/管制/充电 四类插件宿主
├── PlannerPool        规划协程池（并发 = CPU 核数），结果写回缓存
├── Egress             指令/事件批量写出（vgw Stream + outbox）
└── Snapshotter        每 5s 落一次世界态快照（PG，供快速重建）
```

**WorldState 重建顺序**（决定 RTO）：① 读取 `map_version.snapshot`（内存图）② 读取未终结任务 + 最近 `task_event` ③ 读取 `resource_occupancy`（未释放）④ 读取车辆在线态与最后位置 ⑤ 读取 `elevator_trip` 进行中流程 ⑥ 重放 `outbox_event` 中未消费事件 ⑦ 重建锁表（按任务位置与预约）→ 进入周期。实测目标 ≤10s（500 车、20k 站点）。

---

## 7. 关键机制设计

### 7.1 调度周期（200ms 预算分解）

周期触发：**事件驱动 + 100ms tick**（可配 50–200ms）。500 车时每 tick 平均处理 50 条遥测与若干任务事件，批量入队避免逐条唤醒。

| 阶段 | 内容 | 预算（P99） | 超限处理 |
| --- | --- | --- | --- |
| ① 摄入 | 遥测/事件出队、去重（按 eventId）、按车辆保序 | 20ms | 队列水位超阈值 → 中间态降采样，终态不丢 |
| ② 世界态更新 | 车辆位置/电量/状态、资源状态、任务阶段 | 30ms | 只更新脏对象 |
| ③ 候选与派单 | 硬约束过滤 + 派单插件（≤20ms） | 30ms | 插件超时 → 降级默认算法并告警 |
| ④ 路径获取 | 查缓存；未命中则触发异步规划并跳过本拍 | 20ms | 未就绪则维持当前走廊，不阻塞 |
| ⑤ 锁与预约 | 交通管制插件 + 资源预约（≤10ms） | 40ms | 失败退避，记 reason |
| ⑥ 输出 | 指令/事件批量写出（Stream + outbox） | 30ms | 批量合并，失败由 outbox 重投 |
| ⑦ 余量 | GC/抖动/长尾缓冲 | 30ms | — |
| **合计** | | **200ms** | 长尾 >1s 视为缺陷（NFR-002） |

**长尾治理**：单周期有硬截止（`context.WithTimeout`），未完成事项顺延下一拍；不允许同步磁盘 I/O（快照异步）；不允许无界循环（候选集上限 200 车/任务）；每阶段打点 `rcs_cycle_stage_duration`。

### 7.2 路径规划（300ms 判据的支撑）

| 措施 | 说明 |
| --- | --- |
| 内存图 | 发布快照构建 CSR 邻接表（站点→边索引），原子指针切换（MAP-009 在线变更不锁图） |
| 分层搜索 | 楼层内子图 + 垂直通道连接点；跨 3 层 = 3 段 + 通道选择，避免全图展开 |
| 启发式 | A* + 地标（ALT）预处理，10000 站点典型 <20ms |
| 代价模型 | 长度/限速（按车型）/道路等级/转弯/拥堵/电梯等待；权重可配（SCH-002 判据 1） |
| 缓存 | key=`(mapVersion, from, to, vehicleType, weightHash)`，TTL 5s，LRU 5 万条；拥堵因子 1s 刷新不参与 key |
| 异步与预取 | 派单成功后立即预取到取货位的路径；跨层任务预取电梯候选 |
| 结果校验 | 站点/边存在、方向、车型可通行、起终点一致；非法即失败并降级（ALG-003 判据 3） |
| 预算 | 插件硬超时 250ms，宿主开销 ≤50ms，合计 P99 ≤300ms |

### 7.3 资源统一语义与死锁避免

**统一资源接口**（SYS-001/RES-001）：`Kind` ∈ {robot, door, charger, conveyor, elevator}；`State` 见附录 B.3；操作 `Reserve`、`Occupy`、`Release`、`Fault`、`Reset`，全部带 `deadline`、`lease`、`taskId`、`holderId`。语义约束：

- 预约（Reserve）不改变对外的"占用"可见性，但阻止他人预约；占用（Occupy）需在租约内完成，超时自动回滚预约。
- 一次任务流程内多资源按依赖顺序申请：**站点 → 路段 → 门/线体 → 电梯 → 充电桩**；跨类型原子预约使用"按序申请 + 全局超时 + 逆序回滚"，避免两资源交叉等待（RES-006）。
- 释放触发四场景：任务完成/取消/车辆离线/预约超时（RES-007）；释放在同一事务内更新 `resource_occupancy.released_at` 并提交后失效缓存。
- 泄漏检测：`now - started_at > threshold` 的未释放记录，每 30s 扫描告警（RES-005/007）。

**死锁**：维护 wait-for 图（车辆 → 目标锁/资源）。每周期检测环；解除策略按"低优先级先让行 → 等待时长最久者优先 → 回退到上一站点"；全过程记 `deadlock_event`。60s 兜底：强制回退释放（FLR-005/RES-006/SCH-004 判据）。

### 7.4 任务状态机与单一状态出口

8 状态、4 终态、非法流转拒绝（SCH-007）。实现要点：

- 状态迁移表内置校验，`UPDATE task SET status=$1, version=version+1 WHERE id=$2 AND status=$3`（乐观锁），影响行数 0 即冲突重读。
- 每次成功变更：同事务写 `task_event`（含 `source`=vehicle/system/manual、`operator`、`reason`、`occurred_at`）+ 写 `ext_callback`（终态必有且仅一次，唯一键 `(task_id, status_seq)`）+ 写 `outbox_event`。
- 非取放类 7 类任务按附录 D-14：动作开始置 `load`、收尾置 `unload`、终结置 `finished`；车端拒绝则不建任务或直接 `failed`（SCN-002 判据 2）。

### 7.5 可靠事件、补偿与对账

| 机制 | 实现 | 满足条目 |
| --- | --- | --- |
| 事务性 outbox | 业务事务内写 `outbox_event`；投递器轮询未发布记录 → Redis Stream → 标记 `published_at` | EXT-011 判据 5、NFR-007 |
| 至少一次 + 幂等 | 消费方按 `event_id` 去重（Redis SETNX 24h + 业务唯一约束） | NFR-009 |
| 回调重试 | `ext_callback` 状态机 pending→sent/failed，指数退避（1s/5s/30s/2m/10m，可配），超限进 `compensating` | EXT-007、EXT-011 |
| 乱序防护 | 回调携带 `status_seq`，外部按 ReqId 去重；本系统收到车端乱序上报时按状态机忽略倒退并记录 | EXT-011 判据 3 |
| 对账 | 每小时（可配）比对"PG 终态任务"与"已成功反馈"，输出差异清单并补发 | EXT-018 |
| 重启续跑 | 补偿状态在 PG，`rcs-worker` 用 `FOR UPDATE SKIP LOCKED` 抢占 | EXT-011 判据 5 |

### 7.6 实时推送与断线追平（UI-011）

| 机制 | 说明 |
| --- | --- |
| 通道 | 单条 WSS `/ws/v1`，多路复用订阅（`map`/`floor`/`area`/`scene`/`task`/`alarm`） |
| 事件序号 | 每条事件带全局 `eventId`（ULID，时间有序）+ `mapId` + `type`，写入 `rt:stream:{mapId}` |
| 增量合并 | `rcs-rt` 按 50ms 窗口合并车辆位置（同车仅最新），任务/告警不合并 |
| 续传 | 客户端持 `lastEventId`；重连发送 `resume`，服务端从该 ID 之后读 Stream（保留 ≥10 万条 ≈ 500 车 5 分钟以上） |
| 追不上 | 游标早于 Stream 起点 → 下发 `snapshot`（当前车辆/任务/资源快照 + `snapshotEventId`） |
| 跨实例 | 任意 `rcs-rt` 实例都能读同一 Stream → 重连到别的实例仍可续传（判据 4） |
| 降级 | WS 不可用 → 前端按 ≥3s（可配）轮询 `/api/v1/realtime/snapshot?since=`，界面明确提示"降级模式" |
| 订阅过滤 | 服务端按连接声明的 `mapId/floorId/areaIds` 过滤，越权区域不下发（ARE-005） |

### 7.7 缓存边界与降级（NFR-024/010）

| 规则 | 落地 |
| --- | --- |
| 无 TTL 即违规 | 所有键必须设置 TTL；CI/日检脚本 `SCAN` 校验，输出违规清单 |
| 旁路缓存 | 先写 PG 提交 → 删除/更新缓存；读未命中回源 |
| 单写事务强一致 | 任务状态、资源占用、库位变更仅在本模块事务内保证 |
| 跨服务最终一致 | 事件 + 幂等 + 对账 |
| Redis 不可用 | 熔断开关（连续失败 3 次 / 5s）→ ① 任务读走 PG ② 限流降级为实例内令牌桶 ③ WS 转轮询 ④ 幂等走 PG 唯一约束；恢复后自动半开 |
| 热点过期 | TTL 加 ±10% 抖动；空值缓存 30s 防穿透；单飞（singleflight）防击穿 |

### 7.8 分片与水平扩展（NFR-011）

- 分片键：`map_id`。一个地图 = 一个调度分片，分片内单写者。
- 路由：`rcs-ext`/`rcs-api` 依据任务/地图解析分片地址（配置中心 + 租约表 `sched_shard_leader`）。
- 扩容：新增地图 → 新分片实例组；单图车辆超阈值（建议 >600）→ 需拆图或提升分片规格（明确记录为容量边界）。
- API 实例 2→4：无状态 + 共享 PG/Redis，吞吐线性（判据 ≥80%）。
- 单分片故障只影响该地图任务（判据 2）。

### 7.9 安全、审计与可观测

| 主题 | 设计 |
| --- | --- |
| 认证 | 浏览器 JWT（30min）+ 刷新令牌；外部系统 `ClientId` + IP 白名单 + 可选 HMAC 签名；服务间 mTLS |
| 授权 | RBAC（附录 G 六角色）+ 区域 ACL（`area_acl`）；前后端双重校验（NFR-017） |
| 审计 | 六类危险操作 100% 写 `audit_log`（操作人/时间/对象/前后值/IP），表只追加，业务账号无 UPDATE/DELETE |
| 传输/存储 | 全链路 TLS；口令 Argon2id 哈希；导出脱敏；Redis ACL + 无明文密钥 |
| 日志 | 结构化 JSON，字段含 `traceId`/`taskId`/`vehicleId`/`shardId`；敏感字段脱敏；保留 30 天 |
| 链路 | OpenTelemetry：外部请求 → 入队 → 调度决策 → 车端指令 → 状态反馈，按 `taskId` 可还原（NFR-014，查询 ≤3s） |
| 指标 | Prometheus 15s，看板按实例/地图/区域下钻（NFR-015）；指标口径唯一出处为 SRS 附录 F |
| 健康 | `/healthz`（进程）、`/readyz`（PG/Redis/分片租约/MQTT），不就绪即摘流；探针无副作用（NFR-016） |

---

## 8. 规模、性能与可用性支撑方案

### 8.1 指标 → 机制 → 证据

| 指标 | 判定线 | 支撑机制 | 验证方式 |
| --- | --- | --- | --- |
| 500 车在线 | ≥500 台，5 分钟批量接入 | vgw 批量注册 + 连接池预热 + 事件分片消费；接入限速（500 台/5min = 1.7 台/s） | 模拟器压测（NFR-023） |
| 调度周期 | P99 ≤200ms，无 >1s | 7.1 预算分解 + 单写者 + 事件驱动 + 规划异步化 + 有界队列 | 500 车压测 + 看板 |
| 100→500 车退化 | 增长 ≤2 倍 | 周期成本与车辆数近似线性，但单拍批量处理 + 索引化候选集（按区域/车型分桶）控制常数项 | 两档压测对比 |
| 路径规划 | P99 ≤300ms（10k 站点/3 层） | 7.2 分层 + ALT + 缓存 + 异步 | 规划基准测试 + 压测 |
| 对外接口 | 50 TPS P99 ≤300ms，错误率 <0.1% | 写路径 1 事务（任务+事件+outbox）+ 读路径缓存/索引；连接池 + PgBouncer；限流 200 TPS 令牌桶 | 接口压测 |
| 遥测吞吐 | ≥2000 msg/s，峰值 5000 | vgw 批量（50ms/批）+ Stream 分片 + 中间态降采样 + 有界 channel（背压） | 模拟器峰值压测 |
| 前端 500 车 | ≥25fps，增量 ≤1s，首屏 ≤2s | Canvas + 视口裁剪 + 图层开关 + 50ms 合并 + 虚拟列表 + 路由分包 | 前端性能走查 |
| 可用性 | ≥99.9%/月，接管 ≤10s | 4.4 故障矩阵 + 主备租约 + 多副本 | 杀进程/断网演练 |
| 故障恢复 | RTO ≤60s，RPO ≤5s | 世界态重建顺序 + 5s 快照 + outbox 重放 | 强杀重启演练 |
| 缓存降级 | P99 增幅 ≤2 倍 | 熔断 + 直读 PG + 本地限流 | Redis 停机演练 |
| 数据一致性 | 并发 100 次仅 1 任务；脏缓存 ≤5s 纠正 | PG 唯一约束 + 乐观锁 + 缓存失效 + 巡检任务 | 注入 + 巡检 |

### 8.2 容量估算（用于规格与分区）

| 对象 | 估算 | 依据 |
| --- | --- | --- |
| 任务量 | 10 万/年（峰值 3000/日） | UI-003 判据（10 万条任务规模）；现场高频短任务 |
| `task_event` | 每任务 6–10 条 → 100 万/年 | 8 状态 + 动作事件 |
| 遥测 | 2000 msg/s × 86400 ≈ 1.7 亿/日（**不落库**，仅最新态 + 聚合） | NFR-004；轨迹另存 |
| 轨迹点 | 500 车 × 0.2Hz × 86400 ≈ 860 万/日，保留 90 天 ≈ 7.8 亿（分区 + 压缩） | NFR-013 |
| 地图快照 | 单图 20k 站点 ≈ 20–60MB JSONB（压缩后 ~10MB） | MAP-001/006 |
| PG 容量 | 首年 ≈ 300–500GB（含索引与轨迹） | 上述合计 |

### 8.3 性能设计红线（评审检查项）

1. 调度周期内禁止：同步全图搜索、同步 HTTP 调用、同步磁盘写、无界循环、无超时的锁等待。
2. 任何循环内禁止：逐条 SQL（必须批量或 `CopyFrom`）、逐条 Redis 往返（必须 pipeline）。
3. 任何缓存读必须能回源；任何 Redis 写失败不得导致业务失败（除限流计数）。
4. 所有 goroutine 必须有 `context` 与退出路径；所有 channel 必须有界。
5. 所有对外调用必须有超时 + 重试 + 幂等键。

---

## 9. 116 条需求落位说明

逐条映射见 [traceability.md](traceability.md)，此处只给分布结论：

| 承载位置 | 条目数（约） | 说明 |
| --- | --- | --- |
| 调度核心（dispatch/plan/traffic/res/elev/task/charge） | 42 | SCH 全 9、RES 全 9、FLR 7、CHG 2、SYS-001、SCN-002/003、ALG 2 等 |
| 地图与空间（space/mapdoc/are/scn） | 19 | MAP 10、ARE 5、SCN-001、SYS-002、FLR-006 可视化支撑 |
| 接入与车队（vgw/fleet） | 9 | VEH 9 |
| 对外协议（extgw） | 15 | EXT 15 |
| 前端与推送（api/rt/fe） | 10 | UI 10 |
| 观测与运维（alarm/obs/cfg/iam） | 5 | NET 5 |
| 横切非功能（全部模块） | 23 | NFR 23 |
| **合计** | **116** | 无遗漏、无越界（v1.1 条目不在架构内承诺） |

---

## 10. 风险、假设与待确认决策

### 10.1 待用户确认的架构决策（阻断开工）

| 编号 | 决策 | 建议 | 若不确认的影响 |
| --- | --- | --- | --- |
| Q-1 | 是否接受"模块化单体多进程"而非微服务 | 接受 | 服务拆分将改变仓库结构、部署与联调方式 |
| Q-2 | 是否接受"Redis Streams + PG outbox"作为事件总线 | 接受 | 若要求 Kafka/NATS，需新增中间件与运维 |
| Q-3 | 车辆接入是否采用 MQTT Broker（VDA5050 标准通道） | 接受 | 若仅允许 HTTP/WS，需自研长连接网关，VDA5050 兼容性下降 |
| Q-4 | 算法插件是否进程内（recover + 超时） | 接受（v1.1 可外置） | 若要求进程隔离，需引入插件进程与 IPC，时延与复杂度上升 |
| Q-5 | 部署形态：K8s 还是 Docker Compose | K8s（小现场可 Compose） | 影响高可用与滚动升级实现 |
| Q-6 | 地图运行时只用"发布快照"，草稿表仅供编辑 | 接受 | 若要求运行时读草稿，将破坏原子加载与回滚 |

### 10.2 架构级风险

| 编号 | 风险 | 影响 | 缓解 |
| --- | --- | --- | --- |
| AR-01 | 单地图车辆数超过 600，单分片周期逼近 200ms | NFR-002 | 容量红线监控 + 拆图方案（v1.1）；压测提前暴露 |
| AR-02 | 梯控/门/线体协议未定义（R-02、G-05） | FLR/RES 无法真机联调 | 适配层 + 模拟器（NFR-023）；协议差异隔离在 `ResourceDriver` |
| AR-03 | VDA5050 各车型实现差异 | VEH-002/003 | 适配插件 + 一致性测试套件；车端错误码映射表 |
| AR-04 | Redis 被开发误用为事实源 | NFR-024 | 键清单评审 + 无 TTL 巡检门禁 + 代码评审红线 |
| AR-05 | 外部系统不可用导致反馈积压 | EXT-011/018 | 异步 + 补偿 + 对账 + 告警；回调不阻塞调度 |
| AR-06 | 前端 500 车渲染不达标 | UI-002/NFR-005 | Canvas + 裁剪 + 降采样；早期原型压测 |
| AR-07 | 分区表与在线查询冲突 | NFR-013 | 热表保留 3 个月 + 归档表；查询强制时间范围 |

### 10.3 关键假设（沿用范围基线）

A-01 一部署一现场；A-02 500 车验收、2000 车为扩展目标；A-04 统一 VDA5050 接入；A-07 PostgreSQL 唯一事实源；A-10 500 车由模拟器驱动验收。假设不成立时的架构影响见范围基线 5.5。

---

## 11. 实施顺序（与版本规划 M1–M4 对齐）

| 批次 | 架构任务 | 交付物 | 完成标志 |
| --- | --- | --- | --- |
| M1 地基 | 空间模型、地图模型、资源抽象、状态机、分层与缓存边界、OpenAPI/Proto 骨架 | `space`/`domain`/`task` 核心、表结构 v1、契约 v1 | 模型评审通过 + 建表迁移可执行 |
| M2 单域贯通 | 地图编辑发布、车辆接入、单层调度闭环、派单/规划/管制/资源 | 单图 50 车跑通"下发→执行→反馈" | 单图端到端 + 调度周期达标 |
| M3 跨层与多域 | 电梯全流程、区域、多场景、多地图、在线变更 | 三类场景端到端 | J-1 通过 |
| M4 接口与验收 | 对外 9 接口、前端、告警、压测与演练 | 压测报告、演练记录、联调记录 | J-2～J-5 通过 |

**强制排序**：`SYS-002 → MAP-001 → (FLR-001/ARE-001/VEH-001) → SCH-002/003 → RES-001～007 → SCH-007 → EXT-002～007`。接口层先行的排期不批准。

---

## 12. 变更记录

| 版本 | 日期 | 变更人 | 变更内容 |
| --- | --- | --- | --- |
| v1.0 | 2026-12-17 | 架构师 | 首版：总体架构、部署拓扑、选型 ADR、模块划分与边界、七项关键机制、性能与可用性支撑、116 条落位结论、待确认决策 |
