# 出站 LLM 脱敏网关：架构与分期规划

本页回答以下问题：

- Rmask 为什么要在个人 App 之外，再做一个企业多租户的**出站 LLM 脱敏网关**；
- 网关和个人 App 怎样共用同一个引擎，各自负责什么；
- 协议适配、多租户隔离、还原授权、存储与失败语义分别怎么设计；
- `core/` 需要做哪些最小的增量改动；
- 按什么顺序交付，每一阶段凭什么证据验收。

状态：**Phase 0 MVP 已实现**，本地测试和 20 万条映射的 Redis 8 压测均已通过；**Phase 1 / Phase 2 仍在规划中**。实现与本页设计的差异、已落地的契约、实测数据和尚未完成的验证项，见 [§8](#8-phase-0-实现状态与实测)。

- §1–§7 是设计，保留了当初的「提议」措辞；凡是 §8 已给出实现名称或数值的地方，以 §8 为准。
- 产品行为和已有承诺以 [README.zh-CN.md](../README.zh-CN.md) 为准，模块归属见 [architecture.md](architecture.md)，规则强度见 [engineering-standards.md](engineering-standards.md)。本页与这三份文档冲突时，以它们为准。需要同步修改的条目列在 [§7.4](#74-实施时需同步的文档)。
- 本版已按交叉审查意见修订，各项意见对应的章节见[附录](#附录交叉审查修订对照)。

> **2026-12-17 维护者决定（部分取代下文）**：
>
> - **不做网关插件**。§7.3 中「抽成公共模块，嵌入 Envoy ext_proc、Higress、Kong 等已有网关」的设想不再实施。Rmask 提供脱敏能力、本地脱敏服务和 macOS App；集成方自行选择接入方式：引用库，或者把服务放在自己的网关前面（见 [integration.md](integration.md)）。
> - **可复用层已经抽出**：协议适配、请求事务、存储接口与内存实现、身份、还原授权、密钥、Known、审计移到独立模块 `llm/`（`rmask/llm`，仅标准库 + `rmask/core`），本页中的 `gateway/internal/protocol`、`internal/proxy` 的请求流程等，现在分别在 `llm/protocol`、`llm/filter` 等包里（§8.1 有对照）。`gateway/` 保留为 `llm/` 之上的多租户参考部署。
> - **维护者已批准 App 的本地代理**：§2.3 和 §7.3 中「App 本地代理模式需维护者另行决定」已经过时。新增模块 `local/`（`rmask/local`，本地单用户服务与 `rmask` CLI），App 内嵌它作为可选的本地代理，默认关闭。§1.2 中 App「不发起任何网络请求」的承诺相应改为：代理关闭时 App 不监听端口、不发起网络请求；用户打开代理后，App 在回环地址上监听并把脱敏后的请求转发给配置的上游。
> - 下文的历史设计不改写，被取代的条目在原处标注。

## 1. 定位与背景

### 1.1 为什么不再以 MCP Server 作为主防线

README.zh-CN.md「未来：模型与 MCP」原本计划由 MCP Server 引用 `rmask/core`，在 Agent 的工具入口完成脱敏。这条路有一个结构性缺口：Agent 读文件、执行终端命令、读取已有上下文时，都可以不经过 MCP 工具，于是明文进入模型上下文，再随 LLM 请求发出。只守工具入口，挡不住这条通道。

所以把边界改到**出站 LLM 调用**。Agent 读进上下文的内容，最终都会进入发往模型的请求，在这里拦截，与内容从哪个入口进来无关。这个结论有两个前提：

- 只覆盖网关能识别的文本字段。图片、PDF 等不可扫描的媒体按 D3 原样透传并记入审计，因此不在保护范围内；
- 只覆盖经过网关的 LLM 调用。

### 1.2 双形态

| 形态 | 面向 | 形式 | 关键承诺 |
|---|---|---|---|
| 个人 App（`app/`，已有） | 个人开发者 | macOS 应用，手动粘贴脱敏、手动粘贴还原 | 离线运行，不发起任何网络请求；映射存在本机 `vault.bin`（**已被取代**：App 现在有默认关闭的本地代理，见文首 2026-12-17 说明） |
| 企业网关（`gateway/`，规划） | 公司内部团队 | 可部署的多租户服务。客户端把 `ANTHROPIC_BASE_URL` / `OPENAI_BASE_URL` 指向网关 | 只处理 LLM 出站流量；请求侧 fail closed；按租户和 principal 隔离 |

两种形态共用 `core/` 中的检测、脱敏、还原逻辑，以及占位符契约 `RMASK_<KIND>_<id>`，两者独立演进：网关的需求不能削弱 App 的离线、极简特性，App 的单文件映射库也不进入服务端。

## 2. 设计目标、非目标与威胁边界

### 2.1 已拍板的决策

| 编号 | 决策 |
|---|---|
| D1 威胁边界 | 只保护**经网关发往上游 LLM 的请求与响应**，不做全流量 TLS 拦截，也不做通用出站 DLP。非 LLM 出口（例如 Agent 在终端里 `curl` 外发）由公司网络出站策略和防火墙负责。 |
| D2 协议 | MVP 支持三类端点：Anthropic Messages、OpenAI Chat Completions、OpenAI Responses。定义统一的协议适配器（Protocol Adapter）接口。新增厂商协议（Gemini、Bedrock、Vertex）或协议无关的 `/v1/mask`、`/v1/restore` 时，**复用核心引擎、存储与授权**；但新厂商的认证、请求签名和路由，仍需在网关层单独集成。 |
| D3 不可扫描内容 | 本期不对图片、PDF、`data:` base64、`file_id`、音视频做脱敏。默认策略为 `allow_with_audit`：不扫描，原样透传，审计中记录不可扫描块的数量和 MIME 类型。租户可以改成 `on_unscanned_media: reject`。 |
| D4 还原 | 对有授权的调用方，正文和 tool 参数默认全部还原。**脱敏能力**与**还原权限**是两个独立维度：脱敏能力在出站边界按租户策略强制执行；还原权限可以按 principal、角色、虚拟 Key、端点、工具名分别授予。不提供任何独立的明文查询接口。 |
| D5 结构与存储 | `core/` 保持零第三方依赖。新建独立 Go 模块 `gateway/`，协议适配先放在 `gateway/internal/protocol`。作用域上限为 `tenant + principal`。存储采用持久化后端，配合大容量和长滑动 TTL。作用域内用带密钥的 HMAC 生成确定性 ID。会话已冷或映射已过期时，不拒绝请求，直接重新脱敏。短值回流沿用 8 字节门槛。 |

关于隐私强度的总原则：参照 Magpie 的成熟做法，同时守住企业多租户的隔离底线，不为极端的隐私要求牺牲日常可用性。

### 2.2 目标

- 客户端零改造接入：Claude Code、Codex 等支持自定义 base URL 的客户端，只需改一个环境变量。
- 请求侧 fail closed：脱敏、自检、映射提交、续接授权中任意一步失败，请求都不发往上游。
- 同一作用域在**映射保留期内**，同一逻辑值始终映射到同一个占位符，以权威映射为准，这样 Prompt Cache 能命中，模型看到的历史也前后一致。映射过期之后，确定性重算只能做到「有条件复用」，条件见 [§5.6](#56-作用域内确定性-id)。
- 旧历史的字节不因后来的知识而改变：同一作用域、同一上游路由内，已经发出过的文本节点按「已发送文本记录」原样重发（[§8.6](#86-已发送文本记录sent-memo)）。某个值在会话中途才被识别、从同作用域的其他会话学到、或者租户策略变更时，上游看到的前缀不会从那条历史消息开始改变，Prompt Cache 不必每轮重写。记录过期、被容量淘汰、校验不通过或者读不到时，该节点按当前规则重新脱敏，缓存从那里失效，但不会因此多发明文。
- 跨租户、跨 principal 的映射互相不可见，在密码学层面也互相解不开。
- 日志、审计、指标和错误信息中都不出现明文。

### 2.3 非目标

- 非 LLM 出口的 DLP，例如终端 `curl`、浏览器、git push。
- 对媒体内容做 OCR 或文档解析后再脱敏（D3）。
- 先把请求发往自家后端、再转发模型的 IDE 工具：如果改 base URL 后模型请求仍不经过网关，就不在覆盖范围内。
- 按占位符查明文、列出映射原值、管理员「查看原值」这类接口（D4）。
- 改变个人 App 的形态或承诺。App 的本地代理模式放到 Phase 2 评估，见 [§7.3](#73-phase-2-v2-生态扩展)。（**已被取代**：维护者已批准 App 的本地代理，见文首 2026-12-17 说明。）

### 2.4 已知安全边界

以下边界必须如实告诉用户。

| 边界 | 说明 | 缓解或取舍 |
|---|---|---|
| 非 LLM 出口 | 网关不处理 Agent 自己发起的网络请求 | 由公司出站策略和防火墙负责（D1） |
| 检测边界 | 规则识别不到的值不会被脱敏，与 README.zh-CN.md「安全边界 · 检测边界」相同 | 租户可配置「总是脱敏」的词和自定义规则（`policy.Config`） |
| 不可扫描媒体 | 默认原样透传，图片或 PDF 里的密钥会到达上游 | 审计记录数量和 MIME 类型；高敏团队可设为 `reject`（D3） |
| `file_id` 媒体引用 | 引用的是上游已存储的文件。由于全租户共用同一个上游凭据，网关无法确认该文件由谁上传、是否扫描过，因此存在上游跨会话、跨 principal 引用未扫描内容的剩余风险 | 按 D3 默认 `allow_with_audit`，审计中单独计数；高敏团队设为 `reject`。Phase 1 评估 Files API 归属登记 |
| 短值回流 | 网关把值还原后，该值会作为历史随下一轮请求发出。`engine` 对已知值的复用只覆盖长度 ≥ `knownKeyLen = 8` 字节且满足 `repeatable` 的值（见 [engine.go](../core/engine/engine.go) 的 `knownSpans` 和 `Analyze` 第 3 步）。没有字段名、也不够独特的值（如 `admin`、`sunshine`），如果在下一轮的位置上规则识别不到，就会以明文发往上游 | 默认沿用这个门槛，与 Magpie 的 `minKnown = 8` 一致，以免把 `admin`、`root` 这类常见短词在对话和代码里大面积替换。租户可开启 `remask_restored_short_values`（[§5.9](#59-短值回流与冷会话)） |
| 冷会话或映射过期 | 映射过期后，旧会话历史中已经还原的值，只有规则能再次检出的才会重新脱敏，其余的情况与上一行相同 | 持久化存储，容量大、滑动 TTL 长，日常使用中很难把仍在进行的会话淘汰掉（[§5.7](#57-存储接口与原子提交)） |
| 存储故障导致的写丢失 | Redis 的持久化和故障转移不能承诺强一致、零丢失（[§5.7](#57-存储接口与原子提交)）。丢了映射，对应占位符就无法还原（fail safe）；丢了「已还原标记」，短值重新脱敏就可能漏掉；丢了续接归属，后续续接会被拒绝 | 规定 RPO，提交结果不确定时用幂等键核查；需要更强持久性的租户在 Phase 1 改用 PG |
| 提示注入外泄 | 恶意内容可能诱导模型把占位符写进外发类工具的参数，网关还原后，Agent 执行这个工具就把真实值带出去了 | 按工具名关闭还原，用工具拒绝清单或允许清单实现（[§5.4](#54-脱敏能力与还原权限分离)） |
| 已发送文本按原样重发 | 同一作用域（tenant + principal，按会话收窄时含会话）、同一上游路由内，之前发过的文本节点再次出现时，按当时的样子重发：当时遮住的仍遮成同一个占位符；当时以明文发出、现在已经成为已知值的部分**继续以明文发出，凭据类也一样**。租户策略变更（新增规则、总是脱敏的词、放行的值）不作废旧记录。所以网关之后才认出的值，会在旧历史里继续以明文发往**同一个**上游 | 维护者拍板的取舍，与 Magpie 相同：这些值当时已经以明文发给了同一个上游，现在补遮收不回来，却会让 Prompt Cache 从那条消息起整段失效。只有整段逻辑值与当时发出的文本完全相同的节点才按记录重发；只有上游以 2xx 应答之后才记下文本，所以重发的明文确实已经送达过这个上游；「同一个上游」按路由 id、规范化后的目标地址和凭据变量名共同判断，路由 id 不变但地址或账号变了也不通用记录；换作用域同样不通用；新文本按当前策略和已知值脱敏，复检强度不变。可用 `sent.enabled: false` 关闭（[§8.6](#86-已发送文本记录sent-memo)） |
| 网关成为密钥汇聚点 | 全公司经网关发出的明文都会出现在网关进程的内存里 | 隔离网段部署，关闭 core dump，不采集请求体（[§5.10](#510-无明文审计与明文防泄露清单)） |

## 3. 总体架构与模块边界

### 3.1 架构图

```
 开发者 / 自动化 Bot                        企业网关 gateway/（rmask/gateway）
┌───────────────────────┐  虚拟 Key  ┌──────────────────────────────────────────────────────────┐
│ Claude Code / Codex / │──────────▶ │ authn → Principal{tenant, principal, roles, key_id}       │
│ SDK（base URL→网关）   │            │ 续接归属校验（previous_response_id → effective_scope）    │
└───────────────────────┘            │   │                                                      │
          ▲                          │   ▼                                                      │
          │                          │ protocol.Adapter（anthropic / openai-chat / responses）   │
          │                          │   请求：外层解码 → 内层 JSON 递归 → 逻辑值                │
          │                          │        → 两阶段计划（core/engine）→ 提交+lease → 重编码   │
          │ 还原结果（按块授权）       │   响应：块状态 + 授权判定 → 47B 有界流式还原 → 重编码     │
          │ 上游错误：固定包装         │   │          ▲                                             │
          │                          │   ▼          │ 请求内三向 overlay（engine.Mappings）      │
          │                          │ Known 匹配器（按 scope 版本，单飞加载，有界内存）          │
          │                          │ store（Redis 持久化 → PG）+ keys（KEK/DEK/HMAC）           │
          │                          │ audit（仅计数与原因码）                                    │
          │                          └──────────┬───────────────────────────────────────────────┘
          │                                     │ 只含占位符的文本 + D3 透传媒体 + 租户托管上游凭据
          └──────────────────────────────────── ▼
                                        上游 LLM（Anthropic / OpenAI / 兼容端点）

 个人 App app/（rmask/app，离线）            共享底座 core/（rmask/core，仅标准库）
 粘贴 → Analyze → vault.Commit → 复制   ──▶  detect / engine / policy / vault
```

### 3.2 职责矩阵

| 模块 | 负责 | 不负责 |
|---|---|---|
| `core/detect` | 只返回 `Finding`（现有行为）；新增导出的「带键名上下文的值检测」（C5，[§6](#6-对-core-的最小增量改造)） | 理解协议；访问网络 |
| `core/engine` | 脱敏、自检、还原（现有行为）；新增可选能力：ID 分配钩子、有界流式还原器、预编译策略入口、强制已知值、两阶段计划 API（[§6](#6-对-core-的最小增量改造)） | 租户、作用域、TTL、存储、密钥，以及任何协议知识 |
| `core/policy` | 策略数据与校验（现有）；`policy.Store` 负责 App 的加密 `policy.bin`（[store.go](../core/policy/store.go)），由 App 编排调用；新增只读编译快照（C3） | 网关策略的存储（网关的租户策略单独存放） |
| `core/vault` | **只供个人 App 使用**的单文件映射库，格式不变 | 服务端多租户存储 |
| `app/` | 个人离线形态，保持现状 | 引入 `gateway/` 的任何代码；在 MVP 和 V1 阶段增加网络能力 |
| `gateway/cmd/rmask-gateway` | 进程入口、配置加载、HTTP 服务 | — |
| `gateway/internal/protocol` | Adapter 接口与三种协议实现：外层与内层 JSON 解码、字段白名单、块状态机、双层转义 | 存储、鉴权 |
| `gateway/internal/authn`、`authz` | 虚拟 Key 或 OIDC 鉴权，得到 `Principal`；还原授权判定；续接归属校验 | 信任请求体里自报的 tenant |
| `gateway/internal/known` | 按作用域版本构建的有界、不可变 Known 匹配器 | 常驻明文 |
| `gateway/internal/store` | 作用域映射、盲索引、版本与变更游标、lease、已还原标记、续接归属；接口都带 `context.Context` | 写明文日志 |
| `gateway/internal/keys` | KEK/DEK 信封加密、按 scope 派生 DEK、HMAC 密钥派生 | — |
| `gateway/internal/audit` | 不含明文的审计 | 记录请求体、原值或 hint |

`gateway/` 和 `app/` 一样，以 `replace rmask/core => ../core` 引用 core，可以引入第三方依赖（Redis、PG、KMS、OIDC 驱动）；`core/` 不得依赖 `gateway/`。协议适配先放在 `internal` 下，等真实 SDK 回放验收稳定后，再决定是否抽成公共模块（Phase 2）。

### 3.3 为什么 vault 不进服务端

依据是 [vault.go](../core/vault/vault.go) 的现有设计：

- 单个加密文件，每次 `Commit` 都重写整个文件；
- 文件头注释写明 *There are no sessions: every placeholder is looked up globally*；
- 整个库只有一把 `sync.RWMutex`；
- 保留上限为 `DefaultLimit = 2000` / `MaxLimit = 200000`，这是**单文件、单机**的上限。

README.zh-CN.md「本地映射存储」给出的实测数据是：200000 条时库文件约 36 MB，复制一次约 0.3 秒。这是个人 App 在本机上的实测，**不能**拿来类比网关跨实例的容量或 TTL 表现。

网关直接实现 `engine.Mappings` / `engine.Source`，`vault.bin` 的格式不受影响。

### 3.4 网关的权威状态

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 作用域元数据（`epoch`、`version`、TTL） | `store.Commit` / 作用域创建 | Redis（MVP，开启持久化）/ PG（V1 可选） | 作用域过期后重建时 `epoch` 改变；每次发布映射 `version` 递增 |
| 占位符 ↔ 原值映射 | `store.Commit` | 同上 | 密文带 `nonce` 和 `key_version`；AAD 绑定 `tenant\|scope\|placeholder` |
| 值的盲索引 | `store.Commit`，与映射同一次原子发布 | 同上 | `HMAC(K_scope_idx, 逻辑值)` → id；与 id 互为双向唯一 |
| 变更日志 | `store.Commit` | 同上 | 按 `version` 记录新增和淘汰的 id；可以从映射重建 |
| 在途 lease | `store.Commit` / `RenewLease` | 同上 | lease 期间，被引用的映射不会被淘汰 |
| 已还原标记 `restored_at` | `store.MarkRestored` | 与映射记录放在一起，生命周期相同 | 供 `remask_restored_short_values` 使用（[§5.9](#59-短值回流与冷会话)） |
| ID 墓碑 | 淘汰或过期流程 | 同上 | 只保存 id 和盲索引，没有值；在回放窗口内阻止同一个 id 被绑定到另一个值 |
| 续接归属 | 响应处理流程 | 同上 | `HMAC(response_id)` → `(tenant, principal, effective_scope, upstream_route)` |
| 租户 DEK（已包裹） | 密钥管理流程 | 存储或 KMS | 明文 DEK 只在进程内存中 |
| 租户策略快照 | 配置发布流程 | 静态配置（MVP）/ 管理 API（V1） | 不可变、已预编译、带 `policy_ver` |
| 还原授权规则 | 配置发布流程 | 同上 | 与脱敏策略分开存储、分开评估 |
| 虚拟 Key → principal 与角色 | MVP 为静态配置；V1 为 OIDC + 管理 API | 配置或数据库 | Key 只存哈希 |
| Known 匹配器 | 副本本地构建 | 进程内存，受条数、字节和租户配额限制 | 派生状态，**不是**权威状态；以存储中的 `version` 为准（[§5.8](#58-known-数据面)） |
| 请求内三向 overlay | 当前请求 | 进程内存 | 请求结束即丢弃 |
| 已发送文本记录 | 请求流程：上游以 2xx 应答之后，后台写入 | Redis，每个 tenant + principal 一个容器，分两代 | 只存带密钥的哈希、位置和占位符 id；不是映射的权威来源，丢失只会让缓存失效（[§8.6](#86-已发送文本记录sent-memo)） |

## 4. 协议适配层

### 4.1 Adapter 接口

以下为提议。

```go
// gateway/internal/protocol
type Adapter interface {
    Name() string                                  // "anthropic-messages" | "openai-chat" | "openai-responses"
    Match(method, path string) (Endpoint, bool)    // 端点白名单；不匹配就 404
    DecodeRequest(body []byte) (*Request, error)   // 外层解码 + 内层 JSON 递归 → 逻辑值节点；结构字段不动
    EncodeRequest(r *Request) ([]byte, error)      // 只改写允许改写的值节点，未改动的节点保留原字节
    NewResponseRestorer(rc RestoreContext) ResponseRestorer
}

type Request struct {
    Nodes     []ValueNode   // 待扫描的逻辑值（§4.3）
    Media     []MediaBlock  // 不可扫描块：路径与 MIME（D3）
    Session   SessionHints  // 稳定会话信号（§5.2）
    Refs      []UpstreamRef // previous_response_id 等上游历史引用（§5.3）
    Unknown   []string      // 不认识的块类型或字段路径 → fail closed
}

type ResponseRestorer interface {
    Event(ev SSEEvent) ([]SSEEvent, error) // 可以缓冲、拆分事件，但不能丢弃
    Body(b []byte) ([]byte, error)         // 非流式响应
    Finish() ([]SSEEvent, error)           // 上游正常结束：排空缓冲（§4.6）
    Abort(reason Code) []SSEEvent          // 异常中止：丢弃未完成的 tool 缓冲，不伪造正常结束
}
```

接口只抽象「字段怎么解码和重编码」以及「响应怎么按块还原」。各厂商的认证、签名（例如 Bedrock 的 SigV4）、端点路由不属于 Adapter，由网关的上游客户端层负责。将来协议无关的 `/v1/mask`、`/v1/restore` 可以看成一种退化的 Adapter：整个请求体就是一个文本节点。它们复用同一套作用域、存储与还原授权。

### 4.2 端点与字段白名单

以下为 MVP 范围。所有端点只认已知字段；不在白名单里的**块类型**放进 `Unknown`，整个请求被拒绝。只有能明确判定为媒体的块，才按 D3 处理。

| 协议 / 端点 | 扫描（转成逻辑值节点） | 透传、不扫描 | 不可扫描媒体（D3） |
|---|---|---|---|
| Anthropic `POST /v1/messages`、`/v1/messages/count_tokens`（后者只脱敏、不还原） | `system`（字符串或 text 块）；`messages[].content` 中的 `text.text`；`tool_use.input`（结构化 JSON）；`tool_result.content` 中的字符串或 text 块；`tools[]` 的 `description` 和 schema 注释类字段（见下文） | `model`、`max_tokens` 等参数；`tool_use.id` / `tool_use_id`；`thinking` / `redacted_thinking` 块整块（含 `signature`）；`cache_control` | `image`、`document` 块（base64 / url / `file_id`） |
| OpenAI `POST /v1/chat/completions` | `messages[].content`（字符串或 `text` part）；`messages[].tool_calls[].function.arguments`（结构化 JSON 字符串）；`role: tool` 的 content；`tools[].function` 的 `description` 和 schema 注释类字段 | `tool_call_id`、`id`、`name` 和其他参数 | `image_url`、`input_audio`、`file` part |
| OpenAI `POST /v1/responses` | `instructions`；`input`（字符串，或 message item 的 `input_text` / `output_text`）；`function_call.arguments`（结构化 JSON 字符串）；`function_call_output.output`；`tools[]` 的 `description` 和 schema 注释类字段 | `call_id`、item `id`；`reasoning` item（含 `encrypted_content`） | `input_image`、`input_file` |

**上游历史引用**（Responses）：

- `previous_response_id` 只有通过 [§5.3](#53-responses-续接引用的归属授权) 的归属校验才能转发；
- `conversation`、`item_reference`，以及其他会引入上游已存历史、但网关没有登记归属的引用，MVP **一律拒绝**；
- `background: true` 和 `prompt`（服务端模板）MVP 也拒绝。

**`metadata` 与身份类字段**：

- Anthropic 的 `metadata.user_id`，OpenAI 的 `user`、`safety_identifier`、`prompt_cache_key`，都只当作会话信号读取（在鉴权之后），不扫描。转发上游前，网关用 `HMAC(K_tenant, effective_scope)` 派生的稳定假名覆盖它们，避免邮箱之类的原值落到上游。
- OpenAI 的 `metadata`（字符串到字符串的映射）：键必须是 `[A-Za-z0-9_-]`，否则拒绝；值按带键名上下文的逻辑值扫描，只脱敏，不还原。
- 其他未列出的 `metadata` 结构一律拒绝。

**tool schema**（`input_schema` / `parameters`）：

- 只扫描以下关键字下的字符串叶子：`description`、`title`、`examples`、`default`、`enum`、`const`。这些内容只出现在请求里，脱敏后**永不还原**。
- `type`、`required` 等结构关键字原样透传。
- 属性名属于对象的键，按 §4.3 的键规则处理。

**thinking 与 reasoning**：

- 这些内容由上游生成，上游生成时看到的已经是脱敏后的输入；而且它们带签名或已加密，改动会被上游拒绝。所以请求侧不扫描，响应侧不还原。这是 D4「默认全部还原」唯一的例外。
- **兼容性待验证**：Anthropic 的 extended thinking 签名可能绑定上游对话前缀，而网关会改写前缀中的其他内容：还原后再重新脱敏的文本，要依赖占位符稳定才能逐字节一致。带工具往返的 thinking 块能否被上游接受，必须在真实 SDK 回放中逐模型验证（[§7.1](#71-phase-0-mvp)）。如果不兼容，就在支持矩阵中标明对应模型；或者对已授权的前缀消息，保留其上一轮出站时的脱敏字节（作为 Phase 1 的候选方案）。

**其他**：

- **鉴权头**：客户端的 `Authorization` / `x-api-key` 只是虚拟 Key，由 `authn` 消费，然后换成租户托管的上游凭据，永不交给 `engine`。
- **端点白名单之外**（Batch、Files、`GET /v1/responses/{id}`、Conversations 等），MVP 返回 404。
- **压缩**：请求体用已知编码时先解压，并检查解压后的体积；未知编码直接拒绝。向上游请求 `Accept-Encoding: identity`，或者先解压再还原。

### 4.3 结构化 JSON 与逻辑值

**问题**：如果把 JSON 源码整段交给 `engine.Analyze`，`core/detect/fields.go` 的 `parseValue` 返回的是值在**源码中**的区间，`engine.Analyze` 中 `Item.Value` 也取自源码切片（[engine.go](../core/engine/engine.go) 第 5 步）。原值含 `\"`、`\\`、`\n`、`\uXXXX` 时，源码切片与解码后的逻辑值不相等，会导致两个问题：

- 同一个密钥在普通文本中和 tool 参数中会算出不同的 HMAC 和占位符；
- 响应侧还原后再转义一次，就会出现双重转义，数据被破坏。

**规则：一律以解码后的逻辑值为准。**

1. **递归解析**：外层请求 JSON 解码后，对结构化 JSON 字段（`tool_use.input`，以及 `arguments` 这类 JSON 字符串）再做一层内层解析。Adapter 输出的每个 `ValueNode` 包含：
   - **解码后的逻辑值**；
   - 所在路径、最近的键名（作为检测上下文）、JSON 类型；
   - 字符串字面量在原节点中的源码位置。
2. **检测**：引擎对逻辑值本身运行检测器。键名通过 C5 提供的「带键名上下文的值检测」参与判断（例如键名是 `password`，整个值作为字段值参与评级），不把键和值拼成源码。由于引擎收到的文本就是逻辑值，`Item.Value`、Known 匹配、盲索引、HMAC 和持久化都基于同一个逻辑值。
3. **写回**：只替换被选中的**字符串值节点**。把替换后的逻辑值按内层 JSON 字符串规则编码，拼接回该字面量的源码位置；其他节点的字节保持不变。外层编码由 Adapter 完成。
4. **边界情况**：

   | 情况 | 规则 |
   |---|---|
   | 重复键 | 按源码节点逐个处理，不按键合并。每次出现都独立扫描、独立写回，解析器不得采用「后者覆盖前者」的 map 语义 |
   | 非法 Unicode（无效 UTF-8、孤立代理 `\ud800`） | 请求侧 400（fail closed），因为解码后会被替换成 U+FFFD，逻辑值也随之改变；响应侧这个节点不还原 |
   | 非字符串节点（数字、布尔、null） | 放不下字符串占位符。请求侧仍会检测（例如卡号写成数字），一旦被选中就返回 400；是否允许转成字符串，留到 Phase 1 评估 |
   | 对象的键 | 键只作为上下文，**永不改写、永不还原**。键本身被检出敏感值时返回 400；响应侧键里出现的占位符原样保留 |
   | schema 结构 | 见 §4.2：只扫描注释类关键字下的叶子，并且只脱敏、不还原 |

5. **整体复检**：以逻辑值为单位进行（见 §4.4 第 6 步），不对源码字节做检查。

### 4.4 请求侧流程

1. **解码与准入**：调用 `DecodeRequest`。有 `Unknown` → 400。有 `Media` 时：策略为 `reject` → 400；策略为 `allow_with_audit` → 计数后继续。有 `Refs` → 按 §5.3 校验，不通过 → 403。
2. **体积上限**：`engine.MaxInput = 4 << 20` 只约束**单段**输入（[engine.go](../core/engine/engine.go)）。网关另设以下上限：单节点逻辑值字节数、请求总字节数、解压后体积、替换后的膨胀量（占位符最长 47 字节）。
3. **确定版本**：读取作用域元数据 `(epoch, version)`；本请求的分析**线性化到这个已提交版本**。Known 匹配器按 [§5.8](#58-known-数据面) 对齐到这个版本。
4. **两阶段计划**（C6，推荐路径）：
   - **a. 检测**：对每个节点运行检测器，生成**不分配 ID** 的 span 计划，内容为逻辑值、Kind、置信度、规则来源。
   - **b. 跨字段汇总**：把各节点中选中的逻辑值汇总，再分别应用两套规则：
     - **本轮传播**：沿用 `Analyze` 第 3 步的规则，即 `repeatable`，最短 6 字节，长度 < 12 时按词边界匹配，在**所有节点**上传播；
     - **历史 Known**：沿用 `knownSpans` 的规则，即 ≥ `knownKeyLen = 8` 字节、满足 `repeatable`、长度 < 12 时按词边界匹配，由 Known 匹配器给出。
     - 优先级：已有占位符所在区间受保护 > 策略 `Allow`（除非被手动选中）> 本轮检测与传播 > 历史 Known。网关没有交互式的 `Ignore`。
   - **c. 统一消解**：跨节点统一处理重叠合并（与 `merge` 语义一致）和 Kind 选择（库中已有映射的 Kind 优先，其次按 `better` / `rank` 的置信度排序）。对匹配器中没有的选中值，批量查询存储里的冷值盲索引；仍未命中的，按 §5.6 批量分配 ID。
   - **d. 装配 overlay**：建立请求内的三向 overlay（`PlaceholderFor`、`ValueOf`、`PlaceholderByID`），覆盖本请求所有**新增、复用、以及文本中已有并被引用**的映射。之后 `engine` 的所有同步查询都只查内存，不会每个 token 发起一次网络请求。
   - **e. 渲染**：按统一计划渲染每个节点。
5. **原子提交**：调用 `store.Commit`，范围覆盖**复用和新增**的全部 id、盲索引以及作用域 `epoch`，并带上幂等键（[§5.7](#57-存储接口与原子提交)）。提交成功后获得在途 lease 和权威映射。如果出现缺项（被淘汰）、冲突（并发分配）或 `epoch` 已变，就从第 3 步重新拉取版本，对受影响的节点重新渲染、重新复检；重试次数有上限，超过就返回 503。**出站前不得使用未确认或已失效的映射。**
6. **同语义复检**：
   - 每个节点仍执行 `verify` 等价的检查：`Restore(输出) == Restore(输入)`，在 overlay 上进行。
   - 跨节点按**与引擎相同的语义**检查：每个选中且 `repeatable` 的逻辑值不再出现（长度 < 12 时按词边界判断）。`ForceKnown` 的值按 §5.9 的规则检查。**不用裸 `strings.Contains`**，以免把占位符内部的子串误判为残留。
   - 把重编码后的请求体用同一个 Adapter 重新解码，再对逻辑值重复上述检查。任一失败都按 `engine.ErrUnsafe` 处理。
7. **先提交，后发出**：转发上游的前提是第 5 步已确认成功。这与 App「先落库再复制」（[`App.CopyMasked`](../app/app.go)）是同一条不变量。

**过渡方案**：在 C6 就绪之前可以临时沿用「两遍 `Analyze`」，第一遍结果作为第二遍的 `Options.Known`，但必须处理以下缺陷：

- 本轮传播的下限是 6 字节，`knownSpans` 的下限是 `knownKeyLen = 8`，词边界规则也不同，所以 6～7 字节的值在第二遍会丢失传播，需要改用 `Include` 补上；
- `verify` 只把 `New` 项放进 overlay，复用项要通过 `m` 才能还原，所以第二遍必须传入已包含第一遍全部新映射的三向 overlay，否则会返回 `ErrUnsafe`；
- 第二遍新传播的 span 会与已有 span 重叠合并，从而产生新的合并值，需要再跑一轮或者 fail closed。

过渡方案无法使用盲匹配器（`Options.Known` 需要明文列表），因此只允许在作用域条数低于一个配置上限时使用。

### 4.5 响应侧块状态与工具授权

**块状态**：每个块对应一份独立状态，键为：

- Anthropic：`content block index`；
- OpenAI Chat：`(choice index, tool_call index)`，正文为 `(choice index, "content")`；
- Responses：`(output_index / item_id, content_index)`。

块状态中**一次性绑定且不可变**的内容有：块类型、工具名、`call_id`、还原授权决定。

**授权先于解密**：块的授权决定确定之前，不对该块的任何占位符查表、解密。

- 正文块的决定在请求阶段就能确定（依据 principal、角色、Key、端点和位置 = text）。
- 工具块要等工具名出现才能决定。工具名分别来自：Anthropic `content_block_start` 中的 `tool_use.name`，OpenAI Chat 首个 tool_call delta 中的 `function.name`，Responses `output_item.added` 中 function_call 的 `name`。
- 工具名缺失或迟到时，参数照常缓冲（§4.7），直到块结束仍没有名字，就按 `masked` 处理。
- 同一个块出现两个不同的工具名，或者 `call_id` 冲突 → `Abort`。

**收尾副本复用同一决定**：带完整内容副本的收尾事件，不能走通用的正文还原，一律从对应块的状态中取出已经按决定处理过的内容；块状态的累计参数也不能和副本重复累加。

| 协议 | 增量事件 | 收尾副本（复用块状态和决定） |
|---|---|---|
| Anthropic | `content_block_start`（可能带初始文本）、`content_block_delta` 中的 `text_delta` / `input_json_delta` / `citations_delta` | 无（`message_delta` 不含正文） |
| OpenAI Chat | `choices[].delta.content`、`choices[].delta.tool_calls[].function.arguments` | 无；非流式响应体按同一套块规则处理 |
| OpenAI Responses | `response.output_text.delta`、`response.function_call_arguments.delta` | `response.output_text.done`、`response.content_part.done`、`response.function_call_arguments.done`（不含工具名，通过 `item_id` / `output_index` 找到块状态）、`response.output_item.done`，以及 `response.completed` / `response.failed` / `response.incomplete` 中的完整 Response 对象（逐个 output item 映射回块状态；找不到块状态的 item 保持脱敏态） |

不还原的内容：`thinking_delta`、`signature_delta`、reasoning summary 和 reasoning item（§4.2）。

未知的事件类型按脱敏态原样转发。上游内容本来就是脱敏态，所以原样转发不会泄露；但这类事件不会被还原。

### 4.6 有界流式还原

**有界发行语法**：网关签发的占位符是 `RMASK_` + Kind + `_` + 8 位 id。Kind 受 `engine.ValidKind` 约束，不超过 32 个字符（[placeholder.go](../core/engine/placeholder.go)），所以合法占位符的长度上限是 `6 + 32 + 1 + 8 = 47` 字节，一个占位符跨分片时最多需要缓冲 46 字节。

`tokenRe`（`(?:[A-Z]+_)+` 不限长）和 `prefixRe`（`RMASK_[A-Z0-9_]*`）声明在 [placeholder.go](../core/engine/placeholder.go)，由 [restore.go](../core/engine/restore.go) 的 `Restore`、`FindPlaceholders` 和 `findDamaged` 使用。它们对 Kind 没有长度上限。一个超长的 `RMASK_AAA…_` 前缀如果紧挨着合法占位符，桌面版的贪婪匹配会把整段当作一个（无法还原的）token，从而**抢占**掉内层的合法 token。流式处理如果沿用这套语法，缓冲就没有上界。因此网关只按有界语法判定：

- **识别规则**：从左到右扫描。在每个大小写不敏感的 `RMASK_` 起点，在 Kind ≤ 32 的约束下，按「最长 Kind 加上紧随其后的 8 个 `[0-9A-Za-z]`」进行贪婪识别，与 `tokenRe` 的贪婪语义一致，但有长度上界。允许粘连：前面可以紧跟字母数字，第 8 位 id 之后也可以紧跟任何字符。
- **扫描重启位置**：识别成功时，下一次扫描从这个 token 的末尾开始，不管查表是否命中。这与 `FindAllStringSubmatchIndex` 一致。该起点无法构成合法 token 时（例如 Kind 超过 32、id 不足 8 位），从起点 +1 重新扫描。
- **有限前驱状态**：每个块只保留「从最早尚未判定的候选起点开始」的尾部，最多 46 字节。一旦能判定（凑满 47 字节，或者确定不可能构成合法 token），就立即输出。
- **还原产物不回送**：还原出的明文直接写入输出，**绝不重新送入流式词法器**。词法器只处理上游发来的文本。
- **查表**：识别出的 token 交给 overlay 或存储批量查询（只在块授权为 `restore` 时查）。查不到的原样保留，与 `not-found` / `kind-changed` 的语义一致，不做猜测。
- **Finish 与 Abort**：
  - `Finish` 是上游发来了正常的结束事件（`message_stop`、`[DONE]`、`response.completed`）。这时排空正文缓冲，缓冲内只可能有占位符片段，不会有明文。
  - `Abort` 是上游断流、网关内部错误、lease 丢失、授权冲突等情况。这时**丢弃未完成的 tool 参数缓冲**，不发送这个块的结束事件，不发送 `[DONE]` / `message_stop`，并通过协议允许的错误事件告知客户端（Anthropic 用 `event: error`），或者直接断开连接。**绝不**把残缺的 tool 参数当作一次可以执行的正常结束发出去。
- **独立上限**：每个块的 tool JSON 缓冲、收尾副本缓冲和单个响应的总缓冲，各自设置字节上限。超限的块不再还原，按脱敏态原样输出（不会泄露），并在审计中计数。

**等价性的精确定义**（C2 验收）：

1. 对**任意输入、任意切分**，流式还原的输出都必须与「有界发行语法的整段 oracle」（C2 一并提供，与流式还原器使用同一份授权快照和映射快照）逐字节一致。
2. 只对**不包含无界旧语法竞争候选的输入**（即任何 `RMASK_` 起点都不存在 Kind 超过 32 的 `tokenRe` 匹配），才额外断言与桌面版 `engine.Restore(...).Output` 逐字节一致。

### 4.7 tool 参数缓冲与双层转义

tool 参数的 delta 是**内层 JSON 的源码片段**，这些片段再作为字符串放进 SSE 事件的 JSON 里，所以涉及两层转义：

1. **内层**：还原后的逻辑值要写进 tool 参数中的 JSON 字符串字面量，必须按 JSON 字符串规则编码（引号、反斜杠、控制字符等）。
2. **外层**：网关重新编码 SSE 事件时，`encoding/json` 会对整段参数源码再转义一次。

如果把原值直接塞进 `partial_json` 或 `arguments`，Agent 收到的 tool 参数就无法解析。

**MVP 的做法是先完整缓冲，再还原**。每个工具块的参数 delta 一律缓冲，直到这个块正常结束（Anthropic `content_block_stop`；OpenAI Chat 中该 tool_call 结束或出现 `finish_reason`；Responses `function_call_arguments.done`），然后执行：

1. 确认缓冲内容能解析成内层 JSON。解析失败时不还原，按脱敏态原样发出，并在审计中计数。
2. 按 §4.3 递归得到字符串值节点（重复键逐个处理；对象的键不还原）。在每个节点的**逻辑值**上调用有界 oracle 还原，再按内层规则编码，拼接回该字面量的源码位置；其他字节不变，以保持下一轮 Prompt Cache 的前缀稳定。字符串之外的占位符一律不还原。
3. 再解析一次，确认仍是合法 JSON，然后作为一个 delta 发出（外层转义由编码器完成）；收尾副本复用同一结果（§4.5）。
4. 如果块的授权是 `masked`，就跳过第 2 步，原样发出缓冲内容。

代价是客户端界面上 tool 参数不再逐字显示。由于工具本来就要等参数完整才能执行，执行时机基本不受影响。「字符串内部增量还原」放到 Phase 1 评估。

`engine.RestoreResult.Segments` 已经区分了 `text`、`restored`、`problem` 三类片段（[restore.go](../core/engine/restore.go)），C2 的流式输出也返回分段，所以内层编码只作用于 `restored` 片段，core 不需要具备 JSON 知识。

## 5. 多租户安全模型与权限分离

### 5.1 身份与虚拟 Key

- 每个开发者或 Bot 持有网关签发的**虚拟 Key**，网关只存它的哈希。MVP 的角色写在静态配置里；V1 改为 OIDC 加管理 API。鉴权得到 `Principal{tenant, principal_id, roles, key_id}`。
- **tenant 和 principal 只能来自鉴权结果**。请求体或自定义 header 中自报的 tenant 一律忽略（例如 `metadata`、`user`）。
- 上游厂商凭据由网关按租户托管，客户端拿不到。正因为全租户共用同一个上游凭据，上游侧的历史引用必须由网关做归属授权（§5.3）。

### 5.2 作用域与隔离

```
tenant              策略快照、上游凭据与路由、KEK/DEK、HMAC 根密钥、限流、审计去向
└─ principal        映射作用域的上限（默认作用域）
   └─ session       可选的收窄：X-Rmask-Session / metadata.user_id / prompt_cache_key 等「稳定」信号
```

- **严禁租户级共享映射**。还原相当于一个解密预言机：谁能把占位符送进网关并拿到还原结果，谁就能拿到明文。
- **作用域标识**：`scope_id = HMAC(K_tenant_scope, enc(principal_id) || enc(session_key))`。`enc` 是长度前缀编码（4 字节大端长度 + UTF-8 字节），保证无歧义；没有收窄时 `session_key` 为空串。`principal_id` 和 `session_key` 在编码前先做规范化：去掉首尾空白，禁止控制字符，超过长度上限就拒绝。
- **会变化的信号不参与 `scope_id`**：`previous_response_id` 每轮都会变，只用来反查已经授权的 `effective_scope`（§5.3）。
- 存储的 key 只含 `tenant` 和 `scope_id`，不含 principal 原文（例如邮箱）。
- **隔离的三个层次**：

  | 层次 | 手段 | 能保证什么 |
  |---|---|---|
  | 逻辑层 | key 前缀 `tenant/scope_id`；Redis 用 hash tag 让同一作用域落在同一个 slot | 正常路径下互相不可见 |
  | 密码学层 | AEAD 的 AAD 绑定 `tenant\|scope\|placeholder`，并使用按 scope 派生的 DEK（§5.5） | AAD：防止逻辑误查和**密文搬移**，即把一条密文挪到别的作用域或别的 id 下时，解密会失败。scope DEK：一个作用域的密钥材料解不开另一个作用域的密文 |
  | 资源层 | 按租户限制并发和请求体积；Known 匹配器按租户分配内存配额 | 一个租户不能把检测 CPU 或内存占满（noisy neighbor） |

### 5.3 Responses 续接引用的归属授权

上游凭据是全租户共享的，如果原样透传 `previous_response_id`，同一租户内的其他 principal 就能借助上游加载别人的上下文。规则如下：

1. **登记**：网关从上游拿到 `response_id` 时，把归属写入存储：`HMAC(K_tenant, response_id)` → `(tenant, principal_id, effective_scope, upstream_route)`，TTL 不短于作用域 TTL。`response_id` 的来源有两种：流式响应的 `response.created`，或非流式响应体中的 `id`。**登记必须在含 `response_id` 的首个事件或响应体转发给客户端之前完成**；登记失败按 `Abort` 处理（流式）或返回 503（非流式）。
2. **续接校验**：请求带 `previous_response_id` 时，必须找到归属记录，并且满足以下全部条件，否则返回 403，mock 上游收到 0 次调用：
   - 记录中的 `tenant`、`principal_id` 与当前鉴权主体一致；
   - `upstream_route` 与本次路由一致；
   - 如果请求带了会话收窄信号，按该信号算出的作用域必须等于记录中的 `effective_scope`。
3. **继承作用域**：校验通过后，本请求的作用域就是记录中的 `effective_scope`，即继承原会话的稳定标识，不重新计算。
4. **不支持的引用一律拒绝**：`conversation`、`item_reference` 和其他网关没有登记归属的上游历史引用，MVP 返回 400。
5. D3 中受支持的媒体和 `file_id` 保持默认 `allow_with_audit`，剩余风险见 [§2.4](#24-已知安全边界)。

### 5.4 脱敏能力与还原权限分离

| 维度 | 由谁决定 | 能否关闭 |
|---|---|---|
| 脱敏能力 | 租户策略快照，在出站边界强制执行 | 调用方不能关闭 |
| 还原权限 | 独立的授权规则，在 `authz` 中评估 | 可以按维度细分 |

**关于凭据类不可降级**：现有的 `policy.Validate` 通过 `IsCredential` 只拒绝把五类凭据（密码、API Key、Token、Secret、私钥）设为 `Off`（[policy.go](../core/policy/policy.go)）。它**仍然允许** `Suggest`，`Allow` 中的值也会跳过脱敏。如果网关要求这五类凭据既不能降级、也不能被 `Allow` 跳过，就必须在**策略发布时**额外校验：凭据类的 Kind 只允许 `Mask`，`Allow` 中的值如果被凭据规则命中就拒绝发布。

**还原授权**：输入为 `(principal, roles, key_id, endpoint, tool_name, position: text | tool_args)`，输出为 `restore` 或 `masked`。决定在块级别**只做一次、之后不可变**（§4.5）。

```yaml
restore:
  default: restore                 # D4：默认全部还原
  rules:
    - match: { role: ci-bot }      # MVP 中的角色来自静态配置
      action: masked
    - match: { tool: [web_fetch, http_request, send_email] }
      where: tool_args
      action: masked
```

- **不提供独立的明文查询接口**：没有「按占位符查值」「列出原值」「管理员查看原值」。明文只会经过还原，回到产生该映射的作用域的响应里。管理接口最多显示计数和 Kind。
- 未来的 `/v1/restore`（Phase 2）同样受还原权限约束，只作用于调用方自己的作用域，并且不支持枚举。

### 5.5 密钥与加密记录

以下全部为提议。

- **租户 KEK**：MVP 由本地 `KeyProvider` 从文件或环境变量注入，接口与 KMS 一致；V1 接入 KMS 或 Vault Transit。
- **租户 DEK**：随机 32 字节，用 KEK 包裹后保存，进程内缓存明文，带 `key_version`，支持轮换。在 TTL 内，旧版本仍可解密；新写入一律用最新版本。
- **scope DEK**：`DEK_scope = HKDF-SHA256(DEK_tenant, info = "rmask-gw-scope-dek-v1" || enc(tenant) || enc(scope_id))`，用于映射记录加密，让同一进程内不同作用域的密钥彼此独立。
- **映射记录**：`{key_version, nonce(12B), ciphertext}`。其中 `ciphertext = AES-256-GCM(DEK_scope, plaintext = enc(kind) || enc(value), AAD = "rmask-gw-v1" || enc(tenant) || enc(scope_id) || enc(placeholder))`，`enc` 是 §5.2 的长度前缀编码。
- **HMAC 密钥派生**：用 HKDF 从租户 HMAC 根密钥派生出三把用途不同的密钥：
  - `K_tenant_scope`：计算 `scope_id`；
  - `K_scope`：生成占位符 id；
  - `K_scope_idx`：生成值的盲索引。

  三者的 `info` 不同，以此实现域分离。
- **参照 `policy.bin`**：App 的 `policy.bin` 密钥是用 HMAC-SHA256 以固定标签 `kdfInfo = "rmask policy v1"` 从库密钥派生的（[store.go](../core/policy/store.go)）。网关采用同样的「派生、不直接复用」原则，但网关的 HKDF 结构和 KMS 接口都是**提议**，与 App 的格式无关。

### 5.6 作用域内确定性 ID

```
id = base32_crockford_lower( HMAC-SHA256(K_scope[key_version], enc(kind) || enc(value) || uint32_be(ctr)) )[:8]
     ctr = 0, 1, 2, …（重试有上限）
```

- **格式不变**：字母表与 `engine` 包内**未导出**的 `idChars` 相同，长度为 `engine.IDLength = 8`，输出仍是 `RMASK_<KIND>_<id>`。`idChars` 没有导出，所以由 C1 提供一个导出的标准库 helper，复用同一字母表完成编码和校验，网关不自行复制字母表。
- **`ctr` 递增的条件**：
  - id 不含数字，以遵循 `NewID` 的「至少一位数字」规则（防止粘连误解析，见 [engineering-standards.md「经验沉淀」](engineering-standards.md#经验沉淀)）；
  - 同一作用域内这个 id 已经绑定到别的值，或者落在墓碑上（跨 Kind 检查，`(scope, id)` 在整个作用域内唯一，以保持 `PlaceholderByID` 和 `kind-changed` 的语义）；
  - id 已经出现在输入文本中（与 `newPlaceholder` 的规则相同）。

  重试超过上限就 fail closed。
- **双向唯一**：一个 id 只能对应一个值，一个盲索引也只能对应一个 id。Redis 在提交脚本的前置校验中同时检查两个方向；PG 加约束 `UNIQUE(tenant, scope_id, id)` 和 `UNIQUE(tenant, scope_id, value_index)`。
- **`PlaceholderFor(value)` 先查盲索引**：命中就复用最早的权威映射，与 `vault` 的 `byValue` 语义一致；不重新计算。
- **稳定性边界**：确定性 ID 受以下因素影响：Kind、`ctr`（冲突的先后顺序）、输入文本避让、HMAC 密钥版本。因此：
  - **保留期内**：以盲索引上的权威映射为准，跨轮次、跨副本稳定；
  - **过期后**：重新计算只能做到**有条件复用**。Kind 相同、没有冲突、没有文本避让、密钥版本未轮换时，得到的 id 与原来相同；否则会得到新的 id，旧历史里的原占位符按 `not-found` 原样保留，不会泄露。
- **墓碑**：映射被淘汰或过期时，在一个回放窗口内保留**只含 id 和盲索引**的墓碑（不含值）。在窗口内，同一个 id 只能重新绑定到盲索引相同的值，不会被绑到另一个值上，从而避免旧历史中的占位符被错误地还原成别的值。
- **并发**：多个副本为同一个值并发分配时，通常会算出相同的 id，提交是幂等的；少数情况下 `ctr` 不同，原子提交会返回冲突，后到的一方重读后复用（§5.7）。
- **禁止的做法**：不带密钥的哈希（短值可以被暴力枚举）；跨作用域的确定性 ID（会扩大预言机的范围）。个人 App 继续使用随机 ID，不受影响。

### 5.7 存储接口与原子提交

以下为提议。

```go
type Store interface {
    // 作用域元数据；不存在（逻辑上已过期或从未创建）时返回 ok=false，不是错误
    Meta(ctx context.Context, s Scope) (meta ScopeMeta, ok bool, err error) // epoch, version
    // Known 数据面：按版本分页读取快照，或用游标增量拉取变更（§5.8）
    Snapshot(ctx context.Context, s Scope, atVersion uint64, page Cursor) (SnapshotPage, error)
    Changes(ctx context.Context, s Scope, since uint64, limit int) (ChangeBatch, error) // ErrCursorTooOld → 需要重新同步
    // 批量读取；不存在的 id 不出现在结果中（miss）
    Get(ctx context.Context, s Scope, ids []string) (map[string]Record, error)
    GetByValueIndex(ctx context.Context, s Scope, idx [][]byte) (map[string]string, error)
    // 原子提交：校验复用项仍然存在、新增项双向唯一、epoch 未变；续期 LRU；发布映射；签发 lease
    Commit(ctx context.Context, s Scope, c CommitRequest) (CommitResult, error)
    CheckCommit(ctx context.Context, s Scope, idemKey []byte) (CommitResult, bool, error) // 提交结果不确定时用来核查
    RenewLease(ctx context.Context, s Scope, lease LeaseID) error
    MarkRestored(ctx context.Context, s Scope, ids []string) error     // §5.9
    PutResponseOwner(ctx context.Context, t Tenant, respIdx []byte, o Owner) error // §5.3
    GetResponseOwner(ctx context.Context, t Tenant, respIdx []byte) (Owner, bool, error)
}

type CommitRequest struct {
    IdemKey  []byte   // 请求级幂等键
    Epoch    uint64
    Reused   []string // 本请求复用或引用的 id（含文本中已有并被引用的）
    New      []Record // 新增：id、盲索引、密文记录
}
var (
    ErrConflict    = errors.New("store: an id or value is already mapped differently")
    ErrMissing     = errors.New("store: a reused mapping is gone")
    ErrEpoch       = errors.New("store: the scope was recreated")
    ErrCursorTooOld = errors.New("store: the change log no longer covers this version")
    ErrUnavailable = errors.New("store: unavailable")
)
```

- **结果分类**：
  - **miss**：正常情况，表示新值或已过期；
  - **conflict / missing / epoch**：重新拉取快照，重新渲染受影响的节点，重新复检；
  - **storage error**：fail closed。
- **lease**：`Commit` 为本请求引用的全部 id 签发一个可续期的在途 lease，被 lease 引用的映射不会被淘汰（相当于 `vault`「最近一次复制所涉及的映射永不被淘汰」的服务端版本）。长时间的流式响应要定期 `RenewLease`。lease 过期后，相关映射可能被淘汰，还原时就会得到 `not-found`，这属于 fail safe。
- **MVP 的 Redis 实现约束**：
  - 同一作用域的所有 key 使用 hash tag `{tenant:scope_id}`，落在同一个 slot。
  - 提交用一个 Lua 脚本完成，**先做完全部前置校验，再写入**：校验 `epoch`、复用项是否存在、新增项双向唯一、墓碑、幂等键是否已存在。Redis 脚本出错时**不会自动回滚**，所以不能在校验没做完时就开始写。
  - 权威字段（映射、盲索引、`version`、幂等结果、lease）放在同一个 hash 里，用**一条多字段 `HSET`** 完成发布，使所有权威状态在一个原子步骤内变为可见。变更日志（Stream）和 LRU 索引这类辅助结构在其后写入，它们**可以从权威 hash 重建**，丢失不影响正确性。
  - 提交返回权威映射和新的 `version`。
- **持久化与 RPO**：
  - 必须收到同一连接上 Lua 脚本的成功应答后，才能转发上游。
  - 开启 AOF 加副本。实际的 RPO 取决于 `appendfsync` 配置和异步复制：进程崩溃或主从切换时，**已经确认的写入仍可能丢失**。
  - `WAIT` / `WAITAOF` 能降低丢失窗口，**但不承诺强一致、零丢失**。
  - 写丢失的后果见 [§2.4](#24-已知安全边界)。需要更强持久性的租户，Phase 1 使用 PG：事务加唯一约束，`synchronous_commit` 开启。
- **提交结果不确定**（超时、连接断开）：用幂等键调用 `CheckCommit`。已经提交就沿用结果；确认没有提交才重试；无法确认时返回 503。**结果未确认时，绝不转发**。
- **容量与 TTL**：
  - 每个作用域的条数上限默认参考 Magpie 的 20 万量级，即 200000 条（数值与 `vault.MaxLimit` 相同，但那是 App 单文件的上限，二者的机制不同）。超过上限时，按最近使用时间淘汰没有被 lease 引用的映射，并写墓碑。
  - 滑动 TTL：每次请求触及作用域都会续期。默认值建议从「数周」量级起步，作为租户可配置项；具体数值在实施前根据存储成本评估确定，本页不给出没有实测过的数字。

### 5.8 Known 数据面

对于 20 万条量级的作用域，不能每个请求都把 Known 集合从存储整体拉一遍。设计如下：

- **有界、不可变的本地匹配器**：
  - 每个副本按 `(scope, version)` 构建一个只读匹配器，内容按长度分组：`(长度, 滚动哈希, 盲索引, id)`，与 `knownSpans` 的思路相同。
  - 候选窗口命中后，用 `HMAC(K_scope_idx, 窗口)` 与盲索引比对，**匹配器常驻内存时不保存明文**。冷加载时需要逐条解密一次来计算滚动哈希，解密完即丢弃明文。
  - 匹配器通过 C6 的 `KnownMatcher` 接口接入引擎。
- **单飞加载**：同一作用域上的并发请求共用一次加载。首次冷加载按 `version` 分页调用 `Snapshot`；之后用 `Changes(since)` 做有界的增量更新，每次应用增量都生成一个新的不可变匹配器。
- **每个请求的开销**：读一次 `Meta`（`epoch`、`version`），对齐版本；命中之后再按需补读完整记录（Kind 等），同时补读文本里已有的 token 和检测候选的盲索引。
- **配额**：受条数、单值长度、每租户字节数和进程总字节数限制，超出配额的匹配器按 LRU 逐出。
- **两种「本地为空」必须区分开**：
  1. **作用域在逻辑上已过期，或从未创建**（`Meta` 返回 `ok=false`）：按 D5 用空快照重新脱敏，并新建 `epoch`。
  2. **副本刚冷启动，或者本地 LRU 把匹配器逐出了，但存储中的权威记录仍然有效**（`Meta` 返回 `ok=true`）：**必须**从存储加载真实快照，**不能**当作空集处理。
- **线性化与重新同步**：
  - 请求的分析对齐到第 3 步读取的 `version`（§4.4）。这之后并发提交的新值由 `Commit` 的冲突检查兜底。
  - 增量超过上限（条数、字节或耗时）或者返回 `ErrCursorTooOld` 时，触发一次单飞的全量重新同步。
  - 高周转作用域的重新同步频率有上限；超过上限的请求返回 503（fail closed），不能用过期的匹配器继续处理。
- 性能目标只作为门禁项，在 §7.1 实测，本页不预设任何数值。

### 5.9 短值回流与冷会话

- **默认按务实标准处理**：重新脱敏已知值时，沿用 `engine` 现有的门槛：≥ `knownKeyLen = 8` 字节，并且满足 `repeatable`，与 Magpie 的 `minKnown = 8` 一致。剩余风险见 [§2.4](#24-已知安全边界)。
- **可选的收紧开关** `remask_restored_short_values`（默认 `false`）：
  - **权威状态**：按映射 id 记录 `restored_at`，与映射记录放在一起、生命周期相同。网关**每次**还原都会写这个标记：开关关闭时异步尽力写入；开关开启时按下一条的顺序写入。
  - **写入顺序**（开关开启时）：块级授权为 `restore`，并且要交付的值不满足默认门槛（即短值）时，必须**先成功执行 `MarkRestored`，再交付明文**。标记失败时：
    - 如果这个块还没有输出，就保留占位符；
    - 如果已经无法撤回，就按协议执行 `Abort`。

    网络写入返回失败、但标记其实已经写入的情况，按保守方向处理：不撤销标记，宁可多脱敏。
  - **追溯范围**：开关开启后，对存储中**已经有** `restored_at` 的映射立即生效，包括开关关闭期间异步写入的标记；开关关闭期间没有写成功的历史还原不追溯。
  - **重新脱敏时的优先级**（C4 `ForceKnown`）：已有占位符所在区间受保护 > 策略 `Allow` > `ForceKnown`。网关没有 `Ignore`。`ForceKnown` 对所有长度**一律按词边界匹配**，例如 `root` 不会命中 `rootfs`。最短 2 字节，与 `Include` 的下限相同。
  - **复检**：对 `ForceKnown` 的值做复检时，只检查已有占位符区间**之外**的、按词边界出现的位置，**不把**刚替换上的占位符内部的子串当作残留。
- **冷会话或已过期的作用域：不拒绝，不中断**。按 §5.8 的情况 1 当作新请求重新脱敏。作用域密钥是稳定的，所以规则能检出的值会按 §5.6 有条件地得到一致的占位符，并重新写回存储。旧历史中找不到映射的占位符按 `not-found` 原样保留。

### 5.10 无明文审计与明文防泄露清单

**审计只记录以下内容**：时间、tenant、`scope_id`（本身就是 HMAC 值）、`key_id`、端点、模型、各 Kind 的命中数、还原数和 `not-found` 数、不可扫描块的数量和 MIME 类型（D3）、`file_id` 引用数、决策（转发或拒绝，附原因码）、块级还原授权结果、延迟。

- 模型名和 MIME 只输出**白名单内的规范值**，不在白名单的记为 `other`，以免客户端借这些字段写入任意文本。
- **不记录**：请求体、响应体、原值、占位符 hint（hint 会暴露前缀，例如 README 中的 `sk-•••• (48)`）、principal 原文。

**明文防泄露清单**（每一项都要在代码审查和测试中确认）：

| 落点 | 要求 |
|---|---|
| 网关日志 | 不打印请求体、响应体或 `ValueNode`；错误信息用固定文本，与 [engineering-standards.md「安全不变量」](engineering-standards.md#安全不变量)一致 |
| `httputil.ReverseProxy.ErrorLog`、HTTP 服务器日志 | 替换为不带请求体的实现 |
| panic | 每个 handler 都要 recover；不要用 `%v` / `%+v` 打印请求结构 |
| 上游错误体 | **不能无条件透传**。D3 透传的媒体、`metadata` 等字段可能含未脱敏内容，上游错误信息可能原样引用它们。网关把错误包装成固定结构：状态码 + 白名单内的 `type`/`code` + 经 `engine.Redact` 清洗并截断后的 `message`。错误体永不还原 |
| APM / OTel / 访问日志 / sidecar | 禁止采集请求体和响应体 |
| core dump、swap | 部署时关闭 core dump，按需锁定内存 |
| 存储 | 只存密文、盲索引、墓碑；key 名不含明文或 principal 原文 |
| Known 匹配器 | 常驻时不保存明文（§5.8） |
| 测试快照 | 只用合成的测试值 |

### 5.11 失败语义

总原则：请求侧 fail closed，响应侧 fail safe。

| 环节 | 失败时 | 是否发往上游 |
|---|---|---|
| 鉴权失败，或无法确定作用域 | 401 / 403 | 否 |
| `previous_response_id` 无归属记录或越界；遇到不支持的上游历史引用 | 403 / 400 | 否 |
| 端点不在白名单；块类型未知 | 404 / 400 | 否 |
| 有不可扫描的媒体，且 `on_unscanned_media: reject` | 400 | 否 |
| 超过体积上限（单个节点、总量、解压后、替换膨胀） | 413 | 否 |
| 非法 Unicode；对象的键或非字符串节点里检出敏感值 | 400 | 否 |
| 检测器报错、`verify` 失败、整体复检失败、内层 JSON 写回后不再合法 | 400 / 500，附固定原因码 | 否 |
| HMAC 的 `ctr` 超过上限；冲突、缺项、epoch 变化的重试次数用尽；匹配器重新同步超过上限 | 503 | 否 |
| 存储或 KMS 不可用；提交失败；提交结果无法确认 | 503 | 否 |
| 有不可扫描的媒体，且策略为 `allow_with_audit` | 原样透传，记审计 | 是 |
| 响应侧：存储读取失败、占位符 `not-found` / `kind-changed`、授权为 `masked`、工具名缺失 | 保留占位符（不泄露），记计数 | — |
| 响应侧：tool 参数不是合法 JSON，或缓冲超过上限 | 不还原，按脱敏态原样发出 | — |
| 响应侧：开关开启时 `MarkRestored` 失败 | 保留占位符，或执行 `Abort` | — |
| 响应侧：续接归属登记失败；lease 丢失；工具名或 `call_id` 冲突；上游断流；内部错误 | **Abort**：丢弃未完成的 tool 缓冲，不发正常结束事件，发协议错误事件或直接断开 | — |
| 上游返回错误 | 按 §5.10 固定包装后返回，不还原 | — |

## 6. 对 core 的最小增量改造

**原则**：

- 只增加，不修改现有行为；默认值保持个人 App 的现状；
- 依然只用标准库；不引入租户、存储或协议相关的知识；
- 以下格式一律不变：`RMASK_<KIND>_<id>`、`tokenRe`、`vault.bin`（`RMV1`）、`policy.bin`（`RMP1`）。

**源码兼容性说明**：下面的提议大多以「给 `engine.Options` 加字段」的方式表述。仓库内对 `Options` 的调用都用命名字段，加字段不会影响这些调用。如果还要照顾外部代码用**未命名复合字面量**构造 `Options` 的写法，可以改为提供独立的新选项类型或新函数（例如 C6 的 `PlanOptions`），只承诺仓库内命名字段调用的兼容性。这一点在实施时由维护者决定。

| # | 改动（提议命名） | 位置 | 为什么需要 | 向后兼容 |
|---|---|---|---|---|
| C1 | 可选的 ID 分配钩子，例如 `Options.AssignID func(kind, value string, attempt int) (string, error)`；另外导出 `engine.EncodeID([]byte) string` 和 `engine.CheckID(string) error`，用来复用未导出的 `idChars` 字母表 | `engine` | 支持作用域内确定性 ID（§5.6）。现有的 `newPlaceholder(kind, text, m, used)` 拿不到 value，需要把 value 传进去 | 钩子为 `nil` 时继续用 `NewID`。钩子返回的 id 仍要**全部**经过以下校验：字母表与长度、至少一位数字、不出现在输入中、`PlaceholderByID` 未被占用 |
| C2 | 有界流式还原器 `NewStreamRestorer(src Source)`，含 `Write(chunk) []RestoreSegment` 和 `Flush()`；同时提供整段的有界 oracle，例如 `RestoreIssued(text, src)` | `engine`，新文件 | 实现 §4.6 的 47 字节有界语法，按分段输出，由调用方决定如何转义 | 新增类型，不改变 `Restore`、`tokenRe` |
| C3 | 预编译的只读策略快照，例如 `policy.Compile(Config) (*Compiled, error)`，以及 engine 中接收 `*Compiled` 的入口 | `policy` + `engine` | `Config` 中有公开的 map 和 slice，**并发修改时不安全**；冻结后（深拷贝并且不再修改）可以并发读取。每次调用 `Analyze` 都会执行 `Config.Validate()`，其中对自定义正则 `regexp.Compile` 一次（[policy.go](../core/policy/policy.go)），`ruleFindings` 又再编译一次（[userpolicy.go](../core/engine/userpolicy.go)）。服务端需要只编译一次、可以跨请求共享的快照 | App 继续使用 `Options.Policy *policy.Config` |
| C4 | 可选的强制已知值，例如 `Options.ForceKnown []Known`：不受 `knownKeyLen` 和 `repeatable` 门槛限制，一律按词边界匹配，最短 2 字节，优先级见 §5.9 | `engine` | 实现 `remask_restored_short_values` | 默认为空，行为与现在相同 |
| C5 | 导出的带键名上下文的值检测，例如 `detect.KeyedValue(name, value string) (Finding, bool)`，内部复用 `fields.go` 中未导出的 `classifyName` 和 `fieldValue` 的名称分类与值形态评级 | `detect` | §4.3 要求按解码后的逻辑值检测，同时保留键名线索，不能把键和值拼回源码 | 新增函数；现有检测器行为不变 |
| C6 | 两阶段计划 API，例如 `engine.Plan(text, PlanOptions) (*Plan, error)` → `engine.Render(plan, assign)` → `engine.VerifyRendered(...)`。`PlanOptions` 接受 `KnownMatcher` 接口（盲匹配器）和预编译策略 | `engine` | 支持跨节点统一计划、批量分配 ID 和同语义复检（§4.4），并让 20 万条规模的作用域可以使用不含明文的匹配器（§5.8） | 新增 API。`Analyze` 保持现有签名和行为；之后可以在内部改为基于 Plan 实现，但前提是现有测试全部通过 |

**不需要改动的部分**：

- `engine.Mappings` / `engine.Source`：保持同步接口，不加 ctx，网关用请求内 overlay 来适配；
- `engine.Restore` / `FindPlaceholders` / `verify`：桌面版的语义不变；
- `detect` 现有的检测器和规则；
- `vault`：只供 App 使用；
- `MaxInput`：不变，网关在外层另设上限；
- `app/`：不需要任何改动。

**每项改动的验收要求**：

- `make test` 全部通过（包括 App 的现有测试）；C1、C2、C6 还要跑 `make fuzz`；`core/go.mod` 仍然没有 require。
- C1：钩子为 nil 时，`TestNewIDHasDigit`、`TestRestoreGluedPlaceholders` 等现有用例不受影响；钩子返回不合规的 id 时被拒绝。
- C2：新增 fuzz（§4.6 中定义的两条等价性）。
- C5：同一个逻辑值，无论是以带键名的源码文本形式检测，还是以 `KeyedValue` 形式检测，命中结果一致（以语料为基础）。
- C6：对单个节点，`Plan` + `Render` 的输出与 `Analyze` 在语料和 fuzz 上逐字节一致。

## 7. 分阶段路线与验收门禁

每个阶段都按 [engineering-standards.md「验收与证据」](engineering-standards.md#验收与证据) 的要求，分别报告哪些「运行并通过」、哪些「只读过测试」、哪些「手工验证」、哪些「未验证」。目前没有 CI，所有结论都要注明是本地运行的结果。

### 7.1 Phase 0 MVP

**范围**：

- **core**：C1–C6。如果 C6 来不及，可以暂用 §4.4 的过渡方案，但该方案只适用于条数低于配置上限的作用域。
- **`gateway/` 模块**：
  - 三个 Adapter（§4.2），支持流式和非流式；
  - 内层 JSON 递归与逻辑值处理（§4.3）；
  - 两阶段计划与三向 overlay（§4.4）；
  - 块状态与工具授权（§4.5）；
  - 47 字节有界流式还原，以及 Finish / Abort（§4.6）；
  - tool 参数完整缓冲（§4.7）。
- **身份与配置**：虚拟 Key 鉴权，**静态配置的角色**；静态的租户配置，包括策略快照、还原授权、上游凭据与路由、`on_unscanned_media`、`remask_restored_short_values`、容量与 TTL。
- **续接**：续接归属登记与校验（§5.3）。
- **存储与密钥**：
  - Redis 持久化存储，含原子提交、lease、幂等键、墓碑、已还原标记（§5.7）；
  - Known 匹配器的版本化单飞加载与增量更新（§5.8）；
  - 本地 `KeyProvider` 提供 KEK，按 scope 派生 DEK（§5.5）。
- **审计与失败处理**：不含明文的审计（stdout 或文件）；上游错误的固定包装；§5.11 中的全部失败语义。
- **不包括**：管理 UI、OIDC、PG、KMS、对外的 `/v1/mask` / `/v1/restore`。

**验收门禁**：

| 类别 | 证据 |
|---|---|
| core 回归 | `make test`、`make fuzz` 全部通过；`core/go.mod` 没有 require；App 行为不变 |
| gateway 单元测试与竞态 | 在 `gateway/` 下运行 `go test -race ./...`，全部通过 |
| 流式等价 fuzz | **单独执行**新增的 stream fuzz（不止 `make fuzz` 默认覆盖的 `FuzzRoundTrip`）：任意切分下，输出与有界 oracle 逐字节一致；对不含无界旧语法竞争候选的输入，输出还与 `engine.Restore` 逐字节一致；还原产物不会被回送进词法器 |
| 逻辑值一致与转义 | 同一个逻辑值含引号、反斜杠、换行、非 ASCII Unicode，并分别使用**不同的等价转义写法**（例如 `\"` 与 `"`）时，出现在普通文本节点和 tool 参数节点里得到**同一个 HMAC、同一个 token**（双向断言）；三种协议的 tool 参数还原后都能被 JSON 解析，值逐字节一致，不出现双重转义；重复键、非法 Unicode、非字符串节点、对象的键、schema 注释字段的处理与 §4.3 一致 |
| 跨字段一致 | 同一个值出现在 `system`、历史消息和 tool 参数里时，得到同一个占位符；6–7 字节的可重复值在本轮传播中，跨节点同样生效；整体复检能拦截人为注入的漏网值，并且不会把占位符内部的子串误判为残留 |
| 协议回放 | 用真实 SDK（Anthropic、OpenAI Chat、OpenAI Responses）对 mock 上游录制并回放：上游收到的请求体中不含种子密钥；客户端得到的结果与不经网关时语义一致；thinking 和 reasoning 的签名字节不变；**逐模型**验证带工具往返的 extended thinking 块能被接受，结果记入支持矩阵 |
| 工具授权 | 三种协议分别覆盖：两个工具并行，一个允许还原、一个拒绝；参数先于名称到达；名称缺失；收尾副本（`output_text.done`、`content_part.done`、`function_call_arguments.done`、`output_item.done`、`response.completed` / `failed` / `incomplete`）复用同一个决定；被拒绝工具的种子值在**所有 delta 和所有收尾副本中都没有被还原**，已脱敏的字节按规则保留；最终参数没有被重复累加；授权确定前没有发生解密调用 |
| 续接授权 | 同一租户的两个 principal 之间；同一个 principal 的不同收窄会话之间；无来源的 `previous_response_id`；`conversation` / `item_reference`。以上越界续接，mock 上游都收到 **0 次**调用 |
| 多轮回流 | 多轮会话中，还原后的值作为历史回传：每一轮出站请求中都不出现 ≥ 8 字节且 `repeatable` 的种子值，同一个值的占位符在保留期内跨轮不变；开启 `remask_restored_short_values` 后短值也不出现；`MarkRestored` 失败时短值不会被交付 |
| 提交与故障注入 | 并发冲突（同一作用域、同一个值，N 个网关实例并发写，最终只有一个映射）；容量淘汰（被 lease 引用的映射不会被淘汰；墓碑阻止同一 id 被绑到另一个值）；应答丢失（`CheckCommit` 按幂等键核查，结果确认之前不转发）；Redis 主节点重启或主从切换（行为与本页写明的 RPO 一致）；长时间流式请求期间，lease 续期能保护在途映射 |
| 隔离与加密 | 用错误的 scope AAD 解密失败；用另一个作用域的 DEK 解密失败；跨租户不可见 |
| Known 数据面 | 「已过期」与「副本冷启动、存储中仍有效」两种情况分别正确处理（后者必须加载真实快照）；增量游标太旧时触发重新同步；超过重新同步上限返回 503 |
| 20 万条作用域实测 | 对一个 200000 条的作用域，分别在冷缓存、热缓存和多租户并发下实测，并**记录到本页**：p95 / p99 的额外延迟、每个请求的解密次数、每个请求的 Redis 读写字节数、进程峰值内存。门禁阈值由维护者在实测前确定，本页不预设数值 |
| D3 策略 | 在 `allow_with_audit` 下，媒体原样透传，审计中有数量和 MIME；在 `reject` 下返回 400，mock 上游收到 0 次调用 |
| fail closed | 存储或 KEK 不可用、检测器报错、未知块、超过体积上限、提交结果无法确认时，mock 上游**收不到任何请求** |
| Abort | 上游中途断流时，客户端收不到不完整却被标记为正常结束的 tool 参数，也收不到 `[DONE]` / `message_stop` |
| 防泄露 | 在全部测试中植入种子密钥，在网关日志、审计输出、存储的原始字节、错误响应（含包装后的上游错误）中都 grep 不到种子值 |

### 7.2 Phase 1 V1 企业化

- KMS 或 Vault Transit 作为 KEK，支持 DEK 轮换；PG 存储作为可选项，并提供从 Redis 迁移的说明。
- **OIDC 与管理 API 的角色配置**（替代 MVP 的静态配置角色）；租户策略与还原规则的管理 API，只读写配置，不接触任何明文；策略发布时执行凭据类不可降级的校验（§5.4）。
- 性能：
  - 跨副本的 Known 增量优化，例如由提交方推送版本通知；
  - 按 `(scope, policy_ver, mapping_ver)` 加 `HMAC(节点逻辑值)` 作为键缓存节点结果，未变化的历史消息不再重复检测；缓存命中后仍要通过整体复检。
  - 优化前后都要实测，并把数据记录到本页。README.zh-CN.md「本地映射存储」里的数字（200000 条时，预览 7 KB / 100 KB / 1 MB 文本约 0.06 / 0.14 / 0.9 秒）是个人 App 在本机上的实测，**不能当作网关的延迟数据**。
- 评估以下事项：tool 参数的「字符串内部增量还原」；非字符串节点是否允许转成字符串；Files API 的归属登记（缩小 `file_id` 的剩余风险）；thinking 前缀的兼容方案。
- 指标与告警：按原因码统计的拒绝率、`not-found` 比例、不可扫描媒体的比例、Abort 次数、存储错误、重新同步次数。
- **门禁**：Phase 0 的全部门禁；DEK 轮换前后的数据都能解密；PG 与 Redis 的一致性对照测试（包括双向唯一约束）；管理 API 不返回任何明文；对 OIDC 角色重新跑一遍工具授权回放。

### 7.3 Phase 2 V2 生态扩展

- 新增 Gemini、Bedrock、Vertex 的 Adapter。它们复用引擎、存储和授权；每家的认证、签名（例如 SigV4）和路由在网关上游层单独集成。
- 协议无关的 `/v1/mask`、`/v1/restore`：受还原权限约束，只作用于调用方自己的作用域，不支持枚举；同时提供 Go SDK。
- `gateway/internal/protocol` 稳定后，评估是否抽成公共模块（零依赖），以便嵌入 Envoy ext_proc、Higress、Kong 等已有网关。（**已被取代**：公共模块已抽成 `llm/`；不做网关插件，由集成方自行接入，见文首 2026-12-17 说明。）
- 个人 App 的本地代理模式（复用协议适配）：这会改变 README 中「App 不发起任何网络请求」的承诺，**需要维护者另行决定**，批准之前不实施。（**已被取代**：维护者已批准，已由 `local/` 与 `app/proxy.go` 实现，默认关闭。）
- **门禁**：每个新 Adapter 都要通过与 Phase 0 相同的回放、流式等价、逻辑值一致与转义、工具授权、续接授权（如果该协议有类似的引用）和防泄露测试。

### 7.4 实施时需同步的文档

Phase 0 交付时，前五行已经同步（见各文档）。`SECURITY.md` / `CONTRIBUTING.md` 不在本次同步范围内，尚未更新。（2026-12-17：`SECURITY.md` / `CONTRIBUTING.md` 已同步，范围包括 `llm/`、`local/` 与 App 本地代理。）

| 文档 | 需同步的内容 | 时机 |
|---|---|---|
| [README.zh-CN.md](../README.zh-CN.md) 与 [README.md](../README.md) | 在「本期交付」「架构」中加入 `gateway/`；改写「未来：模型与 MCP」中以 MCP 为主路径的表述；补充网关的安全边界（§2.4）；「已验证」只记录实际跑过的网关验证 | Phase 0 交付时 |
| [architecture.md](architecture.md) | 在模块职责表中加入 `gateway/*`；在权威状态表中加入 §3.4 的内容；新增网关的代表性调用路径（脱敏并转发、流式还原、续接校验）；在跨边界同步点中加入「`ValidKind` ↔ 流式有界语法」和「Adapter 字段白名单 ↔ 上游 API 版本」 | Phase 0 交付时 |
| [engineering-standards.md](engineering-standards.md) | 把「安全不变量」中 `core` 一条的理由从「未来 MCP Server」改为「App 与 gateway 共用」；新增「网关」章节（先提交后转发、请求侧 fail closed、逻辑值为准、无明文审计、作用域上限、续接归属、不提供明文查询接口）；在「占位符与还原」中加入 C1、C2、C6 的验收；在验收表中加入「协议适配 / 网关」一行（含 `go test -race` 与 stream fuzz） | C1–C6 合入时；Phase 0 交付时 |
| [AGENTS.md](../AGENTS.md) | 在「仓库与命令」中加入 `gateway/` 模块及其测试命令；在「开发事件 → 去哪里查」中加入「改协议适配 / 网关存储 / 还原授权 / 续接授权」 | Phase 0 交付时 |
| `Makefile` | 已决定：`make test` 仍只测 `core` 和 `app`；新增 `make test-gateway`、`make fuzz-stream`、`make gateway` 三个目标 | Phase 0（已完成） |
| [SECURITY.md](../SECURITY.md) / [CONTRIBUTING.md](../CONTRIBUTING.md) | 网关的漏洞报告范围；网关测试只用合成密钥 | Phase 0 交付时 |

## 8. Phase 0 实现状态与实测

本节记录 Phase 0 实际落地的内容。数字都来自本机实际运行，没有 CI。凡是写「未运行」「未实测」的项，就是没有做过。

### 8.1 模块与 core 增量

- `gateway/`：独立模块 `rmask/gateway`，Go 1.24，引用 `rmask/core`（`replace => ../core`）。外部依赖只有 `github.com/redis/go-redis/v9` 和 `gopkg.in/yaml.v3`。
  - 包结构：`cmd/rmask-gateway`，以及 `internal/` 下的 `protocol`、`proxy`、`authn`、`authz`、`config`、`keys`、`store`（含 `scope.lua`）、`known`、`audit`。
  - 2026-12 拆分（行为不变）：可复用部分移到独立模块 `llm/`（`rmask/llm`，只依赖标准库与 `rmask/core`），网关只保留企业外壳：
    - `llm/protocol`、`llm/keys`、`llm/known`、`llm/audit`：原 `internal/` 同名包整体移动；
    - `llm/authz`：还原授权与续接校验，去掉 YAML 解码（规则的 YAML 形式改由 `gateway/internal/config` 解码后转换）；
    - `llm/identity`：`Principal`、`ValidLabel`、`NormalizeIdentity`、`ComputeScopeID`（来自原 `authn`；虚拟 Key 鉴权仍在 `gateway/internal/authn`）；
    - `llm/store`：`Store` / `SentStore` 接口、内存实现、`MappingDigest` 与各实现共用的参数校验，共享契约测试在 `llm/store/storetest`；Redis 实现（`redis.go`、`scope.lua`、`sent_redis.go`、`ValidateRedis`）移到 `gateway/internal/redisstore`；
    - `llm/filter`：原 `proxy` 中鉴权之后的请求侧流程（`plan.go`、`sent.go`、控制头、解压、作用域）与响应侧粘合（还原、lease 续期与释放、已还原标记、续接登记、2xx 后写记录、上游错误净化），以 `Begin` → `Txn` 的事务形式提供，不发上游请求、不持有上游凭据；
    - `gateway/internal/proxy`：虚拟 Key 鉴权 → 租户 → 并发槽 → 路由 → `filter.Begin` → 带租户凭据转发 → 经 `Txn` 回写响应 → 审计。
- `core/` 的 C1–C6（§6）已全部落地，`core/go.mod` 仍然没有 `require`：

  | 编号 | 落地的 API |
  |---|---|
  | C1 | `Options.AssignID`，以及 `EncodeID` / `CheckID` |
  | C2 | `NewStreamRestorer`、`RestoreIssued`、`MaxIssuedPlaceholderLen` = 47 |
  | C3 | `policy.Compile` / `Compiled`，以及 `Options.CompiledPolicy` |
  | C4 | `Options.ForceKnown` |
  | C5 | `detect.KeyedValue` |
  | C6 | `Plan` / `Render` / `VerifyRendered`，以及 `KnownMatcher` |

  另外，强制已知值现在同时执行常规残留检查和词界检查（`forcedAt` / `hasOrdinaryLeak`）。

### 8.2 已落地的契约（与 §1–§7 的设计相比有补充或改动）

| 主题 | 实现 |
|---|---|
| 存储后端 | 配置项 `storage.backend`，默认 `redis`。使用 Redis 时必须显式写出 `redis.addr`，不会隐式连接本机 Redis。内存存储必须显式写 `storage.backend: memory`，而且不能同时出现 `redis` 段；启动时会提示「重启后映射全部丢失」，只用于开发和测试 |
| Redis 启动预检 | `store.ValidateRedis` 只读 INFO，要求 `redis_version` ≥ 7.4（字段级 `HPEXPIREAT` 需要）、`maxmemory_policy` = `noeviction`、`aof_enabled` = 1。任一不满足，`rmask-gateway` 就拒绝启动，并输出固定的英文错误 |
| 提交结果与幂等记录 | `CommitResult` 不再携带记录副本，只有 `Meta`、`LeaseID`，以及所有 (id, kind, blind index) 的 `Digest`（`store.MappingDigest`，SHA-1）和 `Count`。Redis 中的 `o:` 字段同样只存这份摘要，保留期为 `max(lease, min(5 分钟, 作用域 TTL))`。网关通过比对摘要确认提交 |
| 版本与变更日志 | 只复用、不新增也不淘汰的提交不再递增 `version`，也不写变更日志，只更新 `lru_version`、pin、lease 和滑动 TTL。既不新增也不复用映射的请求完全不提交，因此没有 lease 和 `o:` |
| Known 匹配器 | 「不可变基座 + 有界增量层」：每次变更只复制增量部分；当增量加隐藏条目超过 `max(256, 基座条数/8)` 时才压实。滚动哈希的乘数由作用域 index key 经 HMAC 派生，内存中不保存不带密钥的哈希 |
| 单请求上限 | 每次提交新增映射 `MaxNew` = 512，复用映射 `MaxReused` = 8192。单请求中不同脱敏值上限 8192。跨节点传播和残留复检各自的「值个数 × 文本字节数」不得超过 1 GiB，超出返回 413。读取存储按每批 1024 个分块 |
| 客户端控制头 | 白名单透传：Anthropic 的 `anthropic-version`（YYYY-MM-DD，缺省 `2023-06-01`）和 `anthropic-beta`；OpenAI 的 `OpenAI-Beta`。每个头最多出现一次、不超过 512 字节，内容只能是逗号分隔、字符集为 `[A-Za-z0-9._=-]` 的 token，否则返回 400 且不请求上游。客户端的鉴权头和其余头都不透传 |
| Responses 输入 | `reasoning` 条目缺少非空字符串形式的 `encrypted_content` 时返回 400，防止借共享的上游凭据按 id 引用他人已存储的推理内容 |
| 中止帧 | Anthropic 发送 `event: error`；Chat 发送 `data: {"error":{"type":"gateway_error",...}}`；Responses 发送 `event: error` 加 `{"type":"error",...}`。三者都不发送 `[DONE]`、`message_stop` 或 `response.completed`，并丢弃未完成的 tool 参数缓冲 |
| 审计字段 | 媒体相关字段为 `unscanned_media_count`、`media_types`（MIME 白名单内的规范值，其余记为 `other`）、`file_id_count`。来自可信来源的计数（`hits`、`restored`）保留通过 `engine.ValidKind` 校验的自定义 Kind；从上游文本解析出的计数（`not_found`）只保留内置 Kind；其余一律归入 `OTHER` |
| 已发送文本记录 | 同一作用域、同一上游路由内，发过的文本节点按当时的样子重发，稳定 Prompt Cache 的前缀。记录只存带密钥的哈希、位置和占位符 id；记录按 principal 存放、总量有界；只在上游 2xx 应答之后写入；重发前核对绑定，失败就按新文本脱敏；记录的读写失败和记录引用的 id 都不会让请求失败。详见 [§8.6](#86-已发送文本记录sent-memo) |
| 监听与部署 | `rmask-gateway` 默认监听 `127.0.0.1:8080`，只提供明文 HTTP。生产环境必须在前面部署 TLS 终止（反向代理或 Ingress），并把网关放在隔离网段（§2.4「网关成为密钥汇聚点」） |

### 8.3 本机实测：20 万条作用域，真实 Redis 8

**命令**：`RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`，在 `gateway/` 下运行。测试代码见 `gateway/internal/proxy/bench_200k_test.go`；不设置这个环境变量时，该测试会跳过。

**环境**：

- 本机 macOS；Redis 8.0.1，配置 `appendonly yes`、`maxmemory-policy noeviction`，通过 unix socket 与测试进程同机连接。
- 数据规模：租户 0 的作用域有 200,000 条映射，另外 3 个租户各 20,000 条。写入耗时 6.02 秒。
- 2026-12-15 加入已发送文本记录（§8.6）后重跑，记录为默认开启。压测请求每次只有一个新文本节点，所以记录全部未命中：每个请求多一次 `GetSent` 和一次 `PutSent`。

**延迟的测量方式**：在进程内围绕 `Handler.ServeHTTP` 计时，上游是本机回环的 echo 服务。直接请求这个上游的基线是 p50 50µs、p95 70µs、p99 160µs，所以下表中的延迟基本都是网关自身耗时。

| 场景 | 延迟 | 每请求解密次数 | 每请求 Redis 字节（写入 / 读出） |
|---|---|---|---|
| 冷缓存首请求，20 万条作用域（3 次） | 1.25 s、1.24 s、1.20 s | 200,040 | 约 646 KB / 63.6 MB |
| 冷缓存首请求，2 万条作用域（3 个租户） | 117、118、125 ms | 20,040 | — |
| 热缓存，只复用（300 个请求，每个 20 个值） | p50 2.2 ms，p95 3.76 ms，p99 5.41 ms，最大 5.71 ms | 59.7 | 8,740 B / 15,333 B |
| 热缓存，带新增（300 个请求，每个 18 个复用值 + 2 个新值） | p50 3.13 ms，p95 6.18 ms，p99 8.07 ms，最大 10.78 ms | 57.1 | 9,266 B / 14,407 B |
| 4 个租户并发（每租户 8 个协程，共 1280 个请求，每个 19 个复用值 + 1 个新值） | p50 33.98 ms，p95 51.43 ms，p99 79.16 ms，最大 83.17 ms；吞吐 866 请求/秒 | 56.4 | 8,331 B / 14,851 B |

2026-12-17 把可复用部分拆到 `llm/` 之后，在同一台机器上重跑：冷缓存首请求约 1.2 秒，热缓存 p50 2.07 ms（这次只记录了这两个数字）。

加入记录之前的上一轮实测（同一台机器）：热缓存只复用 p50 2.31 ms、每请求写入 7,755 B；带新增 p50 3.22 ms、写入 8,286 B；并发 p50 38.53 ms、759 请求/秒。两轮之间的延迟差在本机噪声范围内，每请求写入的字节多了约 1 KB，主要是 `PutSent` 的脚本参数。

**内存**：

- Go 进程：堆内存峰值（HeapInuse，每 100 ms 采样一次）152.1 MiB，最大 RSS 215.7 MiB。
- Redis：`used_memory` 在写入后为 206.75M（`used_memory_human`），测试结束时为 195.08M，`used_memory_peak` 为 210.32M。

**说明**：

- Redis 字节数取自服务端 `total_net_input_bytes` / `total_net_output_bytes` 的差值，包含读取 INFO 本身的少量开销。
- 并发场景中，32 个协程和 Redis 在同一台机器上争用 CPU，不代表跨机部署时的数值。
- 维护者没有预先设定门禁阈值，所以本节只记录实测值，不判定「达标」与否。
- 每请求解密约为每个值 3 次：请求阶段读取已有映射 1 次、响应还原 1 次，第三次的来源尚未定位。

### 8.4 §7.1 门禁的当前状态

| 门禁 | 状态 |
|---|---|
| core 回归 | 已运行并通过：`cd core && go test -race ./...`，`FuzzRoundTrip` 运行 15 秒。`make fuzz` 的完整 60 秒没有运行。`app/` 测试在本机因缺少 `frontend/dist` 无法运行，而且这一阶段没有改动 `app/` |
| gateway 单元测试与竞态 | 已运行并通过：`make test-gateway`（`go test -race ./...`，9 个包） |
| 流式等价 fuzz | `make fuzz-stream`（`FuzzStreamRestore` 60 秒，约 1233 万次执行）已运行并通过（2026-12-15，加入已发送文本记录时） |
| 逻辑值一致与转义、跨字段一致 | 已有自动化测试：`protocol/request_test.go`、`proxy/proxy_test.go`、`core/engine/plan_test.go` |
| 协议回放 | 只做了 mock 上游的三协议往返（流式和非流式），已通过。**真实 SDK 回放没有运行**：`TestSDKReplay` 需要设置 `RMASK_SDK_PYTHON`，否则跳过。**extended thinking 带工具往返的逐模型支持矩阵还没有做** |
| 工具授权 | 已有自动化测试，包括 `response.failed` 和 `response.incomplete` 两种收尾副本（`proxy/gates_test.go`） |
| 续接授权、多轮回流、隔离与加密、Known 数据面、D3 策略、fail closed、Abort、防泄露 | 已有自动化测试，并在本地通过 |
| 提交与故障注入 | 已覆盖：多副本并发收敛（6 个 Handler 共享同一个 Redis）、容量淘汰时 lease 保护、应答丢失（`CheckCommit` 故障注入）、Redis 进程重启。**未覆盖：Redis 主从切换的故障注入** |
| 20 万条作用域实测 | 已运行，数据见 §8.3 |
| 已发送文本记录 | 已有自动化测试并在本地通过（`proxy/sent_test.go`、`store/sent_test.go`、`config/config_test.go`）：三协议的历史原样重发、策略变更、跨路由与跨 principal 不命中、转义写法、绑定失效回退、读写与格式故障注入、复检不放宽新文本、内存与 Redis 的原始字节防泄露、两代容量与 TTL |
| 单请求复用上限 | **8192 这个上限值没有压测过**。已测的最大规模是：store 层单次提交复用 2048 个映射，proxy 层单请求复用 640 个映射。复用量很大时 Lua 对 Redis 的阻塞时长未知 |

2026-12-17 拆出 `llm/` 之后（本机，没有 CI）：`cd core && go test -race ./...`、`cd llm && go test -race ./...` 通过；`make test-gateway`（Redis 8.0.1）通过，网关测试数从拆分前的 178 个变为 182 个，原有测试全部保留；`make test` 通过（`app/` 的测试这次可以运行）；`make fuzz-stream` 60 秒（约 1295 万次执行）通过；20 万条压测重跑见 §8.3。上表中的未完成项仍未完成。

### 8.5 已知未完成项

- 真实 SDK 回放，以及 extended thinking 的逐模型支持矩阵。
- Redis 主从切换和异步复制丢写的故障注入。
- 8192 复用上限的压测。
- ~~总扫描预算目前只是一个上限（1 GiB），扫描开销仍随「值个数 × 文本长度」线性增长，没有改成多模式匹配。~~。跨节点传播和残留复检已改为一次构建的 Aho-Corasick 多模式扫描。1 GiB 仍作为候选值集合与文本规模的防御性上限。
- 每请求第三次解密的来源。
- ~~`SECURITY.md` / `CONTRIBUTING.md` 的同步（§7.4）~~：2026-12-17 已完成。

## 附录：交叉审查修订对照

| 审查项 | 修订位置 |
|---|---|
| P0-1 JSONSource 值身份与双重转义 | §4.1（`ValueNode`）、§4.3（全节）、§4.7、§6 C5、§7.1「逻辑值一致与转义」 |
| P0-2 20 万条作用域的 Known 数据面 | §3.4、§4.4 第 3 步、§5.7（`Meta` / `Snapshot` / `Changes`）、§5.8（全节）、§6 C6、§7.1「Known 数据面」与「20 万条作用域实测」、§7.2 |
| P0-3 Responses 续接授权 | §4.2「上游历史引用」、§5.1、§5.2、§5.3（全节）、§2.4 中的 `file_id` 一行、§7.1「续接授权」 |
| P0-4 工具授权贯穿流式块与收尾副本 | §4.1（`Finish` / `Abort`）、§4.5（全节）、§4.6、§4.7、§5.4、§7.1「工具授权」 |
| P0-5 原子提交、lease 与 Redis RPO | §4.4 第 5 步、§5.6、§5.7（全节）、§2.4 中的写丢失一行、§7.1「提交与故障注入」 |
| P1-6 两阶段计划取代两遍 Analyze | §4.4 第 4 步与「过渡方案」、§6 C6 |
| P1-7 流式等价性的精确定义 | §4.6（全节）、§6 C2、§7.1「流式等价 fuzz」 |
| P1-8 `remask_restored_short_values` 的状态与时序 | §3.4、§5.7（`MarkRestored`）、§5.9、§6 C4、§7.1「多轮回流」 |
| P1-9 确定性 ID 的稳定边界与加密隔离表述 | §2.2、§5.2、§5.5、§5.6、§5.9、§7.1「隔离与加密」 |
| P1-10 上游错误体、metadata/schema、thinking 前缀、Abort | §1.1、§3.1、§4.2、§4.6、§5.10、§5.11 |
| P2-11 源码符号与描述精准化 | §3.2（`policy.Store`）、§3.3 与 §5.7（`vault` 上限）、§4.6（`tokenRe` / `prefixRe`）、§5.4（`IsCredential` / `Validate`）、§5.5（`policy.bin` 的 HMAC 标签）、§5.6（`idChars`）、§6（C3 措辞与 `Options` 兼容性） |
| P2-12 验收门禁与职责措辞 | §2.1 与 §4.1（Adapter 职责范围）、§7.1（`go test -race`、stream fuzz、D3 正反测试、「种子值未被还原」、静态配置角色）、§7.2（OIDC 与管理 API 角色） |

### 8.6 已发送文本记录（sent memo）

**问题**：`buildPlans` 对请求里的所有节点（包括历史消息）统一运行检测和 Known 匹配器。某个值在会话中途才第一次被识别（规则在后一轮带字段名时才认出它，或者从同作用域的其他会话学到），下一轮它在之前历史里出现的位置也会被替换成占位符。上游看到的前缀从那条历史消息开始改变，Prompt Cache 从那里失效，每轮都要重写整段缓存。映射过期、租户策略变更也会造成同样的结果。

**语义**（维护者拍板，不随实现调整）：

1. **全部保持**，与 Magpie 相同：同一作用域（tenant + principal，以及会话收窄）、同一上游路由内，之前发过的文本节点再次出现时，一律按当时的样子重发，包括当时以明文发出、现在已经成为已知值的部分，凭据类也一样。理由：这些值已经以明文发给了同一个上游，补遮收不回来。
2. **策略变更后不作废记录**：新增规则、总是脱敏的词、放行的值等变化不使旧记录失效；旧历史按当时的样子重发，新规则只作用于新文本。
3. 换了上游路由或作用域，记录不通用，必须按当前规则重新脱敏。

**记录内容**（不含任何值）：

| 部分 | 内容 |
|---|---|
| 密钥 | `K_scope_sent = HKDF(tenant root, "rmask-gw-sent-v1", tenant, scope_id)`，与盲索引密钥分开（[keys.go](../llm/keys/keys.go) `ScopeSentHMACKey`） |
| 记录名 | `HMAC(K_scope_sent, "sent-text" ‖ 上游身份 ‖ 键名 ‖ 节点逻辑值)` 的前 16 字节（hex）。`K_scope_sent` 由含会话收窄的 `scope_id` 派生，所以会话之间互不命中。逻辑值是解码后的值（§4.3），所以同一段文本换一种 JSON 转义写法也是同一条记录 |
| 上游身份 | 长度前缀编码的「路由 id ‖ 规范化目标 ‖ 凭据变量名」（[forward.go](../gateway/internal/proxy/forward.go) `routeIdentity`）。规范化目标是小写 scheme 和 host、显式端口（缺省补 443/80）、去掉末尾 `/` 的路径，与转发时拼出的地址一致；凭据只用 `credential_env` 的变量名，不用凭据值。运维把某个路由改到另一个厂商、代理或账号时，即使 id 不变，旧记录也不再命中 |
| Redis key | `rmask:sent:{tenant:principal_container}:cur` 和 `:old` 两个 hash。`principal_container` 是同一 principal 不带会话的作用域 ID，即容器只按 tenant + principal 划分，不随客户端可控的会话标识（`X-Rmask-Session`、`metadata.user_id`、`prompt_cache_key` 等）增长 |
| 记录值 | 版本（1 字节）＋ `HMAC(K_scope_sent, "sent-output" ‖ 当时发出的逻辑值)` 的前 16 字节 ＋ 每个遮住位置的 `(start uint32, end uint32, id 8 字节)`。没有 Kind、hint 或任何值的片段 |

**命中与重放**（[sent.go](../llm/filter/sent.go)、[plan.go](../llm/filter/plan.go)）：

- 检测和 Known 匹配照常对所有节点运行，跨节点传播、选中值集合与不启用记录时相同；命中只改变该节点怎么渲染。
- 记录引用的占位符 id 与本请求的其他映射一起批量读取，解密并核对盲索引后只进入 overlay。渲染之后，只有**成功重放的节点实际用到**、且本请求没有因为别的原因加载的 id，才列入提交的 `Reused`：提交会原子地确认它们仍然存在，并签发 lease、续 LRU。
- **记录不会让请求失败**：某次提交用到了记录带来的 id，而提交返回缺项、epoch 变化、冲突、容量不足、参数无效，或者结果核对不一致（id 在 Get 与 Commit 之间被改绑）时，本请求余下的重试一律不使用记录（释放这次的 lease，换新的幂等键），这些节点按新文本脱敏。只有存储不可用（`ErrUnavailable`）仍按原规则 fail closed，因为不用记录也提交不了。读取记录 id 失败时直接跳过记录。
- 重放条件，全部满足才使用：位置有序且在节点范围内；每个 id 在作用域内**当前**绑定的值，正好等于节点在该位置的字节（绑定校验）；按位置重建的输出，其摘要等于记录里的输出摘要；输出通过 `Restore` 往返。任一条不成立，该节点按新文本脱敏，审计 `sent_fallback` 加一。
- **为什么校验绑定，而不是让记录 TTL 不超过墓碑窗口**：映射过期越过墓碑窗口后，同一个 id 可能被重新绑定到别的值。只靠 TTL 覆盖不了作用域重建（`epoch` 变化）和容量淘汰，还会把记录寿命和映射保留期耦合在一起。校验绑定后，id 一旦指向别的值就不会被使用，模型回显这个占位符也不会被还原成错误的值；记录 TTL 可以独立配置。即使重放一侧的两道校验都失效，最后的整体复检也会因 `Restore` 往返不一致而拒绝请求（变异测试已确认）。
- **字节稳定**：有遮住位置的节点由网关重新编码（`json.Marshal`），输出逻辑值相同，字节就相同，与客户端的转义写法无关；没有遮住位置的节点保留客户端的原字节，逻辑值不变。

**复检**：命中节点只做 `Restore` 往返，并核对解码后的值与记录的输出摘要一致；`Selected` / `ForceKnown` 的残留检查只对命中节点放宽，因为命中意味着整段逻辑值与当时发出的文本相同，节点里没有新文本。未命中的节点和新文本仍按全部选中值和 `ForceKnown` 检查，强度不变（`TestSentMemoVerifyStillCatchesNewText`）。

**写入与故障方向**：

- 写入时机：上游返回 **2xx 状态**之后，在后台写入，整次写入共用一个短超时（`min(store_timeout, 2s)`），不阻塞向客户端回传响应；后台写入最多 64 个并发，超出时这次不写。写入本请求按新文本渲染的节点（包括回退的节点），并重写只在旧代中命中的记录。连接上游失败、上游返回非 2xx 时都不写。
- 为什么限定 2xx：记录的前提是「这段文本已经送达这个上游，补遮收不回来」。2xx 是上游确实接收并处理了请求的唯一明确信号；非 2xx 可能来自上游前面的代理或负载均衡（例如 502/503），不能证明模型厂商收到了内容。宁可少记一次（下一轮缓存失效），也不把可能没送达的明文当成已发送。
- 记录的读失败、写失败、格式损坏、引用的 id 读不到：都当作没有记录，按正常流程脱敏，缓存会失效，但请求不会因此被拦截，也不会以明文发出。只有原有的 fail closed 条件才会拦截请求。
- 同一段文本每次发出后都会覆盖记录，所以记录的是「上一次发出时的样子」。

**容量与配置**（顶层 `sent` 段，未知字段拒绝）：

| 配置项 | 默认值 | 校验 |
|---|---|---|
| `sent.enabled` | `true` | `false` 时不读也不写记录 |
| `sent.max_entries` | 32768（每个 tenant + principal） | 2 ～ 4,194,304 |
| `sent.max_bytes` | 4 MiB（每个 tenant + principal，按记录名＋记录值的字节计） | 524,544 字节（每代至少能放 4 条最大记录）～ 1 GiB |
| `sent.ttl` | 168h（7 天），从最后一次写入起算的滑动 TTL | ≥ 1s |

- **Redis 容量估算**：principal 由静态配置的虚拟 Key 决定，客户端无法增加。记录占用的上限约为 `principal 数 × (sent.max_bytes + sent.max_entries × 75 B)`，其中 75 B 是本机 Redis 8.0.1 实测的每条记录 hash 开销（填满一个默认配置的容器时，每条 74.4 B，`MEMORY USAGE` 与计入字节之差）。默认配置下每个 principal 不超过约 6.4 MiB；例如 1000 个 principal 约 6.3 GiB 上限，实际通常远低于此（典型记录只有 49 字节计入值，此时受条数上限约束，约 2.9 MiB）。部署时把这部分计入 `maxmemory`，因为映射存储要求 `noeviction`。
- 两代存放：写入当前代；当前代达到上限的一半（条数或字节）时变成旧代，原来的旧代整体丢弃。读取时两代都查，只在旧代命中的记录会被写回当前代。单条记录最多 64 KiB（约 4094 个位置）；超过一代字节上限的记录不保存。
- 每个请求多一次 `GetSent`（每 1024 个记录名一次 Lua 往返）和一次 `PutSent`。20 万条压测的数据见 §8.3。

**`remask_restored_short_values` 开启时**：命中节点按记录重发，不再对其中的短值做 `ForceKnown` 补遮。理由与「全部保持」一致：命中节点的整段文本当时就以这个样子发给了同一个上游。网关把值还原给客户端之后，客户端回传的助手消息，是网关从未发出过的文本（上游当时发出的是占位符版本），第一次出现时不会命中，照常按 `ForceKnown` 补遮，之后记录下来并重发的也是补遮之后的样子。所以这个开关对还原回流的保护不受影响；只有在值成为「已还原短值」之前就已经以明文发出过的文本，才会继续以明文重发。

**审计**：`sent_replayed`（按记录重发的节点数）、`sent_fallback`（有记录但校验不通过、按新文本脱敏的节点数）。

**参考**：思路来自 Magpie（MIT）的 `internal/redact/known.go` 中的 `sentSpans` 与 `sent_file.go`，网关的实现是重新编写的，没有移植代码。与 Magpie 的差别：记录名包含键名；记录里保存占位符 id，而不是检测区间和 Kind；重放前校验 id 的绑定和输出摘要；记录存放在共享 Redis 中，由多副本共用。

**测试**：`TestSentMemoBoundedPerPrincipal`（同一 principal 用 80 多个会话写入，Redis 中只有一个容器且计入字节不超过上限；会话之间不命中）、`TestSentMemoIDsNeverFailRequests`（记录 id 在 Get 与 Commit 之间消失、被改绑、让满载作用域无法腾出空间，请求都成功且上游只收到 1 次）、`TestSentMemoFollowsUpstreamTarget` 与 `TestRouteIdentity`（路由 id 不变而地址或凭据变量变化时不命中）、`TestSentMemoWrittenOnlyAfterUpstreamAccepts`（首次连接失败或返回 500 后，下一轮按当前已知值遮住）、`TestSentMemoKeepsHistoryAsSent`（三协议 × 内存与 Redis，含原始字节防泄露）、`TestSentMemoDisabledRewritesHistory`（关闭记录时的对照）、`TestSentMemoEscapingAndRouteAndPrincipal`、`TestSentMemoSurvivesPolicyChange`（含不启用记录的对照）、`TestSentMemoRebindingFallsBack`、`TestSentMemoFaultsMaskAsNew`、`TestSentMemoVerifyStillCatchesNewText`、`TestMemorySentContract` / `TestRedisSentContract`、`TestRedisSentFailureAndRawPrivacy`、`TestSentMemoConfiguration`。
