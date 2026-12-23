# 架构归属

本页回答：一个行为由谁负责、谁写权威状态、跨边界传什么、失败时谁兜底。产品层面的行为承诺与技术选型原因见 [README.zh-CN.md](../README.zh-CN.md)（「架构」「脱敏引擎行为」「本地映射存储」「安全边界」），这里不重复；面向集成方的 `llm/` 库契约见 [integration.md](integration.md)。

状态标记：**已实现**＝源码与测试可证；**观察**＝从源码读出、尚无测试或决定作依据；**待决**＝需要维护者裁决。

## 模块职责

| 模块 | 负责 | 不负责 |
|---|---|---|
| `core/detect` | 只返回 `Finding{Start, End, Kind, Confidence, …}`（[finding.go](../core/detect/finding.go)）；必须确定性、不保留或记录文本；`KeyedValue` 以键名为上下文评估已解码的整个值（[fields.go](../core/detect/fields.go)，供网关检测 JSON 叶子） | 改写文本、分配占位符 |
| `core/engine` | 选择脱敏项、合并重叠、分配占位符、生成输出并自检（[`Analyze`](../core/engine/engine.go)、[`verify`](../core/engine/engine.go)）；应用 `Options.Policy` / `Options.CompiledPolicy`（按类别关闭/仅建议、总是脱敏的词与自定义规则、从不脱敏的值，[userpolicy.go](../core/engine/userpolicy.go)）；还原与问题报告（[`Restore`](../core/engine/restore.go)）；不可逆日志清洗 `Redact`。供网关使用的可选能力：`Options.AssignID` 与 `EncodeID`/`CheckID`（[placeholder.go](../core/engine/placeholder.go)）、`Options.ForceKnown`、两阶段 `Plan`/`Render`/`Propagate`/`VerifyRendered`/`NewRenderVerifier` 与 `KnownMatcher`（[plan.go](../core/engine/plan.go)）、47 字节有界的 `StreamRestorer`/`RestoreIssued`（[stream_restore.go](../core/engine/stream_restore.go)）；不传这些选项时行为与 App 原有一致 | 持久化；engine 无全局状态，映射经 `Mappings`/`Source` 接口取得 |
| `core/policy` | 检测策略的数据、校验（`Validate`）与加密存储（`Store`，`policy.bin`）；`Compile` 生成预编译的只读快照 `Compiled`，可并发使用（[compiled.go](../core/policy/compiled.go)）；错误信息不含词或规则内容 | 应用策略（由 engine 完成）、密钥存放；网关的租户策略存放 |
| `core/vault` | 映射库唯一权威：加密、原子写、保留策略、冲突拒绝（[vault.go](../core/vault/vault.go)） | 密钥存放（由 `KeyProvider` 提供） |
| `app/app.go` | UI 可调用的方法（本地代理的方法在 `proxy.go`）；预览期占位符缓存 `pending`；“先落库再复制”的顺序；还原值只在 Go 侧保留；剪贴板定时清除 | 检测和替换逻辑 |
| `app/proxy.go` | App 内嵌的本地代理（`rmask/local` 的 `Service`）的生命周期：默认关闭；用户打开后启动，开关与端口存 `settings.json`；启动时若上次是开着的就在后台启动；退出时 `Shutdown`；规则保存（`SetPolicy` / `ResetPolicy` / `ResetVault`）后在后台合并为一次 Shutdown → New → Start；通过 `Options.OnEvent` 将无明文事件交给 `app/stats.go`；失败映射为固定错误码交给界面（`ProxyStatus().error`，自动重启失败另发 `proxy:error` 事件） | 脱敏、提交、还原与转发（来自 `local` / `llm/filter`） |
| `app/stats.go` / `app/internal/statsdb` | 本地代理的按天与历史统计持久化（纯 Go `modernc.org/sqlite`，`<dataDir>/stats.db`，WAL 模式、0600 权限）；仅保存数值计数、内置类别（自定义类别折叠为 `OTHER`）与白名单拒绝码；直接经 WAL 写入（无后台协程/缓冲丢弃），损坏或不可写时 fail-open 降级 | 明文、占位符、凭据或自定义规则名 |
| `app/keychain_darwin.go` / `devkey.go` | 正式版密钥存 Keychain（service `dev.rmask.vault`：account `vault-key-v1` 为映射库密钥，account `local-kek-v1` 为本地代理的 KEK，两条目访问控制相同、互不替代）；`rmaskdev` 构建把映射库随机密钥存在 `Rmask-dev/dev.key`，代理 KEK 存在 `Rmask-dev/local/kek.key`（`local.FileKeyProvider`） | — |
| `app/clipboard_darwin.go` | NSPasteboard 读写；还原结果带 Concealed/Transient 标记；按 `changeCount` 条件清除 | — |
| `app/frontend` | 展示与交互；通过 [api.ts](../app/frontend/src/api.ts) 调 `window.go.main.App` | 不持有任何映射或还原值的权威副本 |
| `gateway/cmd/rmask-gateway` | 加载配置；选择存储后端（默认 Redis，Ping 后执行 `ValidateRedis` 预检）；启动 HTTP 服务，默认监听 `127.0.0.1:8080`，服务器错误日志丢弃（[main.go](../gateway/cmd/rmask-gateway/main.go)） | TLS 终止（由前置反向代理负责） |
| `llm/protocol` | Anthropic Messages / OpenAI Chat / OpenAI Responses 三个 Adapter：端点与字段白名单、外层与内层 JSON 解码为逻辑值、按块的响应状态机、有界流式还原、tool 参数缓冲与双层转义、中止帧 | 存储、鉴权 |
| `llm/filter` | 请求事务：`Begin` 完成控制头白名单 → 请求体解压与上限 → 解码 → 计算作用域（含续接归属校验）→ 两阶段计划 → 准备映射 → 渲染（命中已发送文本记录的节点按记录重发，[sent.go](../llm/filter/sent.go)）→ 原子提交 → 复检，全部通过才返回 `Txn`；`Txn` 交出脱敏后的请求体与控制头，`UpstreamStatus` 在上游 2xx 后后台写记录，`RestoreBody` / `RestoreStream` 做响应还原，`Close` 释放 lease；lease 续期、上游错误净化 `ReadUpstreamError`（[filter.go](../llm/filter/filter.go)、[request.go](../llm/filter/request.go)、[plan.go](../llm/filter/plan.go)、[response.go](../llm/filter/response.go)） | 检测与替换逻辑（来自 `core`）；上游 HTTP、上游凭据、调用方鉴权 |
| `llm/identity` / `llm/authz` | 可信身份 `Principal`、标签与身份规范化、作用域 ID 计算（[identity.go](../llm/identity/identity.go)）；还原授权规则；Responses 续接归属校验（[continuation.go](../llm/authz/continuation.go)） | 信任请求体里自报的 tenant；配置文件解码 |
| `llm/keys` | 本地 KEK 解包租户根密钥和 DEK；用 HKDF 派生作用域 DEK 与各用途的 HMAC 密钥；AES-GCM 记录加密（AAD 绑定 tenant、scope、placeholder）；确定性 ID 派生 | KMS（Phase 1） |
| `llm/store` | `Store` / `SentStore` 接口与各实现共用的参数校验；显式启用的内存实现（原子提交、lease、墓碑、变更日志、已还原标记、续接归属；已发送文本记录两代、有界、带 TTL，[sent.go](../llm/store/sent.go)）；内存实现的持久化钩子：`SetMutationHook` 报出每个持久变更（`Mutation`，只含密文、盲索引、id 与时间），`Apply` 回放，`Dump` 导出当前状态，`ExportSent` / `ImportSent` 导出导入已发送文本记录（[durable.go](../llm/store/durable.go)）；钩子返回错误后，此后的 `Commit` / `CheckCommit` / `MarkRestored` / `PutResponseOwner` 一律 `ErrUnavailable`；共享契约测试 `storetest` | 明文；写文件（由外壳负责） |
| `llm/known` | 按作用域版本构建的 Known 匹配器（不可变基座 + 有界增量层，单飞加载，有内存配额，滚动哈希带密钥） | 常驻明文；权威状态 |
| `llm/audit` | 不含明文的审计事件与 JSON 写出（模型名、MIME、Kind 都按白名单规范化） | 记录请求体、原值或 hint |
| `llm/httpshell` | 各外壳共用的 HTTP 写出：错误信封 `{"error":{status,type,code,message}}`、记录是否已开始响应的 `ResponseWriter`、还原后的 SSE 帧与 JSON 正文写出（[httpshell.go](../llm/httpshell/httpshell.go)）；网关改用它后线上字节不变 | 鉴权、转发 |
| `llm/filter` 的 `CheckPolicy` | 凭据类不可降级的检查（凭据类别必须为 `mask`；放行值不得被凭据规则命中），网关配置与本地服务共用（[policy.go](../llm/filter/policy.go)） | 策略存放 |
| `gateway/internal/proxy` | 企业外壳：虚拟 Key 鉴权 → 租户查找 → 租户并发槽 → `filter.Match` 选路由 → `filter.Begin` → 带租户托管凭据转发 → 经 `Txn` 回写响应 → 写审计；网关错误信封（[handler.go](../gateway/internal/proxy/handler.go)、[forward.go](../gateway/internal/proxy/forward.go)，含已发送文本记录的上游身份 `routeIdentity`） | 脱敏、提交与还原（来自 `llm/filter`） |
| `gateway/internal/authn` | 虚拟 Key 鉴权得到 `identity.Principal` | 信任请求体里自报的 tenant |
| `gateway/internal/config` | 读取 YAML/JSON 静态配置，拒绝未知字段；`storage.backend`；租户策略编译，凭据类不可降级；还原规则的 YAML 解码（转成 `llm/authz` 配置）；上限与保留期 | — |
| `local`（包） | 本地单用户外壳：选项校验（监听地址默认 `127.0.0.1:8787`，非回环需显式 `AllowNonLoopback`）→ 数据目录加锁 → 打开或首次创建密钥材料 → 回放日志 → `filter.Begin` → 带客户端自己的凭据头转发 → 经 `Txn` 回写响应；拒绝非回环 Host（防 DNS rebinding）和带 `Origin` 的请求（防浏览器 CSRF），未知路径 404 且不转发；`Stats()` 只有计数，可选 `Options.OnEvent` 回调通知无明文 `audit.Event`（panic 自动 recover）（[service.go](../local/service.go)、[handler.go](../local/handler.go)、[keys.go](../local/keys.go)） | 脱敏、提交与还原（来自 `llm/filter`）；替客户端补凭据 |
| `local/internal/filestore` | 本地持久化存储：内存实现的语义 + 追加日志；回放、截断撕裂尾部、超阈值时整体重写（[filestore.go](../local/internal/filestore/filestore.go)）；通过 `storetest.Contract` / `SentContract` | 明文 |
| `local/cmd/rmask` | CLI：`rmask serve`（`--listen`、`--data-dir`、`--anthropic-upstream`、`--openai-upstream`、`--audit`、`--deny-restore-tool`、`--reject-unscanned-media`、`--allow-non-loopback`）与 `rmask env`；KEK 用 `FileKeyProvider`，存在数据目录的 `kek.key` | — |
| `gateway/internal/redisstore` | 作用域映射的 Redis 实现，实现 `llm/store` 的 `Store` 与 `SentStore`（[redis.go](../gateway/internal/redisstore/redis.go) + [scope.lua](../gateway/internal/redisstore/scope.lua)、[sent_redis.go](../gateway/internal/redisstore/sent_redis.go)）；`ValidateRedis` 部署预检 | 明文 |

## 权威状态

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 占位符 ↔ 原值映射 | `vault.Commit` / `Delete` / `Clear` / `SetLimit` | `vault.bin`（`RMV1` + nonce + AES-256-GCM） | 每次写入前快照，`save` 失败回滚内存（已实现，`TestFailedWriteChangesNothing`） |
| 预览期占位符 | `App.analyze` | 内存 `App.pending` | 复制成功后移除已落库项；>2000 条整体清空；`Discard`/`ResetVault`/`ClearVault` 清空 |
| 最近一次还原结果 | `App.Restore` | 内存 `App.lastRestore` | 只供 `RevealRestored` 使用；`CopyRestored` 会按当前库重新还原，不读它 |
| 库密钥 | `keychainKey.Key`（只在库文件不存在或重置时创建；条目允许任何程序读取，旧条目读取后由 `kcOpenAccess` 重写） | 登录钥匙串 | 库存在而密钥缺失 → `undecryptable`，不新建密钥（已实现，[`openVault`](../app/app.go)） |
| 设置 | `App.saveSettings` | `settings.json` | 剪贴板清除秒数、语言、本地代理开关 `proxyEnabled` 与端口 `proxyPort`（0 表示 8787；读到 1024–65535 以外的值按 0 处理）；不含任何密钥或规则 |
| 本地代理的 KEK | `keychainKEK.KEK`（只在 `create=true` 时新建：代理数据目录里既无 `keys.json` 也无映射；条目已存在则沿用） | 登录钥匙串 service `dev.rmask.vault`、account `local-kek-v1`；`rmaskdev` 为 `<dataDir>/local/kek.key` | 缺失而 `keys.json` 存在 → 不新建，代理报 `key_unavailable`；`ResetVault` 只删 `vault-key-v1`，不动它（已实现，`TestLocalKEKItem`） |
| 本地代理的数据 | `local.Service`（见下方「本地服务」） | `<dataDir>/local/`：`lock`、`keys.json`、`mappings.journal`、`sent.bin`（开发版另有 `kek.key`） | 与 App 的 `vault.bin` 互不相通：代理的映射不进入映射库，映射库的映射也不被代理使用 |
| 本地代理的运行状态与计数 | `proxyManager` | 进程内存 | 计数自 App 启动累计（跨重启相加），只有数目 |
| 本地代理的历史统计计数 | `statsdb.Store`（经 `app/stats.go` 写入） | `<dataDir>/stats.db`（SQLite WAL，0600） | 按本机自然日聚合的无明文计数；损坏或写失败时 fail-open 降级，不影响代理运行 |
| 检测策略 | `policy.Store.Save`（经 `App.SetPolicy` / `ResetPolicy`） | `policy.bin`（`RMP1` + nonce + AES-256-GCM，密钥由库密钥 HMAC 派生） | 唯一权威状态；不在 `settings.json`。校验失败或写失败时文件与内存都不变（已实现，`TestStoreSaveRefusesInvalidAndChangesNothing`、`TestStoreFailedWriteKeepsPolicy`） |

网关（`gateway/`，管线在 `llm/`）的权威状态如下。设计见 [gateway-plan.md §3.4](gateway-plan.md#34-网关的权威状态)，Phase 0 的实现差异见 [§8.2](gateway-plan.md#82-已落地的契约与-17-的设计相比有补充或改动)。

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 作用域元数据（`epoch`、`version`、`lru_version`、`expires`） | `scope.lua` 的 `commit` / `mark` | Redis 作用域权威 hash（同一 hash tag） | 只有新增、淘汰、已还原标记会递增 `version`；只复用的提交只更新 `lru_version` 和 TTL（已实现，`TestReuseCommitsAreCompact`） |
| 占位符 ↔ 原值（密文）与盲索引 | `store.Commit` | 同上，字段 `r:<id>` / `i:<index>` | 先做完全部校验，再分块 HSET；id 与盲索引双向唯一 |
| lease 与 pin | `Commit` / `RenewLease` / `ReleaseLease` | 同上，字段 `l:` / `p:` / `q:` | 被 lease 引用的映射不会被淘汰（已实现，`TestLongStreamLeaseSurvivesEviction`） |
| 墓碑 | 淘汰流程，以及作用域重建 | 同上，字段 `t:` / `x:` | 回放窗口内，同一个 id 不能绑定到另一个值 |
| 幂等摘要 | `Commit` | 同上，字段 `o:` | 只存摘要，保留 `max(lease, min(5m, 作用域 TTL))` |
| 已还原标记 `restored_at` | `MarkRestored` | 映射记录内 | 开启 `remask_restored_short_values` 时，先写标记再交付明文 |
| 续接归属 | 响应处理时调用 `PutResponseOwner` | Redis `rmask:owner:{tenant:index}:binding` | 在含 `response_id` 的首个事件发给客户端之前写入 |
| 租户配置快照（策略、还原规则、上游路由、上限） | 进程启动时的 `config.Load` | 进程内存，不可变 | 修改配置需要重启 |
| Known 匹配器 | `known.Cache` | 进程内存 | 派生状态，不是权威状态；以 Redis 中的 `version` 为准 |
| 已发送文本记录 | `filter`（`Txn.UpstreamStatus` 收到 2xx 之后）后台调用 `PutSent` | Redis `rmask:sent:{tenant:principal_container}:cur` / `:old`，每个 tenant + principal 一个容器（内存后端为进程内存） | 只存带密钥的哈希、位置和占位符 id；记录名由含会话的作用域密钥和上游身份（路由 id、目标地址、凭据变量名）派生；两代各占 `sent.max_entries`、`sent.max_bytes` 的一半，滑动 TTL `sent.ttl`。不是映射的权威来源：重放前按当前映射校验绑定，丢失或损坏只会让该节点重新脱敏（已实现，`TestSentMemoRebindingFallsBack`、`TestSentMemoFaultsMaskAsNew`） |

### 本地服务（local）

单用户：tenant 与 principal 固定为 `local`，作用域仍按会话信号收窄（与网关相同）。CLI 的数据目录默认 `os.UserConfigDir()/rmask-local`；App 内嵌时为 `<App dataDir>/local/`（正式版 `Rmask/local/`，开发版 `Rmask-dev/local/`）。两者是不同目录，各自加锁；目录 0700，文件 0600。

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 单实例锁 | `local.New`（`flock`，非阻塞） | `lock` | 已被持有时 `ErrLocked`，不读写其他文件（已实现，`TestSecondInstanceIsRefused`） |
| KEK | `FileKeyProvider`（仅首次运行，且只在没有密钥材料和映射时创建；不覆盖） | `kek.key`（32 字节原始密钥） | CLI 与 App 开发版把 KEK 放在数据目录；App 正式版用钥匙串条目 `local-kek-v1`（见上方 App 的权威状态）。`KEK(create)` 只在首次运行时 `create=true` |
| 密钥材料 | `local.New` 首次运行时 `createKeys` | `keys.json`（`rmask-local-keys-v1`：KEK 包装的 HMAC 根与 DEK v1，结构与网关租户密钥相同） | 存在但打不开（格式错、KEK 错或缺失）→ `ErrKeyMaterial`；缺失而 `mappings.journal` 或 `sent.bin` 存在 → `ErrKeyMissing`。两种情况都不改动任何文件（已实现，`TestUnopenableKeysRefuseAndLeaveFiles`） |
| 映射、墓碑、已还原标记、续接归属、作用域元数据 | `filestore`（`MemoryStore` 的变更钩子） | `mappings.journal`：`RMASKJ1\n` + 记录（4 字节长度 + 4 字节 CRC-32C + 一条 `store.Mutation` 的 JSON） | 新增或淘汰映射的提交先 fsync 再返回（先提交后转发）；其余变更立即写入、随下次 fsync 落盘。lease、幂等记录、变更日志不持久化。超过阈值（默认 32 MiB，之后至少为重写后大小的两倍）时按当前状态重写：临时文件 → fsync → rename → fsync 目录 |
| 已发送文本记录 | `filestore` 周期性（30 秒，有变化才写）和关闭时 | `sent.bin`：`RMASKS1\n` + nonce + AES-256-GCM（密钥由租户根经 `PurposeKey` 派生） | 不是权威状态：读不出就忽略并在下次保存时覆盖 |
| 计数 | `Service` | 进程内存 | `Stats()`：请求数、成功转发数、按错误码的拒绝数、按 Kind 的脱敏数、还原数、未找到数 |

失败语义（本地服务）：

| 环节 | 失败时 | 是否发往上游 |
|---|---|---|
| 监听地址非回环且未显式允许；上游 URL 非 https（回环除外）或带凭据、query | `New` 返回错误，数据目录不被创建或改动 | — |
| 数据目录已被另一实例锁住；密钥材料打不开或缺失；日志中间损坏或某条记录无法应用 | `New` 返回固定错误，文件保持原样（fail closed） | — |
| 日志尾部撕裂（最后一条不完整或校验不符，且其后只有 0 字节） | 截断到最后一条完好记录后启动，写一条告警 | — |
| Host 不是 `localhost` / 回环 IP（允许非回环时可为任意 IP 字面量）；请求带 `Origin` | 403 `forbidden` | 否 |
| 路径不是三种协议端点；Anthropic 端点上除 `beta=true` 以外的 query | 404 / 400 | 否 |
| 过滤器拒绝（未知字段、策略、超限、存储不可用等） | 同网关（见 gateway-plan §5.11） | 否 |
| 写日志失败（含 fsync） | 本次提交 503；此后新的提交、`CheckCommit`、已还原标记、续接归属一律失败，直到重启后按磁盘内容回放；进行中的响应仍可读映射还原 | 否 |
| 客户端没有带凭据头 | 照常转发，不补凭据，由上游返回 401 | 是 |

失败语义（App 内嵌的本地代理，[proxy.go](../app/proxy.go)）：任何失败都不让 App 崩溃，代理保持关闭，状态里给出固定错误码，文件保持原样。

| 情况 | 错误码 | 是否改动文件 |
|---|---|---|
| 检测规则不可用（映射库未打开或 `policy.bin` 读不出） | `policy_unavailable`：不以默认规则代替（与 App 脱敏同样 fail closed） | 否，不创建 `local/` |
| 端口被占用 / 其他监听错误 | `port_in_use` / `listen_failed`：先试探端口，再打开数据目录 | 否（试探之后被抢占时，首次运行可能已建好 `keys.json`） |
| 数据目录被另一实例锁住 | `locked` | 否 |
| KEK 读不出（钥匙串拒绝或出错） / `keys.json` 用该 KEK 打不开 / `keys.json` 缺失而映射存在 / 日志损坏 | `key_unavailable` / `key_material` / `key_missing` / `store_unreadable` | 否（`lock` 文件可能被创建）（已实现，`TestProxyKeyFailuresLeaveFilesAlone`） |
| 规则削弱凭据脱敏（如某个“从不脱敏”的值会被凭据规则命中） | `policy_rejected`：正在运行的代理停下，不保留旧规则继续跑 | 否 |
| 关闭时日志未正常关闭 | `stop_failed` | — |

## 代表性调用路径

### 1. 脱敏并复制（风险：泄漏原值、映射丢失）— 已实现

触发：WorkbenchView 复制（⌘↵）→ `api.CopyMasked(text, ignore, include)` → [`App.CopyMasked`](../app/app.go)。

1. `App.analyze` 用 vault + `pending` 组成的 `mappings` 调 `engine.Analyze`；已知值（`vault.Known()`）以原占位符复用。
2. `engine.Analyze`：任一 Detector 报错 → 整体返回错误；生成输出后 `verify` 要求“输出不含可重复的已脱敏值”且 `Restore(输出) == Restore(输入)`，否则 `ErrUnsafe`。
3. `vault.Commit(add, reuse)`：同一批次的映射不会被本批淘汰；值已有其他占位符或占位符被占用 → 拒绝并回滚。失败时 App 返回 “couldn't save the mappings, so nothing was copied”，**不写剪贴板**。
4. 落库成功后才 `clipboardSet(output, false)`。

失败归属：检测/自检失败由 engine 拒绝；持久化失败由 vault 回滚、App 拒绝复制。**观察**：若落库成功而剪贴板写入失败，映射已保存但未复制，用户可重试；目前无测试覆盖这一分支。

证据：`TestDetectorFailureFailsClosed`、`TestSafetyCheckRefusesInconsistentMappings`、`TestPreviewThenCommitKeepsPlaceholders`（app）、`TestRetentionSparesLatestBatch`、`TestConflictsRefused`、`TestFailedWriteChangesNothing`、`TestCorpus`、`FuzzRoundTrip`。

### 2. 还原、显示与复制（风险：真实凭据外泄到界面或剪贴板历史）— 已实现

触发：WorkbenchView 输入 → `api.Restore` → [`App.Restore`](../app/app.go)。

1. `engine.Restore(text, vault)` 只替换精确占位符（容忍大小写、粘连）；`not-found` / `kind-changed` / `damaged` 保持原样并报告，不猜测。
2. App 把 `restored` 段的文本清空后再交给前端；真实值只在 `RevealRestored`（用户点眼睛）时返回。
3. `CopyRestored` 重新还原并以 Concealed 标记写剪贴板；有还原值且设置 >0 秒时启动定时器，`changeCount` 未变才清除；`shutdown` 时同样清除。

证据：`TestRestoreKeepsAgentEdits`、`TestRestoreReportsWithoutGuessing`、`TestRestoreSegmentsCoverText` 等（[restore_test.go](../core/engine/restore_test.go)）。剪贴板标记、定时清除与 Keychain 行为**没有自动化测试**，只有 README.zh-CN.md「已验证」中的一次手工打包验证记录。

### 3. 打开、重试与重置映射库（风险：覆盖或孤立已有映射）— 已实现

[`App.openVault`](../app/app.go)：`vault.bin` 不存在才允许创建密钥。解密失败或密钥缺失 → `errorKind = "undecryptable"`，前端只提供“重试 / 新建”；Keychain 其他错误 → `"keychain"`。`ResetVault` 先 `vault.MoveAside`（改名为 `vault.bin.unreadable-<时间>`，不删除），再删 Keychain 条目并以新密钥打开。

证据：`TestWrongKeyLeavesFileAlone`、`TestRestartRestores`、`TestFileHoldsNoPlaintext`。`ResetVault` 与 Keychain 交互无自动化测试。

### 4. 检测策略的读取与失败（风险：词表丢失导致泄露、词表明文落盘）— 已实现

[`App.openVault`](../app/app.go) 在映射库打开成功后用同一把密钥（`onceKey`，只读一次钥匙串）调 `policy.Open`。文件不存在 → 默认策略；存在但解密/解析/校验失败 → `policyOK=false`，`Status.policyError` 为固定英文文本，`Analyze` / `CopyMasked` / `Preview` 返回 `"detection rules could not be read"`，**不降级为默认策略脱敏**，也不覆盖文件。`ResetPolicy` 把坏文件改名保留后以默认策略重新开始；`ResetVault`（换新密钥）同时改名旧 `policy.bin`。`Preview` 用同一份策略与 vault 已知值分析，但不写 `pending`、不写 vault。

证据：`TestUnreadablePolicyFailsClosed`、`TestPreviewHasNoSideEffects`、`TestSettingsFileHoldsNoRules`（app）；`TestCorruptFileFailsClosedAndIsLeftAlone`、`TestWrongKeyFailsAndLeavesFile`（policy）；`ResetVault` 与钥匙串交互无自动化测试。

### 5. 网关：出站脱敏并转发（风险：明文出站、映射未确认就转发）— 已实现

触发：客户端 `POST /v1/messages`、`/v1/chat/completions` 或 `/v1/responses` → [`Handler.ServeHTTP`](../gateway/internal/proxy/handler.go) → [`filter.Begin`](../llm/filter/request.go)。

1. 虚拟 Key 鉴权；控制头白名单校验；请求体解压并检查体积上限；用 Adapter 解码，遇到未知字段或块返回 400；按 D3 策略处理不可扫描媒体。
2. 计算作用域（`tenant + principal [+ session]`）；如果有 `previous_response_id`，按续接归属校验后继承原作用域。
3. `mask`：读取已发送文本记录（读失败当作没有记录）→ 读取作用域元数据 → 加载 Known 匹配器 → 对每个节点调用 `engine.Plan` → 用一次构建的多模式匹配器做跨节点传播（受 1 GiB 扫描预算约束）→ 按盲索引批量读取已有映射和记录引用的 id，对新值派生确定性 ID → 渲染（绑定和输出摘要都成立的节点按记录重发，其余节点按计划渲染）→ `store.Commit`（比对摘要确认结果；结果未知时调用 `CheckCommit`）→ 重新解码请求体并复检（只对重发节点放宽残留检查，残留值使用同一多模式匹配器）。用到记录 id 的提交失败时，重试不再使用记录。上游返回 2xx 之后，后台写记录（失败忽略）。
4. 只有提交已确认、复检也通过，才带着租户托管的上游凭据转发。

失败归属：步骤 1–3 中任一步失败，都直接返回 4xx 或 5xx，不请求上游；已发送文本记录的读写失败除外，它们只让相关节点按正常流程脱敏。证据：`TestFailClosedMediaAndUpstreamErrors`、`TestRoundTripThreeProtocols`、`TestReplicasShareOneRedisScope`、`TestLongSessionReusesManyMappings`、`TestSentMemoFaultsMaskAsNew`。

### 6. 网关：流式与收尾副本的块级还原（风险：拒绝还原的工具被还原、残缺参数被当作正常结束）— 已实现

触发：上游返回 SSE 或 JSON 响应 → [`Handler.forward`](../gateway/internal/proxy/forward.go) → [`Txn.RestoreStream` / `RestoreBody`](../llm/filter/response.go) → `protocol` 的 `ResponseRestorer`。

1. 每个块只做一次授权决定，之后不可变：正文按请求阶段的决定；工具按工具名决定，名称缺失时一律视为 `masked`。授权确定之前不查表、不解密。
2. 正文用 `engine.StreamRestorer` 按 47 字节有界语法逐段还原；tool 参数完整缓冲后，在内层 JSON 的字符串节点上还原并重新编码。
3. 收尾副本（`output_text.done`、`content_part.done`、`function_call_arguments.done`、`output_item.done`、`response.completed` / `failed` / `incomplete`）沿用对应块的结果。
4. 中止时发送协议自己的错误帧，不发正常结束标记，并丢弃未完成的缓冲。

证据：`TestToolsBufferAndBindOnce`、`TestResponsesDoneCopies`、`TestResponsesFailedAndIncompleteCopiesKeepToolAuthorization`、`TestAbortAfterBufferedToolArguments`、`FuzzStreamRestore`。

### 7. 网关：Responses 续接归属校验（风险：同租户内借共享凭据读取他人历史）— 已实现

1. 响应中出现的 `response_id` 必须先通过 `PutResponseOwner` 登记归属，才能转发给客户端；登记失败则中止。
2. 请求带 `previous_response_id` 时，调用 `authz.ResolveContinuation` 校验 principal、上游路由和收窄后的作用域，不通过返回 403，上游 0 次调用。
3. `conversation`、`item_reference`、`prompt`、`background: true`，以及缺少 `encrypted_content` 的 `reasoning` 条目，一律返回 400。

证据：`TestContinuationIsolationAndOwnerFailure`、`TestResolveContinuationOwnership`、`TestRequestRejectsUnknownAndInvalidUnicode`。

### 8. App 内嵌本地代理的启停与换规则（风险：以错误规则或默认规则转发、数据目录被覆盖）— 已实现

1. `StartProxy` / 启动时的 `resumeProxy`：在 `App.mu` 下读出当前规则并 `policy.Compile`；规则不可用就报 `policy_unavailable`，不启动。试探端口后 `local.New`（加锁 → 打开或首次创建密钥材料 → 回放日志）→ `Start`。成功后才把 `proxyEnabled=true` 写入设置；启动时失败不改设置，下次启动再试。
2. `SetPolicy` / `ResetPolicy` / `ResetVault` 保存成功后置位重启标记并在后台执行；多次保存合并为一次 Shutdown（最多等进行中的请求 10 秒）→ New → Start，读取的是执行时的最新规则。失败则代理保持关闭，状态带错误码，并发 `proxy:error` 事件。
3. `SetProxyPort` 写设置；代理在运行时按新端口重启。`StopProxy` 关闭并写 `proxyEnabled=false`；退出 App 时 `shutdown` 先停代理（不改开关），再清剪贴板。
4. 锁顺序：`proxyManager.op` → `App.mu` → `proxyManager.mu`；持有 `App.mu` 时从不等待 `op`。`ProxyStatus` 只取 `App.mu` 与 `proxyManager.mu`，不会被慢启动阻塞。

证据：`TestProxyMasksRestoresAndStops`（经 httptest 上游的脱敏、还原、凭据透传、停止后端口关闭）、`TestProxyRestartsWhenRulesChange`、`TestProxyPortInUse`、`TestProxyKeyFailuresLeaveFilesAlone`、`TestProxyNeedsReadableRules`、`TestProxyChoiceSurvivesRestart`。正式版钥匙串条目只在临时钥匙串里测过（`TestLocalKEKItem`），真实登录钥匙串与打包版没有手工验证。

## 跨边界同步点

这些地方有两份需要人工保持一致的定义，没有机器检查：

| 契约 | 权威定义 | 副本 | 不同步的后果 |
|---|---|---|---|
| Go 绑定方法签名与 JSON 结构 | [app.go](../app/app.go)、[proxy.go](../app/proxy.go) 的导出方法与 struct tag、`engine`/`vault` 类型的 json tag | [api.ts](../app/frontend/src/api.ts) 手写类型（前端不导入 `wailsjs/`，该目录为 Wails 生成物，勿手改） | 运行时字段缺失，`tsc` 发现不了 |
| 占位符语法 | [placeholder.go](../core/engine/placeholder.go) `tokenRe` | [App.tsx](../app/frontend/src/App.tsx) 中粘贴时自动切到还原的正则 | 新格式粘贴后不自动进入还原 |
| Go 错误信息文本 | 各处 `errors.New` / `fmt.Errorf` 的英文原文 | [i18n.tsx](../app/frontend/src/i18n.tsx) `zhErrors` / `zhErrorPatterns`（按原文精确匹配） | 中文界面回退显示英文 |
| 本地代理错误码 | [proxy.go](../app/proxy.go) 的 `proxyErr…` 常量 | [api.ts](../app/frontend/src/api.ts) `ProxyError` 与 i18n.tsx 的 `proxy.errors`（中英文） | 界面显示原始错误码 |
| Kind 长度上限与流式有界语法 | [placeholder.go](../core/engine/placeholder.go) `ValidKind`（≤32） | [stream_restore.go](../core/engine/stream_restore.go) `MaxIssuedPlaceholderLen`（6+32+1+8 = 47 字节），以及 `issuedEnd` 的扫描上界 | 改了 Kind 上限而流式语法没跟上，跨分片的占位符就不会被还原，或者缓冲长度失去上界 |
| Adapter 字段白名单 | `llm/protocol` 各 Adapter（[anthropic.go](../llm/protocol/anthropic.go)、[openai_chat.go](../llm/protocol/openai_chat.go)、[openai_responses.go](../llm/protocol/openai_responses.go)、[controls.go](../llm/protocol/controls.go)） | 上游厂商的 API 版本（以及经白名单透传的 `anthropic-version` / `anthropic-beta` / `OpenAI-Beta`） | 新字段或新块类型会被当作未知字段，请求返回 400；新的事件类型会以脱敏态透传，不会被还原 |

## 未覆盖或证据不足的边界

- 前端组件（WorkbenchView 的高亮、点击保留/脱敏、⌘M）没有测试；只能通过 `make dev` 手工验证。
- 检测规则细节（[rules.go](../core/detect/rules.go)、[fields.go](../core/detect/fields.go)、[cjk.go](../core/detect/cjk.go)、[heuristic.go](../core/detect/heuristic.go)）本次只确认了与 engine 的接口和语料测试的存在，未逐条核对。
- 没有 CI；所有“通过”结论都来自本地运行。
- 网关的真实 SDK 回放（`TestSDKReplay` 默认跳过）、extended thinking 的逐模型验证、Redis 主从切换故障注入、8192 复用上限压测都还没有实测，见 [gateway-plan.md §8.4](gateway-plan.md#84-71-门禁的当前状态)。
- 本地服务与 App 本地代理只用 httptest / 本机 mock 上游测过；真实 Claude Code、Codex、SDK 经代理的运行，以及打包版 App 在代理关闭时没有网络 socket，都还没有验证（见 README.zh-CN.md「已验证」）。
