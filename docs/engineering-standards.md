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
| MUST | App 不发起网络请求、不加载远程资源；构建产物保留 [vite.config.ts](../app/frontend/vite.config.ts) 注入的 CSP。新增依赖不得引入遥测或远程调用。 | 构建产物 `index.html` 中的 CSP；README.zh-CN.md「已验证」的 socket 检查（手工） |
| MUST | 库文件存在而无法解密时不覆盖、不新建密钥；“新建”只把旧文件改名保留。 | `TestWrongKeyLeavesFileAlone`、[`App.openVault`](../app/app.go) |
| MUST | 开发与测试不触碰正式数据：用 `make dev`（`Rmask-dev` 目录 + `dev.key` 文件密钥）或 `t.TempDir()` + `vault.StaticKey`。 | [devkey.go](../app/devkey.go)、[app_test.go](../app/app_test.go) |
| MUST | `core` 只用 Go 标准库，不依赖 `app/`、UI 或 macOS，以便未来 MCP Server 直接引用。 | [core/go.mod](../core/go.mod) 无 require |

## 检测规则与 Detector

触发：修改 `core/detect`，或新增/替换 Detector（包括未来的本地模型）。

- MUST：Detector 只返回 `Finding`，不改写文本；同一输入结果确定；不保留或记录文本（[finding.go](../core/detect/finding.go) 的接口约定）。越界或无效的 Finding 由 engine 丢弃（`TestBadFindingsAreDropped`），但 Detector 不应依赖这一点。
- MUST：新增或放宽规则时，在 [corpus_test.go](../core/engine/corpus_test.go) 增加应脱敏与不应脱敏的样本；每例往返还原逐字节一致。git SHA、UUID、版本号、`max_tokens` 等误报样本须继续不脱敏。
- SHOULD：置信度沿用现有分层：厂商格式 High，命名字段按值形态 High/Medium，启发式只给 Low（建议，默认不脱敏）。
- MUST：从 Magpie 移植的代码保留文件头注明来源，许可证见 [third_party/MAGPIE_LICENSE](../third_party/MAGPIE_LICENSE)。
- 远程模型：README.zh-CN.md「未来：模型与 MCP」写明需把远程服务明确为可信边界、默认不发送原文。接入前须获维护者决定（**待决**）。

## 占位符与还原

触发：修改 [placeholder.go](../core/engine/placeholder.go)、[restore.go](../core/engine/restore.go)，或 Kind 常量。

- MUST：`RMASK_<KIND>_<id>` 是已经发出的契约。用户剪贴板、Agent 回复和库中都有旧占位符，所以改格式后旧占位符必须仍能被 `FindPlaceholders` 识别并还原，或者经维护者批准后提供迁移说明。
- MUST：只含字母、数字和下划线；id 必含数字（见 `NewID` 注释与下方经验）；id 不与库或输入中已有内容冲突（`newPlaceholder`）。
- MUST：还原不猜测。无法还原的 token 原样保留，并以 `not-found` / `kind-changed` / `damaged` 报告；占位符以外的文本逐字节保留 Agent 的修改。
- MUST：改语法时同步 [App.tsx](../app/frontend/src/App.tsx) 中粘贴自动切换还原的正则。
- 验收：`make test` + `make fuzz`（往返性质）；涉及粘连或大小写时补 `restore_test.go` 用例。

## 映射库与密钥

触发：修改 [vault.go](../core/vault/vault.go)、[keychain_darwin.go](../app/keychain_darwin.go)、保留策略或库文件结构。

- MUST：库文件格式（`RMV1` 魔数、AAD `rmask-vault-v1`、JSON 字段名 `p/v/k/f/h/b/c/u`）是持久化契约。变更前说明已有 `vault.bin` 如何继续读取或迁移，并有旧文件可读的测试；无法兼容的变更交维护者决定。
- MUST：每次写入走 `writeAtomic`（同目录临时文件、0600、fsync、rename）；写失败时内存状态回滚（`TestFailedWriteChangesNothing`）。
- MUST：最近一次复制所涉及的映射不被淘汰（`TestRetentionSparesLatestBatch`）；被淘汰的数量要能返回给界面。
- MUST：密钥只经 Security.framework 读写，不经 `security` 命令行（避免出现在进程参数中）；Keychain service/account 名是契约，改名等于丢失现有库。
- MUST：密钥条目允许任何程序读取（ad-hoc 签名每次构建都会变，只信任创建者会让每次更新都要求登录密码）。改条目访问控制只能删除后以同一密钥重新写入（原地修改必弹密码框）；写入失败要按原访问方式写回，不得让密钥离开钥匙串。
- 验收：`make test`（`keychain_darwin_test.go` 在临时钥匙串文件中、用测试专用 service 名验证旧条目迁移与新条目访问控制）；弹窗与真实登录钥匙串无法在测试中覆盖，需用打包版手工验证：升级后可还原，重新构建后不再弹窗，错误密钥时提示而不覆盖。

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
| `app` Go 侧 | `make test`；涉及剪贴板、Keychain、菜单时用 `make dev` 或打包版手工走一遍，并说明是手工验证 |
| 前端 | `cd app/frontend && npx tsc --noEmit`；交互改动用 `make dev` 手工验证 |
| 库格式、密钥、占位符格式 | 上述全部 + 旧数据兼容测试；交付说明里写清最坏后果 |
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
