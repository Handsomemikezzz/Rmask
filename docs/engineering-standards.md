# 工程规范

强度：**MUST** 为已承诺的底线，例外需维护者决定；**SHOULD** 为默认选择，偏离时在变更说明里写原因；**FREE** 由实现者决定。每条规则写明保护的结果和能区分对错的证据。依据主要是 [README.zh-CN.md](../README.zh-CN.md)（英文版 [README.md](../README.md) 为其翻译）的公开承诺和源码注释中的设计决定；归属与调用路径见 [architecture.md](architecture.md)。

## 安全不变量

始终适用。任何改动都不得削弱以下结果。

| 强度 | 规则 | 证据 |
|---|---|---|
| MUST | 原文、敏感值、还原结果、密钥不写日志、错误信息或 `settings.json`；错误信息只描述发生了什么。Wails 日志级别保持 `ERROR`（[main.go](../app/main.go)）。 | 代码审查；`TestFileHoldsNoPlaintext` 覆盖库文件 |
| MUST | 脱敏 fail closed：Detector 报错、自检失败、落库失败时，没有输出也不复制。不得加“检测失败时按原文输出”之类的降级路径。 | `TestDetectorFailureFailsClosed`、`TestSafetyCheckRefusesInconsistentMappings`、`App.CopyMasked` 的顺序 |
| MUST | 映射先落库成功，再写剪贴板；预览阶段的占位符只存内存。 | [`App.CopyMasked`](../app/app.go)、`TestPreviewThenCommitKeepsPlaceholders` |
| MUST | 还原值留在 Go 侧，只在用户显示或复制时交给界面；复制还原结果时带 Concealed 标记并按设置清除。 | [`App.Restore`](../app/app.go)、[clipboard_darwin.go](../app/clipboard_darwin.go)；无自动化测试，需手工验证 |
| MUST | App 的网络活动只有本地代理：用户打开后，在 `127.0.0.1:<端口>` 上的回环监听，以及把脱敏后的请求转发到配置的上游（默认 `https://api.anthropic.com`、`https://api.openai.com`）。代理关闭时 App 不监听端口、不发起任何网络请求；界面不加载远程资源，构建产物保留 [vite.config.ts](../app/frontend/vite.config.ts) 注入的 CSP；新增依赖不得引入遥测或远程调用。代理默认关闭，只能由用户在界面上打开。 | 构建产物 `index.html` 中的 CSP；`TestProxyMasksRestoresAndStops`（停止后端口关闭）；代理关闭时的 socket 检查需用打包版手工复核（README.zh-CN.md「已验证」中的记录早于本地代理） |
| MUST | 本地代理与 App 脱敏一样 fail closed：检测规则读不出时不启动（不以默认规则代替）；规则改变后正在运行的代理必须换用新规则，新规则被拒绝时停下，不得继续用旧规则转发；任何启动失败都不改动代理的数据文件，也不新建 KEK 去替代缺失的 KEK。 | `TestProxyNeedsReadableRules`、`TestProxyRestartsWhenRulesChange`、`TestProxyKeyFailuresLeaveFilesAlone`、`TestLocalKEKItem` |
| MUST | 库文件存在而无法解密时不覆盖、不新建密钥；“新建”只把旧文件改名保留。 | `TestWrongKeyLeavesFileAlone`、[`App.openVault`](../app/app.go) |
| MUST | 开发与测试不触碰正式数据：用 `make dev`（`Rmask-dev` 目录 + `dev.key` 文件密钥）或 `t.TempDir()` + `vault.StaticKey`。 | [devkey.go](../app/devkey.go)、[app_test.go](../app/app_test.go) |
| MUST | `core` 只用 Go 标准库，不依赖 `app/`、`gateway/`、UI 或 macOS：它同时服务 App 和 `llm/`（进而服务 `local/` 与 `gateway/`）。为 LLM 层新增的能力都必须是可选项，默认值保持 App 原有行为。 | [core/go.mod](../core/go.mod) 无 require；`make test` 通过 |

## 检测规则与 Detector

触发：修改 `core/detect`，或新增/替换 Detector（包括未来的本地模型）。

- MUST：Detector 只返回 `Finding`，不改写文本；同一输入结果确定；不保留或记录文本（[finding.go](../core/detect/finding.go) 的接口约定）。越界或无效的 Finding 由 engine 丢弃（`TestBadFindingsAreDropped`），但 Detector 不应依赖这一点。
- MUST：新增或放宽规则时，在 [corpus_test.go](../core/engine/corpus_test.go) 增加应脱敏与不应脱敏的样本；每例往返还原逐字节一致。git SHA、UUID、版本号、`max_tokens` 等误报样本须继续不脱敏。
- SHOULD：置信度沿用现有分层：厂商格式 High，命名字段按值形态 High/Medium，启发式只给 Low（建议，默认不脱敏）。
- MUST：从 Magpie 移植的代码保留文件头注明来源，许可证见 [third_party/MAGPIE_LICENSE](../third_party/MAGPIE_LICENSE)。
- 远程模型：README.zh-CN.md「未来」写明需把远程服务明确为可信边界、默认不发送原文。接入前须获维护者决定（**待决**）。

## 占位符与还原

触发：修改 [placeholder.go](../core/engine/placeholder.go)、[restore.go](../core/engine/restore.go)，或 Kind 常量。

- MUST：`RMASK_<KIND>_<id>` 是已经发出的契约。用户剪贴板、Agent 回复和库中都有旧占位符，所以改格式后旧占位符必须仍能被 `FindPlaceholders` 识别并还原，或者经维护者批准后提供迁移说明。
- MUST：只含字母、数字和下划线；id 必含数字（见 `NewID` 注释与下方经验）；id 不与库或输入中已有内容冲突（`newPlaceholder`）。
- MUST：还原不猜测。无法还原的 token 原样保留，并以 `not-found` / `kind-changed` / `damaged` 报告；占位符以外的文本逐字节保留 Agent 的修改。
- MUST：改语法时同步 [App.tsx](../app/frontend/src/App.tsx) 中粘贴自动切换还原的正则。
- MUST（C1 确定性 ID）：网关通过 `Options.AssignID` 分配的 id 必须经 `CheckID` 校验：长度 8、使用 Crockford 字母表、至少含一位数字。此外还要满足：不出现在输入中，`PlaceholderByID` 未被占用。钩子为 nil 时仍走 `NewID`。证据：`TestAssignIDChecksEveryCandidate`、`TestNilAssignIDStillIssuesRandomForm`。
- MUST（C2 有界流式还原）：`StreamRestorer` 跨分片最多缓冲 `MaxIssuedPlaceholderLen - 1` = 46 字节，还原出的明文不得再送回词法器。在任意切分下，输出必须与整段 `RestoreIssued` 逐字节一致；对不含无界旧语法竞争候选的输入，还必须与桌面 `Restore` 一致。证据：`FuzzStreamRestore`（`make fuzz-stream`）。改动 `ValidKind` 的上限时，必须同步修改流式语法，见 [architecture.md「跨边界同步点」](architecture.md#跨边界同步点)。
- MUST（C6 两阶段计划）：对单个节点，`Plan` + `Render` 的输出必须与 `Analyze` 逐字节一致。`VerifyRendered` 对强制已知值同时执行常规残留检查和词界检查（都跳过已有的占位符）。证据：`TestPlanAndRenderMatchAnalyze`、`TestForceKnownKeepsOrdinaryResidualCheck`。
- 验收：`make test` + `make fuzz`（往返性质）；涉及粘连或大小写时补 `restore_test.go` 用例；改动 C1、C2、C6 时，还要跑 `make fuzz-stream` 和 `make test-gateway`。

## 映射库与密钥

触发：修改 [vault.go](../core/vault/vault.go)、[keychain_darwin.go](../app/keychain_darwin.go)、保留策略或库文件结构。

- MUST：库文件格式（`RMV1` 魔数、AAD `rmask-vault-v1`、JSON 字段名 `p/v/k/f/h/b/c/u`）是持久化契约。变更前说明已有 `vault.bin` 如何继续读取或迁移，并有旧文件可读的测试；无法兼容的变更交维护者决定。
- MUST：每次写入走 `writeAtomic`（同目录临时文件、0600、fsync、rename）；写失败时内存状态回滚（`TestFailedWriteChangesNothing`）。
- MUST：最近一次复制所涉及的映射不被淘汰（`TestRetentionSparesLatestBatch`）；被淘汰的数量要能返回给界面。
- MUST：密钥只经 Security.framework 读写，不经 `security` 命令行（避免出现在进程参数中）；Keychain service/account 名是契约，改名等于丢失现有库（`dev.rmask.vault` / `vault-key-v1`）或本地代理的映射（`dev.rmask.vault` / `local-kek-v1`）。两个条目互不替代：`ResetVault` 只删映射库密钥。
- MUST：密钥条目允许任何程序读取（ad-hoc 签名每次构建都会变，只信任创建者会让每次更新都要求登录密码）。改条目访问控制只能删除后以同一密钥重新写入（原地修改必弹密码框）；写入失败要按原访问方式写回，不得让密钥离开钥匙串。
- 验收：`make test`（`keychain_darwin_test.go` 在临时钥匙串文件中、用测试专用 service 名验证旧条目迁移与新条目访问控制）；弹窗与真实登录钥匙串无法在测试中覆盖，需用打包版手工验证：升级后可还原，重新构建后不再弹窗，错误密钥时提示而不覆盖。

## 企业网关（gateway/）

触发：修改 `llm/` 或 `gateway/` 下的任何代码，或者修改它们所依赖的 `core` 选项。`llm/` 是可复用的脱敏库（仅标准库 + `core`），网关是其上的企业外壳；本节规则对两者都适用。设计与 Phase 0 实现状态见 [gateway-plan.md](gateway-plan.md)，模块归属见 [architecture.md](architecture.md#模块职责)。

| 强度 | 规则 | 证据 |
|---|---|---|
| MUST | 先提交后转发：映射提交成功、核对摘要一致、并通过重新解码后的复检，之后才请求上游。提交结果未知时，用 `CheckCommit` 核查；核查不了就返回 503。 | `TestFailClosedMediaAndUpstreamErrors`（应答丢失注入）、[plan.go](../llm/filter/plan.go) |
| MUST | 请求侧 fail closed：遇到未知字段或块、非法 Unicode、敏感值落在对象键或非字符串节点、超出体积或扫描预算、存储或密钥不可用时，都拒绝请求，上游 0 次调用。 | `TestFailClosedMediaAndUpstreamErrors`、`TestRequestRejectsUnknownAndInvalidUnicode` |
| MUST | 以解码后的逻辑值为准：内层 JSON（tool 参数）先递归解码，HMAC、盲索引和复检都基于逻辑值；写回时只替换字符串值节点，并做双层转义。 | `TestRequestLogicalValues`、`TestRoundTripThreeProtocols` |
| MUST | 不在任何地方留下明文：审计只记计数和白名单内的规范值（`unscanned_media_count`、`media_types`、`file_id_count`；不可信的 Kind 归入 `OTHER`）；上游错误包装成固定结构，消息经 `engine.Redact` 和词表过滤；HTTP 服务器错误日志丢弃；Redis 中只存密文、盲索引和摘要，已发送文本记录只存带作用域密钥的哈希、位置和占位符 id。 | `TestAuditAllowlistAndNoPlaintext`、`TestAuditKeepsCustomKindsAndFieldNames`、`TestRedisRestartAndRawPrivacy`、`TestRedisSentFailureAndRawPrivacy`、`TestSentMemoKeepsHistoryAsSent` |
| MUST | 作用域最大为 `tenant + principal`（可以按会话进一步收窄），禁止整个租户共享映射；tenant 和 principal 只能来自鉴权结果，不信任请求体。 | `TestComputeScopeIDNormalization`、`TestContinuationIsolationAndOwnerFailure` |
| MUST | Responses 续接必须做归属授权：`response_id` 在发给客户端之前登记；越界或来源不明的 `previous_response_id` 返回 403；没有登记归属的上游历史引用（`conversation`、`item_reference`、缺少 `encrypted_content` 的 `reasoning`）返回 400。 | `TestResolveContinuationOwnership`、`TestContinuationIsolationAndOwnerFailure` |
| MUST | 脱敏能力和还原权限分离：脱敏由租户策略强制执行，凭据类不能降级；还原按块授权，一次确定后不可变，授权确定之前不查表、不解密；收尾副本沿用块的结果；中止时只发协议错误帧。 | `TestRestorePolicies`、`TestResponsesFailedAndIncompleteCopiesKeepToolAuthorization`、`TestAbortAfterBufferedToolArguments` |
| MUST | 已发送文本记录（[gateway-plan.md §8.6](gateway-plan.md#86-已发送文本记录sent-memo)）：同一作用域、同一上游路由内，发过的文本节点按当时的样子重发，包括当时以明文发出的已知值和凭据（维护者拍板）。记录名是 `HMAC(K_scope_sent, 上游身份 ‖ 键名 ‖ 逻辑值)`，上游身份包括路由 id、规范化目标地址和凭据变量名，不得改用无密钥哈希；记录容器按 tenant + principal 划分，总量不得依赖客户端可控的会话标识；重放前每个占位符 id 必须仍绑定到该位置的字节，且输出摘要一致，否则按新文本脱敏；只有成功重放用到的 id 才进入提交，提交失败可能与记录 id 有关时，重试不使用记录，记录永远不是请求失败的原因；残留复检只对命中节点放宽，新文本强度不变；记录读写失败或损坏时按正常脱敏处理；只在上游 2xx 应答之后后台写入。 | `TestSentMemoBoundedPerPrincipal`、`TestSentMemoIDsNeverFailRequests`、`TestSentMemoFollowsUpstreamTarget`、`TestSentMemoWrittenOnlyAfterUpstreamAccepts`、`TestSentMemoKeepsHistoryAsSent`、`TestSentMemoEscapingAndRouteAndPrincipal`、`TestSentMemoRebindingFallsBack`、`TestSentMemoVerifyStillCatchesNewText`、`TestSentMemoFaultsMaskAsNew`、`TestSentMemoSurvivesPolicyChange` |
| MUST | 不提供任何明文查询接口：没有按占位符查值、列出原值、管理员查看原值这类接口。 | 代码审查 |
| MUST | 存储默认是 Redis，必须显式配置 `redis.addr`；内存存储只能通过 `storage.backend: memory` 显式选择。启动时 `ValidateRedis` 要求 Redis ≥ 7.4、`maxmemory-policy noeviction`、`appendonly yes`，不满足就拒绝启动。 | `TestStorageBackendMustBeExplicit`、`TestValidateRedisDeployment` |
| MUST | 幂等记录 `o:` 只存摘要，保留期为 `max(lease, min(5m, 作用域 TTL))`；只复用的提交不递增 `version`，也不写变更日志。 | `TestReuseCommitsAreCompact` |
| SHOULD | 部署时在前面做 TLS 终止，并隔离网段；监听地址默认 `127.0.0.1:8080`。 | [gateway-plan.md §8.2](gateway-plan.md#82-已落地的契约与-17-的设计相比有补充或改动) |
| SHOULD | 网关测试只使用合成密钥；性能数字只在 [gateway-plan.md §8.3](gateway-plan.md#83-本机实测20-万条作用域真实-redis-8) 记录实测值，并写明测量环境。 | `RMASK_BENCH_200K=1` 的 `TestBench200kScope` |

## 本地服务（local/）

触发：修改 `local/`，或 App 中内嵌它的 [proxy.go](../app/proxy.go)。上一节对 `llm/` 的规则同样适用；数据目录与失败语义见 [architecture.md「本地服务」](architecture.md#本地服务local)。

| 强度 | 规则 | 证据 |
|---|---|---|
| MUST | 只接受本机请求：默认只监听回环地址，非回环需显式允许；`Host` 不是 `localhost` / 回环 IP（允许非回环时为 IP 字面量）或请求带 `Origin` 时 403；只服务三种协议的端点，其余 404 且不转发。 | `TestListenAddressMustBeLoopback`、`TestLocalOnlyAccess` |
| MUST | 客户端凭据（`x-api-key`、`Authorization`）只原样透传给配置的上游，不写日志、审计、磁盘，也不替客户端补凭据；已发送文本记录的上游身份只用凭据的带密钥 HMAC。上游客户端不跟随重定向。 | `TestThreeProtocolsMaskRestoreAndPassThroughCredential`、`TestMissingCredentialIsForwardedWithout`、`TestMemoIsolatedPerCredential`、`TestDataDirHoldsNoPlaintext` |
| MUST | 先落盘后转发：新增或淘汰映射的提交在日志 fsync 之后才返回；写日志失败后不再接受新的提交，直到重启回放。 | `TestCommitIsWrittenBeforeReturn`、`TestWriteFailureFailsClosed` |
| MUST | 启动失败不改动数据：数据目录被锁、密钥材料打不开或缺失、日志中间损坏时拒绝启动，文件保持原样，不新建 KEK 或密钥材料；只有撕裂的尾部可以截断。 | `TestSecondInstanceIsRefused`、`TestUnopenableKeysRefuseAndLeaveFiles`、`TestDamageRefusesAndLeavesFile`、`TestTornTailIsTruncated` |
| MUST | 数据目录里不含明文：日志、记录文件、密钥文件中 grep 不到种子值和客户端凭据。 | `TestJournalHoldsNoPlaintext`、`TestDataDirHoldsNoPlaintext` |

## Go ↔ 前端契约

触发：修改 `app.go` 的导出方法、参数、返回 struct，或 `engine`/`vault` 中带 json tag 的类型；修改任何 Go 错误信息文本。

- MUST：同步 [api.ts](../app/frontend/src/api.ts) 的手写类型（前端不使用 `wailsjs/` 生成文件），然后运行 `npx tsc --noEmit`。注意：tsc 只能检查前端内部是否自洽，查不出与 Go 的不一致，需要对照 Go 的 json tag。
- MUST：Go 错误信息保持英文、不含用户内容。新增或改写错误文本时，同步 [i18n.tsx](../app/frontend/src/i18n.tsx) 的 `zhErrors` / `zhErrorPatterns`。
- MUST：界面文案中英文都要完整（`Messages` 类型约束，tsc 可检查）。
- FREE：前端组件结构、样式、状态管理方式。

## 验收与证据

| 改动 | 最低证据 |
|---|---|
| 文档、注释、内部改名 | 核对链接与引用 |
| `core` 逻辑 | `make test`；脱敏/还原相关加跑 `make fuzz` |
| `app` Go 侧 | `make test`；涉及剪贴板、Keychain、菜单、本地代理时用 `make dev` 或打包版手工走一遍，并说明是手工验证；本地代理的测试只用临时目录、静态 KEK 和 httptest 上游，不连真实服务商 |
| 前端 | `cd app/frontend && npx tsc --noEmit`；交互改动用 `make dev` 手工验证 |
| 库格式、密钥、占位符格式 | 上述全部 + 旧数据兼容测试；交付说明里写清最坏后果 |
| 本地服务（`local/`） | `make test-local`（即 `cd local && go test -race ./...`，只用 `t.TempDir()` 和 httptest 上游）；`local/` 必须保持只依赖标准库、`core` 与 `llm`；改动 `llm/` 时同时跑 `make test-llm`。手工验证用 `make local` 构建的二进制，必须加 `--data-dir <临时目录>`，上游用本机 mock，不连真实服务商；报告中写明是手工验证 |
| 协议适配 / 脱敏库 / 网关（`llm/`、`gateway/`） | `make test-llm`（即 `cd llm && go test -race ./...`）与 `make test-gateway`（即 `cd gateway && go test -race ./...`，Redis 相关测试需要本机有 ≥ 7.4 的 `redis-server`）；`llm/` 必须保持只依赖标准库与 `core`（`cd llm && go list -deps ./...` 中不出现第三方模块）；涉及流式还原时加跑 `make fuzz-stream`（`FuzzStreamRestore`）。容量或性能相关的改动还要用 `RMASK_BENCH_200K=1` 重跑 20 万条压测，并更新 [gateway-plan.md §8.3](gateway-plan.md#83-本机实测20-万条作用域真实-redis-8)。真实 SDK 回放需要设置 `RMASK_SDK_PYTHON`，否则会跳过，报告中必须写明 |
| 修 Bug | 能区分修复前后的回归测试（修复前失败、修复后通过），或说明为何无法取得、用了什么替代验证 |

- MUST：报告中区分“运行并通过”“只读过测试”“手工验证”“未验证”。没有 CI，所有结论都写明是本地运行。
- SHOULD：README.zh-CN.md「已验证」只记录实际执行过的验证；行为变化使其失效时一并更新。

## 观察与待决

以下是初始化时从源码中观察到的情况，尚未有决定；处理前需维护者确认：

- `make test` 不包含前端 `tsc`，前端类型错误要到 `make app` 才暴露。是否把 tsc 加入 `make test`：**待决**。
- `core/go.mod` 声明 Go 1.24，`app/go.mod` 声明 Go 1.26.0（本地由 toolchain 自动切换）。core 的最低版本承诺是否保持 1.24：**待决**。
- `App.saveSettings` 写 `settings.json` 时忽略错误，不是原子写；`SetSettings` 即使写入失败也返回成功。设置不含敏感数据，影响仅限设置丢失：**观察**。
- `CopyMasked` 中落库成功、剪贴板写入失败的分支没有测试：**观察**。

## 经验沉淀

有真实故障、证据和预防方式时，追加到本节（条目多了再拆成 `docs/lessons.md`）。格式：现象 → 根因 → 预防/检查。没有实际教训时不要新增条目。

- **占位符粘连误解析**（`FuzzRoundTrip` 发现，见 README.zh-CN.md「对 Magpie 的复用与重新设计」与 `NewID` 注释）。现象：两个占位符粘在一起时可能被错误切分。根因：全字母的 id 与全字母的 Kind 无法区分。预防：`NewID` 保证 id 至少含一个数字（`TestNewIDHasDigit`、`TestRestoreGluedPlaceholders`）；改占位符格式时必须跑 `make fuzz`。保存的 fuzz 语料在 [testdata/fuzz/FuzzRoundTrip](../core/engine/testdata/fuzz/FuzzRoundTrip/)，`go test` 会把它当回归用例执行。
