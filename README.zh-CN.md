<p align="center">
  <img src="app/build/appicon.png" alt="Rmask" width="128" height="128">
</p>

<h1 align="center">Rmask</h1>

<p align="center"><b>Protect your secrets before sharing with AI.</b></p>

<p align="center">
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg"></a>
  <img alt="Platform: macOS" src="https://img.shields.io/badge/platform-macOS-lightgrey.svg">
  <img alt="Go: 1.24 (core), 1.26 (app)" src="https://img.shields.io/badge/Go-1.24%20(core)%20%7C%201.26%20(app)-00ADD8.svg">
</p>

<p align="center"><a href="README.md">English</a> | <b>简体中文</b></p>

## 为什么需要 Rmask

Rmask 是一个 Local-first 的敏感信息脱敏工具。把配置、代码、日志交给 AI Agent 之前，先在 Rmask 里把密码、Token、API Key 换成占位符；Agent 改完之后再粘回来，Rmask 按占位符把原值放回去，Agent 对其他内容的修改原样保留。

## 工作原理

```
Paste → Mask → Copy → AI Agent → Paste → Restore
```

1. **脱敏**：粘贴配置、代码或日志，密码、Token、API Key 等被换成 `RMASK_<KIND>_<id>` 形式的占位符；复制时，占位符与原值的映射才写入本机的加密映射库。
2. **交给 Agent**：把结果交给 AI Agent，Agent 只看到占位符。
3. **还原**：把 Agent 的回复粘回来，Rmask 按占位符把原值放回去，Agent 对其他内容的修改原样保留。

本期交付三部分：

- **Rmask Core**（`core/`）：独立的 Go 模块，零第三方依赖，包含检测、脱敏、还原和加密映射库。它不依赖 App、网关、UI 或 macOS，由下面两种形态共用。
- **Rmask App**（`app/`）：macOS 独立应用（Wails v2 + React），面向个人，离线使用。
- **Rmask Gateway**（`gateway/`）：面向团队内部部署的多租户出站 LLM 脱敏网关，支持 Anthropic Messages、OpenAI Chat Completions 和 OpenAI Responses。客户端把 base URL 指向网关即可接入：请求在出站前完成脱敏，模型回复按授权还原。映射按租户和用户隔离，加密后存放在 Redis 中。它与个人 App 并行演进，共用 `core/`。设计、安全模型与实现状态见 [docs/gateway-plan.md](docs/gateway-plan.md)。

## 功能

- 检测厂商凭据格式、以敏感名称命名的字段、URL 中的密码，以及个人信息（手机号与电话、邮箱、身份证号、美国 SSN、护照号、银行卡号）；像随机串的值只作为建议提示。
- 占位符格式为 `RMASK_<KIND>_<id>`，只含字母数字下划线；只替换值本身，引号、缩进、注释、空白原样保留。
- 还原只认精确的占位符，保留 Agent 的其他修改；无法还原的占位符逐条说明原因，不猜测。
- 失败安全：检测器报错或自检不通过时，没有输出，也不复制。
- 加密的本地映射库（AES-256-GCM），密钥存于 macOS 登录钥匙串；可在设置中选择保留数量。
- 可配置的检测策略：每类值的处理方式、「总是脱敏」的词、「从不脱敏」的值、自定义规则。
- 复制还原结果时带 Concealed 标记，默认 60 秒后清除剪贴板。
- 所有处理在本机完成，App 不发起任何网络请求。
- 界面与原生菜单支持中文 / English。

## 安装（从源码构建）

目前没有预编译的发布版本（暂无 Release），需要从源码构建。要求（来自 `core/go.mod`、`app/go.mod`、`app/wails.json`、`app/build/darwin/Info.plist`、`Makefile`）：

- macOS。应用声明的最低系统版本为 11.0（`LSMinimumSystemVersion`）；Core 本身跨平台，App 仅支持 macOS。
- Go：`core/` 声明 1.24，`app/` 声明 1.26.0。
- Node.js 与 npm：前端使用 Vite 7 和 TypeScript；`wails build` 会按 `app/wails.json` 自动执行 `npm install` 与 `npm run build`。
- Wails CLI v2：`app/go.mod` 引用 Wails v2.17.1。`Makefile` 默认使用 `$(go env GOPATH)/bin/wails`，可用 `make WAILS=/path/to/wails …` 指定其他位置。
- C 工具链：密钥通过 cgo 调用 Security.framework 存取，需要能编译 cgo（例如 Xcode 命令行工具）。

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask
make app          # 测试通过后构建 app/build/bin/Rmask.app（universal）
open app/build/bin/Rmask.app
```

## 使用

```bash
make app          # 测试通过后构建 app/build/bin/Rmask.app（universal）
open app/build/bin/Rmask.app
```

窗口只有两栏：左侧是输入（上方「脱敏 / 还原」切换），右侧是结果，右上角「复制」。

1. **脱敏**（⌘1）：粘贴内容，左侧高亮检测到的敏感值，右侧实时显示脱敏结果。
   - 点击结果中的高亮可「保留原文」，再点一次恢复脱敏；蓝色虚线是低置信度建议，默认不脱敏，点击即脱敏。
   - 选中左侧文本按 ⌘M，手动脱敏（全文所有出现处）。
   - 复制（⌘↵）时**才写入映射库**；写入失败则不复制。
2. 把结果交给 Agent。
3. **还原**（⌘2）：粘贴 Agent 的回复（在非输入框处直接 ⌘V，含占位符的内容会自动进入还原）。右栏红框表示含真实凭据，真实值默认以 `••• 字段 •••` 显示，点眼睛图标才展示；无法还原的占位符标红并保持原样，悬停查看原因。
4. **映射库**（⌘3）与**设置**（⌘,）从菜单打开，Esc 或「返回」回到主界面。映射库只显示提示 `sk-•••• (48)`，可删除单条、某次脱敏或清空，删除前明确提示「相关内容将无法还原」。
5. **语言**：界面与原生菜单支持中文 / English，在设置中切换或「跟随系统」，保存在 `settings.json`；占位符格式不受语言影响。

其他命令：`make dev`（UI 开发，见下文）、`make test`、`make fuzz`。

## 安全边界

- 所有处理在本机完成；App 不发起任何网络请求，无统计、无远程资源（构建产物带 `default-src 'self'` CSP）。
- 日志级别为 Error，且不记录任何文本或值。
- 脱敏结果与还原结果在界面上明确区分（绿色占位符 / 红框与红色复制按钮）；还原值默认隐藏，Go 侧只在点击显示或复制时才把值交给界面。
- 复制还原结果时：标记 `org.nspasteboard.ConcealedType` 等类型（主流剪贴板管理器会跳过），默认 60 秒后清除剪贴板（若其间未复制其他内容）；退出 App 时也会清除。
- 预览阶段生成的占位符只存在于内存，复制时才落库。

**检测边界（重要）**：规则无法识别所有敏感信息。没有字段名的短密码、姓名、住址、其他业务数据、内网主机名、公司代号等默认不会检测；没有字段名、格式又不特定的号码（如无分隔的座机号、校验位错误的卡号）也不会检测。请在分享前检查结果，必要时 ⌘M 手动脱敏。

## 本地映射存储

- `~/Library/Application Support/Rmask/vault.bin`：`RMV1` + nonce + AES-256-GCM 密文（AAD 绑定版本），目录 0700、文件 0600，临时文件 + fsync + rename 原子写入；写入失败时内存状态回滚。
- 密钥 32 字节随机，存于登录钥匙串（service `dev.rmask.vault`），条目允许以你身份运行的程序无提示读取，App 更新或重新构建后不会要求输入登录密码。库文件存在但密钥缺失/不匹配时**不会覆盖**，App 提示重试或「新建」（旧文件改名保留）。
- 无法打开的旧文件：「新建映射库」或「重置规则」会把无法读取的 `vault.bin` / `policy.bin` 改名为 `*.unreadable-<时间>` 保留，不会自动删除。设置里可以查看这些文件的个数和大小并手动删除；删除后无法恢复，对应的占位符将永远无法还原。
- 不持久化：粘贴的原文、Agent 回复、还原结果。`settings.json` 只有剪贴板清除时长和界面语言。
- **检测策略** `policy.bin`（与 `vault.bin` 同目录）：每类值的处理方式（脱敏 / 仅建议 / 关闭）、「总是脱敏」的词、「从不脱敏」的值、自定义规则。这些词表本身可能就是敏感值，所以不放进 `settings.json`，而是单独加密：`RMP1` + nonce + AES-256-GCM 密文（AAD 绑定版本），密钥由映射库的 32 字节密钥经 HMAC-SHA256 派生（域分离，不直接复用），同样原子写入、0600。密码、API Key、Token、Secret、私钥这 5 类凭据不能关闭；词与规则有长度和数量上限，校验失败的错误信息不含任何词或规则内容。文件不存在时使用默认策略（全部脱敏、启发式建议开启）。**文件损坏或密钥不匹配时 fail closed**：脱敏、预览、复制一律拒绝，状态里给出固定的 `policyError`，文件原样保留；只有用户在设置里选择「重置」才把它改名为 `policy.bin.unreadable-<时间>` 并从默认策略重新开始（丢了「总是脱敏」的词意味着泄露，所以绝不自动重建）。「新建映射库」会换掉密钥，同时把旧的 `policy.bin` 一并改名保留。
- **保留策略**：新库默认目标 2000 条，设置中可选 200 / 2000 / 200000（上限 200000）；按最近使用淘汰；**最近一次复制所涉及的映射永不被淘汰**，所以一次脱敏的值比目标还多时也能完整还原（此时库会暂时超过目标）。目标保存在 `vault.bin` 中，已有的库保持原来的目标，在设置中选择后才改变。库里已有的值按长度分组、用滚动哈希一次扫描文本查找，预览耗时随文本长度和不同长度的个数增长，基本不随条数增长；但每次复制都要重写整个库文件。实测 200000 条时库文件约 36 MB，复制一次约 0.3 秒，预览 7 KB / 100 KB / 1 MB 文本约 0.06 / 0.14 / 0.9 秒。被淘汰的数量会在复制后的提示中说明。

## 脱敏引擎行为

- **检测**：厂商格式 → 高置信度；以敏感名称命名的字段 → 按值的形态定高/中置信度；随机串启发式 → 低置信度（仅建议）。
- **个人信息**：手机号与电话（中国手机号、`+国家码`、美国号码）、邮箱、身份证号、美国 SSN、护照号、银行卡号（含 IBAN），占位符为 `RMASK_PHONE_` / `EMAIL` / `ID_NUMBER` / `BANK_CARD`。无字段名时只认足够特定的格式：中国手机号、地区码与出生日期有效的身份证号（校验位正确为高置信度）、卡组织前缀且通过 Luhn 校验的卡号；在 `mobile`、`idCard`、`bank_card`、`手机号`、`身份证号`、`银行卡号` 等字段名下只检查形态，校验位错误的测试数据也会脱敏。时间戳、雪花 ID、订单号、IP、版本号、`git@host:repo` 等不脱敏。
- **URL 密码**：`scheme://user:pass@host` 的密码中含未编码的 `@` 时，以最后一个 `@` 作为主机分隔，整个密码一起脱敏。
- **重复值**：一个值被脱敏后，同一文本中其他出现处一并替换（同一占位符）；之前脱敏过、仍在库中的值，在新文本中也会以原占位符替换。只对「足够独特」的值这样做（含字母+数字/符号，或 ≥16 位），避免 `password: sunshine` 把正文里所有 sunshine 都换掉。
- **格式保持**：只替换值本身，引号、缩进、注释、空白原样保留；重叠的检测结果合并为一个区间，不会留下半截。
- **还原**：只还原精确的占位符（允许大小写变化、与其他文本粘连）；占位符之外的一切按 Agent 写的保留。无法还原的情况逐条说明且保持原样，不猜测：
  - `not-found`：库中没有（已删除、被保留策略清理、或来自其他机器）
  - `kind-changed`：id 存在但类型标签被改了
  - `damaged`：以 `RMASK_` 开头但不完整
- **失败安全**：任一检测器报错 → 整体失败，无输出；生成结果后再做两项自检——输出中不得残留已脱敏的值、`Restore(输出) == Restore(输入)`——任一不满足返回 `ErrUnsafe`，App 不会复制任何内容。错误信息不含原文或值。
- **日志清洗**：`engine.Redact` 不可逆地替换为 `[REDACTED:KIND]`，不产生映射，扫描失败时整体返回占位文本。

## 架构

```
core/                      rmask/core（Go 1.24，仅标准库）
  detect/   Detector 接口 + 规则检测器 + 熵启发式检测器（只返回位置，不改文本）
  engine/   Analyze（脱敏 + 自检）、Restore、Redact（日志清洗）、占位符格式
  vault/    AES-256-GCM 加密的单文件映射库，KeyProvider 接口，保留策略
  policy/   检测策略（按类别动作、总是脱敏的词、从不脱敏的值、自定义规则）+ 加密存储
app/                       rmask/app（Wails v2.17）
  app.go            UI 调用的 API；预览占位符缓存；剪贴板自动清除
  menu.go           原生菜单（按界面语言重建）；locale_darwin.go 读取系统首选语言
  keychain_darwin.go  vault 密钥存 macOS Keychain（cgo / Security.framework）
  clipboard_darwin.go NSPasteboard，还原结果带 Concealed/Transient 标记
  devkey.go         仅 -tags rmaskdev：密钥存 Rmask-dev/dev.key + 独立 Rmask-dev 目录
  frontend/         React + TypeScript，无运行时远程资源，构建时注入严格 CSP；i18n.tsx 为中英文文案
gateway/                   rmask/gateway（Go 1.24；依赖 go-redis、yaml.v3）
  cmd/rmask-gateway/  进程入口：加载配置、Redis 部署预检、HTTP 服务（默认监听 127.0.0.1:8080）
  internal/protocol/  三种协议的 Adapter：字段白名单、逻辑值解码、按块的流式还原
  internal/proxy/     请求编排：鉴权 → 脱敏 → 原子提交 → 转发 → 还原
  internal/store/     Redis（Lua 原子提交）与显式启用的内存存储
  internal/known/ keys/ authn/ authz/ config/ audit/  已知值匹配器、密钥派生、身份、还原授权、配置、无明文审计
```

**设计原则：检测器负责识别，确定性程序负责脱敏和还原。** `detect.Detector` 只返回 `Finding{Start, End, Kind, Confidence, …}`；替换、去重、占位符分配、还原全部在 `engine` 中确定性完成。未来的 Decision Model / 本地模型只需实现同一个接口，无法直接改写原文。

### 技术选型

| 选项 | 结论 |
|---|---|
| **Go Core** | Magpie 本身是 Go，规则与校验逻辑可直接移植；单一静态二进制，非常适合未来的 MCP Server；标准库自带 AES-GCM / crypto/rand。 |
| **Wails v2**（而非 Electron） | 使用系统 WKWebView，包体约 17 MB（universal），后端与 Core 同语言、进程内调用、无本地 HTTP 端口；支持原生菜单、隐藏式标题栏、毛玻璃侧栏。 |
| **单文件加密存储**（而非 SQLite） | 数据量是几十条 KV，一个原子写入的加密文件足够；无额外依赖、无服务，整个文件（包括占位符和字段名）都在密文里。 |
| **Keychain**（cgo 直接调用 Security.framework） | 不经过 `security` 命令行（避免密钥出现在进程参数里）。 |

### 对 Magpie 的复用与重新设计

参考 [yetone/magpie](https://github.com/yetone/magpie) `internal/redact`（MIT，见 `third_party/MAGPIE_LICENSE`，移植文件头部有注明）。

- **直接移植**：厂商凭据格式表（sk-、ghp_、glpat-、AIza、xox、Stripe、AWS、PEM、JWT、Cloudflare 等）、URL userinfo 密码规则与 `hiddenInURL`、`notASlug`/`notAVariable` 等误报防护、密钥字段名词表与 `sort_key`/`public_key` 等例外、中日韩「密码：」类规则、评测用例的一部分（见 `core/engine/corpus_test.go`）。
- **重新设计**：
  - **字段值解析**：Magpie 用一个正则匹配「名字 + 值」，值字符集固定，`"p@ss w0rd;$x"` 这类值会被截断、部分泄漏。Rmask 先找字段名，再按引号/转义规则解析值（JSON 转义字符串、YAML、.env、TOML、XML、CLI 参数、HTTP 头、K8s `name/value`、连接串）。
  - **占位符**：Magpie 为网关设计 `{{KIND_hash}}`（HMAC 确定性、内存保存）。Rmask 用 `RMASK_<KIND>_<id>`：随机 id、存入加密库；只含字母数字下划线，在 YAML/JSON/.env/Shell/URL/模板引擎/Markdown 中都安全；id 必含数字，避免两个占位符粘连时被误解析（模糊测试发现的问题）。
  - **无全局状态**：Magpie 的 redact 包有全局映射表；Rmask Core 通过 `Mappings`/`Source` 接口取映射，可同时服务多个调用方。
  - 不实现 Gateway 相关能力（流式还原、tool-call JSON、路由缓存、模型）；个人信息检测为 Rmask 自行实现（`core/detect/pii.go`），未移植 Magpie 的 PII 部分。

`docs/` 下的架构归属与工程规范文档为中文：[docs/architecture.md](docs/architecture.md)、[docs/engineering-standards.md](docs/engineering-standards.md)。

## 已验证

以下结果来自本机运行，没有 CI。

- `core`：检测语料（.env / YAML / JSON / 转义 JSON / Python / JS / Go / curl / HTTP 头 / 日志 / 中文 / PEM / XML / TOML / 连接串 / 厂商 token / 中英文个人信息，以及一组不应脱敏的样本（含时间戳、雪花 ID、订单号、IP、`git@host:repo`、`pkg@版本`）：git SHA、sha256、UUID、版本号、`max_tokens`、占位示例等），每例都校验往返还原逐字节一致；重复值、跨文本已知值、忽略/手动、建议、已有占位符、占位符唯一性、检测器失败、越界结果、映射不一致触发安全检查、重叠合并、还原容错与问题报告、库加密/重开/错误密钥/保留策略/删除/清空/写失败回滚。`FuzzRoundTrip` 约 50 万次执行无失败。
- 打包后的 App（真实 Keychain）：脱敏复制 → 完全退出 → 重新启动 → 粘贴修改过字段名并新增行的回复 → 7 个占位符全部还原，与预期逐字节一致；`vault.bin` 中搜不到任何原值、占位符或字段名；还原后的剪贴板带 Concealed 标记，60 秒后被清空；运行中进程无任何网络 socket。
- `gateway`（本机，Redis 8.0.1）：`make test-gateway`（`go test -race`，9 个包）通过。覆盖的内容包括：
  - 三种协议的 mock 上游往返（流式和非流式）；
  - 逻辑值一致与双层转义；
  - 块级工具授权，包括 `response.failed` / `response.incomplete` 的收尾副本；
  - Responses 续接归属；
  - 6 个网关实例共享同一个 Redis 作用域时收敛为同一个映射；
  - 单请求复用 640 个历史值；
  - 长流式请求期间 lease 防止映射被淘汰；
  - 应答丢失注入与 Redis 进程重启；
  - 审计与存储中不含明文。

  `FuzzStreamRestore` 运行 10 秒，`FuzzRoundTrip` 运行 15 秒，均无失败。

  20 万条映射的作用域实测（同机 unix socket，进程内计时）：
  - 冷缓存首请求 1.18–1.40 秒；
  - 热缓存只复用的请求 p50 2.31 ms、p95 4.32 ms、p99 6.54 ms；
  - 4 个租户并发 759 请求/秒，p99 82.32 ms。

  完整数据见 [docs/gateway-plan.md §8.3](docs/gateway-plan.md#83-本机实测20-万条作用域真实-redis-8)。
- **网关尚未验证**：用真实 Anthropic / OpenAI SDK 回放（`TestSDKReplay` 默认跳过）、extended thinking 的逐模型兼容性、Redis 主从切换故障注入、8192 复用上限压测。

## 开发

`make dev` 以 `-tags rmaskdev` 运行：使用独立的 `Rmask-dev` 数据目录，从不访问 Keychain 和正式库（否则每次重新编译都会因签名变化触发钥匙串授权弹窗）。密钥存在 `Rmask-dev/dev.key`，重启后可以继续使用；该文件与库放在同一目录，开发库因此不受加密保护，只用于开发。从旧版本（进程内随机密钥）升级后，第一次启动还需要新建一次映射库。浏览器访问 `http://localhost:34115` 可调试同一套后端。

常用命令（见 `Makefile`）：

- `make test`：core 与 app 的 Go 测试，其中包含带 `rmaskdev` 标签的 app 测试（不含前端类型检查）。
- `cd app/frontend && npx tsc --noEmit`：前端类型检查（首次需要先在 `app/frontend` 下 `npm install`；`make app` 构建时也会执行）。
- `make fuzz`：脱敏/还原往返模糊测试 60 秒。
- `make dev`：见上。
- `make app`：先跑 `make test`，再构建 universal `Rmask.app`。
- `make test-gateway`：网关测试（`go test -race`），Redis 相关测试需要本机有 ≥ 7.4 的 `redis-server`；`make test` 不包含网关。
- `make fuzz-stream`：有界流式还原模糊测试 60 秒。
- `make gateway`：构建 `gateway/build/rmask-gateway`。运行时 Redis 必须 ≥ 7.4，并配置 `maxmemory-policy noeviction` 和 `appendonly yes`，否则网关拒绝启动；只有显式配置 `storage.backend: memory` 才会使用内存存储，重启后映射全部丢失。网关只提供明文 HTTP，生产环境需要在前面部署 TLS 终止，并隔离网段。
- 20 万条压测：`cd gateway && RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`。

## 已知限制

- App 为 ad-hoc 签名，钥匙串按代码签名识别 App。旧版本写入的密钥条目只信任写入它的那次构建，升级后第一次启动仍会要求输入一次登录密码；之后 Rmask 以同一密钥重写条目（删除再写入，不弹窗），不再询问。正式分发需要 Developer ID 签名与公证。
- 映射库在 App 运行期间解密驻留内存（用于值→占位符复用和还原）。
- Agent 把值移到另一种格式时（如 YAML → JSON），包含引号/反斜杠/空格的值可能需要人工调整转义，界面会标出这类条目。
- `kind-changed` 等情况不会自动修复，需要用户把占位符改回原样。
- 仅支持 macOS；Core 本身跨平台。

## 未来：模型与 MCP

- **主防线已转向出站 LLM 网关**：MCP Server 只能在工具入口脱敏，挡不住 Agent 通过读文件、执行终端命令或已有上下文拿到的明文。网关在明文随 LLM 请求出站的那一刻统一拦截。网关只负责 LLM 这一个出口，Agent 自己发起的其他网络请求（例如终端里的 `curl`）仍需要公司出站策略来管控。详见 [docs/gateway-plan.md](docs/gateway-plan.md)。
- **网关后续演进**：
  - V1：KMS 或 Vault Transit 托管密钥、可选的 PG 存储、OIDC 与管理 API；
  - V2：Gemini / Bedrock / Vertex 等更多协议，以及与协议无关的 `/v1/mask` 和 `/v1/restore`（同样受还原权限约束）。
- **模型接入**：实现 `detect.Detector` 即可；模型只返回位置与置信度，替换与还原仍由 engine 完成。检测器报错时整体失败，不会降级为「未脱敏输出」。模型应默认在本地运行；若接入远程或用户自建的模型服务，需要明确该服务是可信边界，且不应把原文默认发往远程。
- **MCP Server**：不再作为主路径。如果以后要做，可以直接引用 `rmask/core`（`engine` + `vault`，使用 `vault.StaticKey` 或自定义 `KeyProvider`），并且仍需满足以下要求：映射库不通过任何工具暴露给 Agent；还原在可信执行层完成，不把明文返回给 Agent。本期未实现。

## 贡献

参见 [CONTRIBUTING.md](CONTRIBUTING.md)（英文）。项目规则与验收要求见 [AGENTS.md](AGENTS.md) 和 [docs/engineering-standards.md](docs/engineering-standards.md)。

## 安全问题反馈

请通过 GitHub 的私密漏洞报告提交，不要在公开 issue 中贴出真实密钥。详见 [SECURITY.md](SECURITY.md)（英文）。

## 许可证

Rmask 以 [MIT 许可证](LICENSE) 发布。

## 致谢

脱敏规则的一部分移植自 [yetone/magpie](https://github.com/yetone/magpie) `internal/redact`（MIT，见 [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE)，移植文件头部有注明）。直接移植与重新设计的部分见上文「架构」中的「对 Magpie 的复用与重新设计」。
