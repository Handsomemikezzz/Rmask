# 架构归属

本页回答：一个行为由谁负责、谁写权威状态、跨边界传什么、失败时谁兜底。产品层面的行为承诺与技术选型原因见 [README.zh-CN.md](../README.zh-CN.md)（「架构」「脱敏引擎行为」「本地映射存储」「安全边界」），这里不重复。

状态标记：**已实现**＝源码与测试可证；**观察**＝从源码读出、尚无测试或决定作依据；**待决**＝需要维护者裁决。

## 模块职责

| 模块 | 负责 | 不负责 |
|---|---|---|
| `core/detect` | 只返回 `Finding{Start, End, Kind, Confidence, …}`（[finding.go](../core/detect/finding.go)）；必须确定性、不保留或记录文本 | 改写文本、分配占位符 |
| `core/engine` | 选择脱敏项、合并重叠、分配占位符、生成输出并自检（[`Analyze`](../core/engine/engine.go)、[`verify`](../core/engine/engine.go)）；应用 `Options.Policy`（按类别关闭/仅建议、总是脱敏的词与自定义规则、从不脱敏的值，[userpolicy.go](../core/engine/userpolicy.go)）；还原与问题报告（[`Restore`](../core/engine/restore.go)）；不可逆日志清洗 `Redact` | 持久化；engine 无全局状态，映射经 `Mappings`/`Source` 接口取得 |
| `core/policy` | 检测策略的数据、校验（`Validate`）与加密存储（`Store`，`policy.bin`）；错误信息不含词或规则内容 | 应用策略（由 engine 完成）、密钥存放 |
| `core/vault` | 映射库唯一权威：加密、原子写、保留策略、冲突拒绝（[vault.go](../core/vault/vault.go)） | 密钥存放（由 `KeyProvider` 提供） |
| `app/app.go` | UI 可调用的全部方法；预览期占位符缓存 `pending`；“先落库再复制”的顺序；还原值只在 Go 侧保留；剪贴板定时清除 | 检测和替换逻辑 |
| `app/keychain_darwin.go` / `devkey.go` | 正式版密钥存 Keychain（service `dev.rmask.vault`，account `vault-key-v1`）；`rmaskdev` 构建把随机密钥存在 `Rmask-dev/dev.key` | — |
| `app/clipboard_darwin.go` | NSPasteboard 读写；还原结果带 Concealed/Transient 标记；按 `changeCount` 条件清除 | — |
| `app/frontend` | 展示与交互；通过 [api.ts](../app/frontend/src/api.ts) 调 `window.go.main.App` | 不持有任何映射或还原值的权威副本 |

## 权威状态

| 状态 | 唯一写入方 | 位置 | 备注 |
|---|---|---|---|
| 占位符 ↔ 原值映射 | `vault.Commit` / `Delete` / `Clear` / `SetLimit` | `vault.bin`（`RMV1` + nonce + AES-256-GCM） | 每次写入前快照，`save` 失败回滚内存（已实现，`TestFailedWriteChangesNothing`） |
| 预览期占位符 | `App.analyze` | 内存 `App.pending` | 复制成功后移除已落库项；>2000 条整体清空；`Discard`/`ResetVault`/`ClearVault` 清空 |
| 最近一次还原结果 | `App.Restore` | 内存 `App.lastRestore` | 只供 `RevealRestored` 使用；`CopyRestored` 会按当前库重新还原，不读它 |
| 库密钥 | `keychainKey.Key`（只在库文件不存在或重置时创建；条目允许任何程序读取，旧条目读取后由 `kcOpenAccess` 重写） | 登录钥匙串 | 库存在而密钥缺失 → `undecryptable`，不新建密钥（已实现，[`openVault`](../app/app.go)） |
| 设置 | `App.saveSettings` | `settings.json` | 只有剪贴板清除秒数与语言 |
| 检测策略 | `policy.Store.Save`（经 `App.SetPolicy` / `ResetPolicy`） | `policy.bin`（`RMP1` + nonce + AES-256-GCM，密钥由库密钥 HMAC 派生） | 唯一权威状态；不在 `settings.json`。校验失败或写失败时文件与内存都不变（已实现，`TestStoreSaveRefusesInvalidAndChangesNothing`、`TestStoreFailedWriteKeepsPolicy`） |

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

## 跨边界同步点

这些地方有两份需要人工保持一致的定义，没有机器检查：

| 契约 | 权威定义 | 副本 | 不同步的后果 |
|---|---|---|---|
| Go 绑定方法签名与 JSON 结构 | [app.go](../app/app.go) 的导出方法与 struct tag、`engine`/`vault` 类型的 json tag | [api.ts](../app/frontend/src/api.ts) 手写类型（前端不导入 `wailsjs/`，该目录为 Wails 生成物，勿手改） | 运行时字段缺失，`tsc` 发现不了 |
| 占位符语法 | [placeholder.go](../core/engine/placeholder.go) `tokenRe` | [App.tsx](../app/frontend/src/App.tsx) 中粘贴时自动切到还原的正则 | 新格式粘贴后不自动进入还原 |
| Go 错误信息文本 | 各处 `errors.New` / `fmt.Errorf` 的英文原文 | [i18n.tsx](../app/frontend/src/i18n.tsx) `zhErrors` / `zhErrorPatterns`（按原文精确匹配） | 中文界面回退显示英文 |

## 未覆盖或证据不足的边界

- 前端组件（MaskView/RestoreView 的高亮、点击保留/脱敏、⌘M）没有测试；只能通过 `make dev` 手工验证。
- 检测规则细节（[rules.go](../core/detect/rules.go)、[fields.go](../core/detect/fields.go)、[cjk.go](../core/detect/cjk.go)、[heuristic.go](../core/detect/heuristic.go)）本次只确认了与 engine 的接口和语料测试的存在，未逐条核对。
- 没有 CI；所有“通过”结论都来自本地运行。
