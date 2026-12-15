# 架构归属

本页回答：一个行为由谁负责、谁写权威状态、跨边界传什么、失败时谁兜底。产品层面的行为承诺与技术选型原因见 [README.zh-CN.md](../README.zh-CN.md)（「架构」「脱敏引擎行为」「本地映射存储」「安全边界」），这里不重复。

状态标记：**已实现**＝源码与测试可证；**观察**＝从源码读出、尚无测试或决定作依据；**待决**＝需要维护者裁决。

## 模块职责

| 模块 | 负责 | 不负责 |
|---|---|---|
| `core/detect` | 只返回 `Finding{Start, End, Kind, Confidence, …}`（[finding.go](../core/detect/finding.go)）；必须确定性、不保留或记录文本；`KeyedValue` 以键名为上下文评估已解码的整个值（[fields.go](../core/detect/fields.go)，供网关检测 JSON 叶子） | 改写文本、分配占位符 |
| `core/engine` | 选择脱敏项、合并重叠、分配占位符、生成输出并自检（[`Analyze`](../core/engine/engine.go)、[`verify`](../core/engine/engine.go)）；应用 `Options.Policy` / `Options.CompiledPolicy`（按类别关闭/仅建议、总是脱敏的词与自定义规则、从不脱敏的值，[userpolicy.go](../core/engine/userpolicy.go)）；还原与问题报告（[`Restore`](../core/engine/restore.go)）；不可逆日志清洗 `Redact`。供网关使用的可选能力：`Options.AssignID` 与 `EncodeID`/`CheckID`（[placeholder.go](../core/engine/placeholder.go)）、`Options.ForceKnown`、两阶段 `Plan`/`Render`/`VerifyRendered` 与 `KnownMatcher`（[plan.go](../core/engine/plan.go)）、47 字节有界的 `StreamRestorer`/`RestoreIssued`（[stream_restore.go](../core/engine/stream_restore.go)）；不传这些选项时行为与 App 原有一致 | 持久化；engine 无全局状态，映射经 `Mappings`/`Source` 接口取得 |
| `core/policy` | 检测策略的数据、校验（`Validate`）与加密存储（`Store`，`policy.bin`）；`Compile` 生成预编译的只读快照 `Compiled`，可并发使用（[compiled.go](../core/policy/compiled.go)）；错误信息不含词或规则内容 | 应用策略（由 engine 完成）、密钥存放；网关的租户策略存放 |
| `core/vault` | 映射库唯一权威：加密、原子写、保留策略、冲突拒绝（[vault.go](../core/vault/vault.go)） | 密钥存放（由 `KeyProvider` 提供） |
| `app/app.go` | UI 可调用的全部方法；预览期占位符缓存 `pending`；“先落库再复制”的顺序；还原值只在 Go 侧保留；剪贴板定时清除 | 检测和替换逻辑 |
| `app/keychain_darwin.go` / `devkey.go` | 正式版密钥存 Keychain（service `dev.rmask.vault`，account `vault-key-v1`）；`rmaskdev` 构建把随机密钥存在 `Rmask-dev/dev.key` | — |
| `app/clipboard_darwin.go` | NSPasteboard 读写；还原结果带 Concealed/Transient 标记；按 `changeCount` 条件清除 | — |
| `app/frontend` | 展示与交互；通过 [api.ts](../app/frontend/src/api.ts) 调 `window.go.main.App` | 不持有任何映射或还原值的权威副本 |
| `gateway/cmd/rmask-gateway` | 加载配置；选择存储后端（默认 Redis，Ping 后执行 `ValidateRedis` 预检）；启动 HTTP 服务，默认监听 `127.0.0.1:8080`，服务器错误日志丢弃（[main.go](../gateway/cmd/rmask-gateway/main.go)） | TLS 终止（由前置反向代理负责） |
| `gateway/internal/protocol` | Anthropic Messages / OpenAI Chat / OpenAI Responses 三个 Adapter：端点与字段白名单、外层与内层 JSON 解码为逻辑值、按块的响应状态机、有界流式还原、tool 参数缓冲与双层转义、中止帧 | 存储、鉴权 |
| `gateway/internal/proxy` | 请求编排：鉴权 → 解码 → 两阶段计划 → 准备映射 → 渲染（命中已发送文本记录的节点按记录重发，[sent.go](../gateway/internal/proxy/sent.go)）→ 原子提交 → 复检 → 转发 → 上游 2xx 后后台写记录；响应还原、lease 续期与释放、上游错误包装、控制头白名单（[handler.go](../gateway/internal/proxy/handler.go)、[plan.go](../gateway/internal/proxy/plan.go)、[response.go](../gateway/internal/proxy/response.go)） | 检测与替换逻辑（来自 `core`） |
| `gateway/internal/authn` / `authz` | 虚拟 Key 鉴权得到 `Principal`，计算作用域 ID；还原授权规则；Responses 续接归属校验（[continuation.go](../gateway/internal/authz/continuation.go)） | 信任请求体里自报的 tenant |
| `gateway/internal/config` | 读取 YAML/JSON 静态配置，拒绝未知字段；`storage.backend`；租户策略编译，凭据类不可降级；上限与保留期 | — |
| `gateway/internal/keys` | 本地 KEK 解包租户根密钥和 DEK；用 HKDF 派生作用域 DEK 与各用途的 HMAC 密钥；AES-GCM 记录加密（AAD 绑定 tenant、scope、placeholder）；确定性 ID 派生 | KMS（Phase 1） |
| `gateway/internal/store` | 作用域映射的唯一权威：Redis 实现（[redis.go](../gateway/internal/store/redis.go) + [scope.lua](../gateway/internal/store/scope.lua)）和显式启用的内存实现；原子提交、lease、墓碑、变更日志、已还原标记、续接归属、`ValidateRedis`；已发送文本记录 `SentStore`（[sent.go](../gateway/internal/store/sent.go)，两代、有界、带 TTL） | 明文 |
| `gateway/internal/known` | 按作用域版本构建的 Known 匹配器（不可变基座 + 有界增量层，单飞加载，有内存配额，滚动哈希带密钥） | 常驻明文；权威状态 |
| `gateway/internal/audit` | 不含明文的审计 JSON（模型名、MIME、Kind 都按白名单规范化） | 记录请求体、原值或 hint |

## 权威状态

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 占位符 ↔ 原值映射 | `vault.Commit` / `Delete` / `Clear` / `SetLimit` | `vault.bin`（`RMV1` + nonce + AES-256-GCM） | 每次写入前快照，`save` 失败回滚内存（已实现，`TestFailedWriteChangesNothing`） |
| 预览期占位符 | `App.analyze` | 内存 `App.pending` | 复制成功后移除已落库项；>2000 条整体清空；`Discard`/`ResetVault`/`ClearVault` 清空 |
| 最近一次还原结果 | `App.Restore` | 内存 `App.lastRestore` | 只供 `RevealRestored` 使用；`CopyRestored` 会按当前库重新还原，不读它 |
| 库密钥 | `keychainKey.Key`（只在库文件不存在或重置时创建；条目允许任何程序读取，旧条目读取后由 `kcOpenAccess` 重写） | 登录钥匙串 | 库存在而密钥缺失 → `undecryptable`，不新建密钥（已实现，[`openVault`](../app/app.go)） |
| 设置 | `App.saveSettings` | `settings.json` | 只有剪贴板清除秒数与语言 |
| 检测策略 | `policy.Store.Save`（经 `App.SetPolicy` / `ResetPolicy`） | `policy.bin`（`RMP1` + nonce + AES-256-GCM，密钥由库密钥 HMAC 派生） | 唯一权威状态；不在 `settings.json`。校验失败或写失败时文件与内存都不变（已实现，`TestStoreSaveRefusesInvalidAndChangesNothing`、`TestStoreFailedWriteKeepsPolicy`） |

网关（`gateway/`）的权威状态如下。设计见 [gateway-plan.md §3.4](gateway-plan.md#34-网关的权威状态)，Phase 0 的实现差异见 [§8.2](gateway-plan.md#82-已落地的契约与-17-的设计相比有补充或改动)。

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
| 已发送文本记录 | `proxy` 在上游 2xx 应答之后后台调用 `PutSent` | Redis `rmask:sent:{tenant:principal_container}:cur` / `:old`，每个 tenant + principal 一个容器（内存后端为进程内存） | 只存带密钥的哈希、位置和占位符 id；记录名由含会话的作用域密钥和上游身份（路由 id、目标地址、凭据变量名）派生；两代各占 `sent.max_entries`、`sent.max_bytes` 的一半，滑动 TTL `sent.ttl`。不是映射的权威来源：重放前按当前映射校验绑定，丢失或损坏只会让该节点重新脱敏（已实现，`TestSentMemoRebindingFallsBack`、`TestSentMemoFaultsMaskAsNew`） |

## 代表性调用路径

### 1. 脱敏并复制（风险：泄漏原值、映射丢失）— 已实现

触发：MaskView 复制（⌘↵）→ `api.CopyMasked(text, ignore, include)` → [`App.CopyMasked`](../app/app.go)。

1. `App.analyze` 用 vault + `pending` 组成的 `mappings` 调 `engine.Analyze`；已知值（`vault.Known()`）以原占位符复用。
2. `engine.Analyze`：任一 Detector 报错 → 整体返回错误；生成输出后 `verify` 要求“输出不含可重复的已脱敏值”且 `Restore(输出) == Restore(输入)`，否则 `ErrUnsafe`。
3. `vault.Commit(add, reuse)`：同一批次的映射不会被本批淘汰；值已有其他占位符或占位符被占用 → 拒绝并回滚。失败时 App 返回 “couldn't save the mappings, so nothing was copied”，**不写剪贴板**。
4. 落库成功后才 `clipboardSet(output, false)`。

失败归属：检测/自检失败由 engine 拒绝；持久化失败由 vault 回滚、App 拒绝复制。**观察**：若落库成功而剪贴板写入失败，映射已保存但未复制，用户可重试；目前无测试覆盖这一分支。

证据：`TestDetectorFailureFailsClosed`、`TestSafetyCheckRefusesInconsistentMappings`、`TestPreviewThenCommitKeepsPlaceholders`（app）、`TestRetentionSparesLatestBatch`、`TestConflictsRefused`、`TestFailedWriteChangesNothing`、`TestCorpus`、`FuzzRoundTrip`。

### 2. 还原、显示与复制（风险：真实凭据外泄到界面或剪贴板历史）— 已实现

触发：RestoreView 输入 → `api.Restore` → [`App.Restore`](../app/app.go)。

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

触发：客户端 `POST /v1/messages`、`/v1/chat/completions` 或 `/v1/responses` → [`Handler.ServeHTTP`](../gateway/internal/proxy/handler.go)。

1. 虚拟 Key 鉴权；控制头白名单校验；请求体解压并检查体积上限；用 Adapter 解码，遇到未知字段或块返回 400；按 D3 策略处理不可扫描媒体。
2. 计算作用域（`tenant + principal [+ session]`）；如果有 `previous_response_id`，按续接归属校验后继承原作用域。
3. `mask`：读取已发送文本记录（读失败当作没有记录）→ 读取作用域元数据 → 加载 Known 匹配器 → 对每个节点调用 `engine.Plan` → 跨节点传播（受 1 GiB 扫描预算约束）→ 按盲索引批量读取已有映射和记录引用的 id，对新值派生确定性 ID → 渲染（绑定和输出摘要都成立的节点按记录重发，其余节点按计划渲染）→ `store.Commit`（比对摘要确认结果；结果未知时调用 `CheckCommit`）→ 重新解码请求体并复检（只对重发节点放宽残留检查）。用到记录 id 的提交失败时，重试不再使用记录。上游返回 2xx 之后，后台写记录（失败忽略）。
4. 只有提交已确认、复检也通过，才带着租户托管的上游凭据转发。

失败归属：步骤 1–3 中任一步失败，都直接返回 4xx 或 5xx，不请求上游；已发送文本记录的读写失败除外，它们只让相关节点按正常流程脱敏。证据：`TestFailClosedMediaAndUpstreamErrors`、`TestRoundTripThreeProtocols`、`TestReplicasShareOneRedisScope`、`TestLongSessionReusesManyMappings`、`TestSentMemoFaultsMaskAsNew`。

### 6. 网关：流式与收尾副本的块级还原（风险：拒绝还原的工具被还原、残缺参数被当作正常结束）— 已实现

触发：上游返回 SSE 或 JSON 响应 → [`Handler.forward`](../gateway/internal/proxy/response.go) → `protocol` 的 `ResponseRestorer`。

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

## 跨边界同步点

这些地方有两份需要人工保持一致的定义，没有机器检查：

| 契约 | 权威定义 | 副本 | 不同步的后果 |
|---|---|---|---|
| Go 绑定方法签名与 JSON 结构 | [app.go](../app/app.go) 的导出方法与 struct tag、`engine`/`vault` 类型的 json tag | [api.ts](../app/frontend/src/api.ts) 手写类型（前端不导入 `wailsjs/`，该目录为 Wails 生成物，勿手改） | 运行时字段缺失，`tsc` 发现不了 |
| 占位符语法 | [placeholder.go](../core/engine/placeholder.go) `tokenRe` | [App.tsx](../app/frontend/src/App.tsx) 中粘贴时自动切到还原的正则 | 新格式粘贴后不自动进入还原 |
| Go 错误信息文本 | 各处 `errors.New` / `fmt.Errorf` 的英文原文 | [i18n.tsx](../app/frontend/src/i18n.tsx) `zhErrors` / `zhErrorPatterns`（按原文精确匹配） | 中文界面回退显示英文 |
| Kind 长度上限与流式有界语法 | [placeholder.go](../core/engine/placeholder.go) `ValidKind`（≤32） | [stream_restore.go](../core/engine/stream_restore.go) `MaxIssuedPlaceholderLen`（6+32+1+8 = 47 字节），以及 `issuedEnd` 的扫描上界 | 改了 Kind 上限而流式语法没跟上，跨分片的占位符就不会被还原，或者缓冲长度失去上界 |
| Adapter 字段白名单 | `gateway/internal/protocol` 各 Adapter（[anthropic.go](../gateway/internal/protocol/anthropic.go)、[openai_chat.go](../gateway/internal/protocol/openai_chat.go)、[openai_responses.go](../gateway/internal/protocol/openai_responses.go)、[controls.go](../gateway/internal/protocol/controls.go)） | 上游厂商的 API 版本（以及经白名单透传的 `anthropic-version` / `anthropic-beta` / `OpenAI-Beta`） | 新字段或新块类型会被当作未知字段，请求返回 400；新的事件类型会以脱敏态透传，不会被还原 |

## 未覆盖或证据不足的边界

- 前端组件（MaskView/RestoreView 的高亮、点击保留/脱敏、⌘M）没有测试；只能通过 `make dev` 手工验证。
- 检测规则细节（[rules.go](../core/detect/rules.go)、[fields.go](../core/detect/fields.go)、[cjk.go](../core/detect/cjk.go)、[heuristic.go](../core/detect/heuristic.go)）本次只确认了与 engine 的接口和语料测试的存在，未逐条核对。
- 没有 CI；所有“通过”结论都来自本地运行。
- 网关的真实 SDK 回放（`TestSDKReplay` 默认跳过）、extended thinking 的逐模型验证、Redis 主从切换故障注入、8192 复用上限压测都还没有实测，见 [gateway-plan.md §8.4](gateway-plan.md#84-71-门禁的当前状态)。
