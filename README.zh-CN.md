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

Rmask 是一个 Local-first 的敏感信息脱敏工具。内容交给 AI 之前，Rmask 把密码、Token、API Key 和个人信息换成占位符；AI 的回复回来之后，Rmask 按占位符把原值放回去，AI 对其他内容的修改原样保留。模型始终看不到原值。

Rmask 提供的是**脱敏能力**：一个检测、脱敏、还原引擎，一个面向 LLM 协议的可复用脱敏库，一个在本机运行的脱敏服务，以及 macOS App（Windows 暂不支持）。Rmask 不为其他公司的网关开发插件；想在自己的网关里使用 Rmask 的团队，可以直接引用这个库，或者把本地服务（或独立部署的服务）放在网关前面，自己选择接入方式。

## 三种用法

| 用法 | 适合谁 | 怎么接入 |
|---|---|---|
| **macOS App**（`app/`） | 个人开发者 | 手动「粘贴脱敏 / 粘贴还原」；也可以在 App 里打开内置的本地代理（默认关闭） |
| **本地服务** `rmask serve`（`local/`） | 使用 Claude Code、Codex 或 Anthropic / OpenAI SDK 的开发者 | 把 `ANTHROPIC_BASE_URL` / `OPENAI_BASE_URL` 指向 `http://127.0.0.1:8787`，请求在发出前脱敏，回答还原后交回客户端 |
| **库** `rmask/llm`（`llm/`） | 需要把脱敏放进自己程序或网关的集成方 | 在自己的代码里调用过滤事务 `filter.Begin` → 转发 → 还原；或者不写代码，把本地服务放在自己的网关前面 |

另外，`gateway/` 是建在 `rmask/llm` 之上的**多租户参考部署**：虚拟 Key 鉴权、YAML 配置、Redis 存储、按租户托管上游凭据，支持 Anthropic Messages、OpenAI Chat Completions 和 OpenAI Responses。它展示了企业部署怎样使用这个库，设计、安全模型与实现状态见 [docs/gateway-plan.md](docs/gateway-plan.md)。

四者共用 `core/`（检测、脱敏、还原和加密映射库，仅标准库）与占位符契约 `RMASK_<KIND>_<id>`。

## 工作原理

App 的手动流程：

```
Paste → Mask → Copy → AI Agent → Paste → Restore
```

1. **脱敏**：粘贴配置、代码或日志，密码、Token、API Key 等被换成 `RMASK_<KIND>_<id>` 形式的占位符；复制时，占位符与原值的映射才写入本机的加密映射库。
2. **交给 Agent**：把结果交给 AI Agent，Agent 只看到占位符。
3. **还原**：把 Agent 的回复粘回来，Rmask 按占位符把原值放回去，Agent 对其他内容的修改原样保留。

本地服务与本地代理的流程：

```
LLM 客户端 → 127.0.0.1:8787（脱敏 → 映射先落盘 → 转发）→ Anthropic / OpenAI → 还原 → LLM 客户端
```

客户端发出的请求在本机按协议解码，文本字段中的敏感值换成占位符，映射加密写入本机后才转发给上游；上游的回答（包括流式输出）按块还原后交回客户端。客户端自己的 API Key 原样转交，Rmask 不保存。

## 功能

- 检测厂商凭据格式、以敏感名称命名的字段、URL 中的密码，以及个人信息（手机号与电话、邮箱、身份证号、美国 SSN、护照号、银行卡号）；像随机串的值只作为建议提示。
- 占位符格式为 `RMASK_<KIND>_<id>`，只含字母数字下划线；只替换值本身，引号、缩进、注释、空白原样保留。
- 还原只认精确的占位符，保留 Agent 的其他修改；无法还原的占位符逐条说明原因，不猜测。
- 失败安全（fail closed）：检测器报错或自检不通过时，App 没有输出，也不复制；本地服务拒绝请求，不向上游发送任何内容。
- App 的加密本地映射库（AES-256-GCM），密钥存于 macOS 登录钥匙串；可在设置中选择保留数量。
- 可配置的检测策略：每类值的处理方式、「总是脱敏」的词、「从不脱敏」的值、自定义规则。App 的本地代理使用同一套策略。
- 复制还原结果时带 Concealed 标记，默认 60 秒后清除剪贴板。
- 本地服务支持 Anthropic Messages（含 `count_tokens`）、OpenAI Chat Completions、OpenAI Responses，流式和非流式都支持；tool 参数中的 JSON 按逻辑值脱敏和还原。
- 所有处理在本机完成。App 自身没有统计、不加载远程资源；只有在用户打开本地代理之后，App 才会在回环地址上监听，并把脱敏后的请求转发给配置的上游。
- 界面与原生菜单支持中文 / English。

## 安装（从源码构建）

目前没有预编译的发布版本（暂无 Release），需要从源码构建。要求（来自各模块的 `go.mod`、`app/wails.json`、`app/build/darwin/Info.plist`、`Makefile`）：

- macOS。应用声明的最低系统版本为 11.0（`LSMinimumSystemVersion`）；`core/`、`llm/`、`local/` 本身不依赖 macOS，App 仅支持 macOS。本地服务目前只在 macOS 上运行和验证过。
- Go：`core/`、`llm/`、`local/`、`gateway/` 声明 1.24，`app/` 声明 1.26.0。
- 只构建本地服务时只需要 Go。构建 App 还需要：
  - Node.js 与 npm：前端使用 Vite 7 和 TypeScript；`wails build` 会按 `app/wails.json` 自动执行 `npm install` 与 `npm run build`。
  - Wails CLI v2：`app/go.mod` 引用 Wails v2.17.1。`Makefile` 默认使用 `$(go env GOPATH)/bin/wails`，可用 `make WAILS=/path/to/wails …` 指定其他位置。
  - C 工具链：密钥通过 cgo 调用 Security.framework 存取，需要能编译 cgo（例如 Xcode 命令行工具）。

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask
make app          # 测试通过后构建 app/build/bin/Rmask.app（universal）
make local        # 构建本地服务 local/build/rmask
```

## 使用

### macOS App：粘贴脱敏与还原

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
4. **映射库**（⌘3）、**本地代理**（⌘4）与**设置**（⌘,）从菜单打开，Esc 或「返回」回到主界面。映射库只显示提示 `sk-•••• (48)`，可删除单条、某次脱敏或清空，删除前明确提示「相关内容将无法还原」。
5. **语言**：界面与原生菜单支持中文 / English，在设置中切换或「跟随系统」，保存在 `settings.json`；占位符格式不受语言影响。

### macOS App：内置本地代理

「本地代理」页（⌘4）里有一个开关，**默认关闭**。打开后，App 在 `127.0.0.1:<端口>` 上监听（端口默认 8787，可在 1024–65535 之间修改），行为与下面的 `rmask serve` 相同，区别在于：

- 使用 App 里设置的检测策略。策略读不出时代理不启动，不以默认策略代替；在设置里改了规则，正在运行的代理会自动重启并换用新规则；新规则削弱了凭据脱敏（例如某个「从不脱敏」的值会被凭据规则命中）时，代理停止运行。
- 上游固定为 `https://api.anthropic.com` 与 `https://api.openai.com`，界面上不能修改。
- 数据放在 App 数据目录下的 `local/`；正式版的密钥加密密钥（KEK）存在钥匙串条目 `local-kek-v1` 中（见「本地映射存储」）。
- 页面显示监听地址、可复制的环境变量，以及自 App 启动以来的计数（请求数、已转发并还原数、被拒绝或失败数、脱敏的值、还原和未找到的占位符），只有数目。
- 开关状态和端口保存在 `settings.json`；开着的代理会随 App 一起启动，退出 App 时停止。
- 启动失败时（端口被占用、钥匙串拒绝访问、数据目录被另一实例占用、映射日志损坏等），页面显示原因，代理保持关闭，数据文件保持原样。

App 和 `rmask serve` 默认都用 8787 端口，同时运行时需要给其中一个换端口。两者的数据目录不同，映射互不相通。

### 本地服务：`rmask serve`

```bash
make local                      # 构建 local/build/rmask
local/build/rmask serve         # 默认监听 127.0.0.1:8787
eval "$(local/build/rmask env)" # 在另一个终端中设置下面两个环境变量
```

`rmask env` 输出：

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export OPENAI_BASE_URL=http://127.0.0.1:8787/v1
```

设置之后，读取这两个变量的客户端（Claude Code、Codex、Anthropic / OpenAI SDK 等）就会把请求发给本地服务。**注意：真实 Claude Code、Codex 和 SDK 经过本地服务的运行尚未验证**，见「已验证」与「已知限制」。

- **端点**：只接受 `POST /v1/messages`、`/v1/messages/count_tokens`、`/v1/chat/completions`、`/v1/responses`，其余路径返回 404，不转发。Anthropic 端点上的 `?beta=true`（Anthropic SDK 的 beta 客户端会带上）原样转发；其他 query 返回 400。
- **凭据**：客户端自己的 `x-api-key` 或 `Authorization`（包括 Bearer Token）原样转给上游，不写日志、审计或磁盘。客户端没有带凭据时照常转发，由上游返回 401。
- **只接受本机请求**：默认只监听回环地址；`Host` 不是 `localhost` 或回环 IP 的请求、带 `Origin` 头的请求（浏览器发起的跨站请求）返回 403。
- **还原**：默认还原正文和 tool 参数中的占位符；`--deny-restore-tool NAME`（可重复）让指定工具的参数保持脱敏状态。
- **不可扫描的媒体**（图片、PDF 等）：默认原样转发并计数；`--reject-unscanned-media` 改为拒绝。
- **检测策略**：`rmask serve` 使用内置的默认策略，目前没有命令行参数指定自定义策略。
- **其他参数**：`--listen ADDR`、`--data-dir DIR`、`--anthropic-upstream URL`、`--openai-upstream URL`（https，或回环地址上的 http；不带 `/v1`）、`--audit FILE|-`（每个请求一行不含原值的 JSON）、`--allow-non-loopback`（允许监听非回环地址：任何能访问该端口的人都能使用服务并拿到还原结果）。
- **数据目录**：默认是 `os.UserConfigDir()/rmask-local`（macOS 上为 `~/Library/Application Support/rmask-local`），与 App 的数据目录分开；同一个数据目录同时只能由一个进程使用。
- 按 Ctrl-C 或发送 SIGTERM 停止，进行中的请求最多等待 10 秒。

### 集成到自己的程序或网关

不想在本机跑服务、需要把脱敏放进自己的程序或网关时，有两种方式：

1. **引用库 `rmask/llm`**（Go，仅依赖标准库与 `rmask/core`）。核心是 `llm/filter` 的过滤事务：`Begin` 完成解码、脱敏、映射提交和复检，返回事务之后才能转发；之后按上游状态码还原响应，最后 `Close`。鉴权、路由、上游凭据和错误格式都由调用方负责，过滤器不发任何网络请求：

   ```go
   txn, rej := f.Begin(ctx, filter.Request{
       Principal: principal, // 来自你自己的鉴权，不得取自请求体
       Settings:  settings,  // 密钥环、检测策略、还原规则、上限
       Route:     filter.Route{ID: "anthropic", Memo: memo},
       Method: r.Method, URL: r.URL, Header: r.Header,
       ContentLength: r.ContentLength, Body: r.Body,
   })
   if rej != nil {
       // 以 rej.Status / rej.Code 应答；请求的任何部分都不得转发
       return
   }
   defer txn.Close()
   // 在 txn.Context() 下把 txn.Body() 连同 txn.Header() 发给上游，凭据由你添加
   if !txn.UpstreamStatus(res.StatusCode) {
       // 转发 filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
   }
   out, rej := txn.RestoreBody(res.Header, res.Body) // SSE 用 txn.RestoreStream
   ```

   完整的契约（fail closed、作用域与身份、存储接口与契约测试、继承的安全边界）见 [docs/integration.md](docs/integration.md)。`local/` 和 `gateway/` 是两个可以对照的调用方。

2. **把服务放在网关前面**：不改代码，把本地服务（或自己部署的 `rmask serve` / `rmask-gateway`）作为客户端与网关之间的一跳。注意 `rmask serve` 只处理上面四个端点、默认只接受回环请求，客户端凭据原样转交给配置的上游。

### 多租户参考部署：`gateway/`

```bash
make gateway      # 构建 gateway/build/rmask-gateway
```

运行时 Redis 必须 ≥ 7.4，并配置 `maxmemory-policy noeviction` 和 `appendonly yes`，否则网关拒绝启动；只有显式配置 `storage.backend: memory` 才会使用内存存储，重启后映射全部丢失。网关默认监听 `127.0.0.1:8080`，只提供明文 HTTP，生产环境需要在前面部署 TLS 终止，并隔离网段。配置与安全模型见 [docs/gateway-plan.md](docs/gateway-plan.md)。

## 安全边界

- 所有处理在本机完成，没有统计、没有远程资源（App 构建产物带 `default-src 'self'` CSP）。
- **App 的网络活动只有本地代理**：代理关闭（默认）时，App 不监听任何端口，也不发起网络请求；用户打开代理后，App 在 `127.0.0.1:<端口>` 上监听，并把脱敏后的请求转发给配置的上游（`https://api.anthropic.com`、`https://api.openai.com`）。
- 日志级别为 Error，且不记录任何文本或值；本地服务的日志和审计只有计数与固定原因码。
- 脱敏结果与还原结果在界面上明确区分（绿色占位符 / 红框与红色复制按钮）；还原值默认隐藏，Go 侧只在点击显示或复制时才把值交给界面。
- 复制还原结果时：标记 `org.nspasteboard.ConcealedType` 等类型（主流剪贴板管理器会跳过），默认 60 秒后清除剪贴板（若其间未复制其他内容）；退出 App 时也会清除。
- 预览阶段生成的占位符只存在于内存，复制时才落库。

**检测边界（重要）**：规则无法识别所有敏感信息。没有字段名的短密码、姓名、住址、其他业务数据、内网主机名、公司代号等默认不会检测；没有字段名、格式又不特定的号码（如无分隔的座机号、校验位错误的卡号）也不会检测。请在分享前检查结果，必要时 ⌘M 手动脱敏。

**本地服务与本地代理的边界**：

- **只保护发到代理的流量**。客户端没有走代理的请求、Agent 自己发起的其他网络请求（例如终端里的 `curl`）、发往其他服务的内容都不受保护。
- **未知字段一律拒绝**：请求里出现协议白名单之外的字段或块类型时返回 400，不转发。客户端升级后新增的字段会被拒绝，需要更新白名单后才能使用。上游新增的响应事件类型会以脱敏状态原样交给客户端，不会被还原。
- **未知端点返回 404**，不转发、不透传。
- **客户端凭据只透传，从不保存**：已发送文本记录用「路由 + 上游地址 + 凭据的带密钥 HMAC」区分上游账号，凭据本身不落盘。
- **本地映射与 App 的 `vault.bin` 互不相通**：代理产生的占位符不能在 App 的「还原」页还原，映射库里的映射也不被代理使用。
- **不可扫描的媒体**默认原样转发（图片或 PDF 里的密钥会到达上游），可用 `--reject-unscanned-media` 拒绝。
- **已发送文本按原样重发**：为了让 Prompt Cache 命中，同一作用域、同一上游账号内已经发出过的文本节点，再次出现时按当时的样子重发；当时以明文发出、后来才被识别的值会继续以明文发往**同一个**上游。
- **短值回流**：还原给客户端的短值（不足 8 字节、或不够独特）作为历史随下一轮请求发出时，如果规则识别不到，会以明文发往上游。
- 这几条与网关相同，详见 [docs/gateway-plan.md §2.4](docs/gateway-plan.md#24-已知安全边界)。
- `rmask serve` 的 KEK 存在数据目录的 `kek.key` 中，能读取该目录的人就能解密其中的映射；App 正式版的 KEK 在钥匙串里。
- `--allow-non-loopback` 让任何能访问该端口的人都能使用服务并拿到还原结果，只在可信网络中使用。

## 本地映射存储

App 的映射库：

- `~/Library/Application Support/Rmask/vault.bin`：`RMV1` + nonce + AES-256-GCM 密文（AAD 绑定版本），目录 0700、文件 0600，临时文件 + fsync + rename 原子写入；写入失败时内存状态回滚。
- 密钥 32 字节随机，存于登录钥匙串：service `dev.rmask.vault`，account `vault-key-v1` 为映射库密钥，account `local-kek-v1` 为本地代理的 KEK，两个条目互不替代。条目允许以你身份运行的程序无提示读取，App 更新或重新构建后不会要求输入登录密码。库文件存在但密钥缺失/不匹配时**不会覆盖**，App 提示重试或「新建」（旧文件改名保留）；「新建映射库」只删除映射库密钥，不动本地代理的 KEK。
- 无法打开的旧文件：「新建映射库」或「重置规则」会把无法读取的 `vault.bin` / `policy.bin` 改名为 `*.unreadable-<时间>` 保留，不会自动删除。设置里可以查看这些文件的个数和大小并手动删除；删除后无法恢复，对应的占位符将永远无法还原。
- 不持久化：粘贴的原文、Agent 回复、还原结果。`settings.json` 只有剪贴板清除时长、界面语言、本地代理开关 `proxyEnabled` 与端口 `proxyPort`，不含任何密钥或规则。
- **检测策略** `policy.bin`（与 `vault.bin` 同目录）：每类值的处理方式（脱敏 / 仅建议 / 关闭）、「总是脱敏」的词、「从不脱敏」的值、自定义规则。这些词表本身可能就是敏感值，所以不放进 `settings.json`，而是单独加密：`RMP1` + nonce + AES-256-GCM 密文（AAD 绑定版本），密钥由映射库的 32 字节密钥经 HMAC-SHA256 派生（域分离，不直接复用），同样原子写入、0600。密码、API Key、Token、Secret、私钥这 5 类凭据不能关闭；词与规则有长度和数量上限，校验失败的错误信息不含任何词或规则内容。文件不存在时使用默认策略（全部脱敏、启发式建议开启）。**文件损坏或密钥不匹配时 fail closed**：脱敏、预览、复制一律拒绝，本地代理也不启动，状态里给出固定的 `policyError`，文件原样保留；只有用户在设置里选择「重置」才把它改名为 `policy.bin.unreadable-<时间>` 并从默认策略重新开始（丢了「总是脱敏」的词意味着泄露，所以绝不自动重建）。「新建映射库」会换掉密钥，同时把旧的 `policy.bin` 一并改名保留。
- **保留策略**：新库默认目标 2000 条，设置中可选 200 / 2000 / 200000（上限 200000）；按最近使用淘汰；**最近一次复制所涉及的映射永不被淘汰**，所以一次脱敏的值比目标还多时也能完整还原（此时库会暂时超过目标）。目标保存在 `vault.bin` 中，已有的库保持原来的目标，在设置中选择后才改变。库里已有的值按长度分组、用滚动哈希一次扫描文本查找，预览耗时随文本长度和不同长度的个数增长，基本不随条数增长；但每次复制都要重写整个库文件。实测 200000 条时库文件约 36 MB，复制一次约 0.3 秒，预览 7 KB / 100 KB / 1 MB 文本约 0.06 / 0.14 / 0.9 秒。被淘汰的数量会在复制后的提示中说明。

本地服务与 App 本地代理的数据目录（`rmask serve` 默认 `~/Library/Application Support/rmask-local`；App 为 `<App 数据目录>/local/`）。目录 0700，文件 0600，不含明文：

| 文件 | 内容 |
|---|---|
| `lock` | 单实例锁，服务运行期间持有；另一个进程打开同一目录会被拒绝 |
| `keys.json` | 由 KEK 包装的 HMAC 根密钥与数据密钥（`rmask-local-keys-v1`） |
| `mappings.journal` | 追加写的映射日志：`RMASKJ1\n` + 记录（长度 + CRC-32C + 一条变更的 JSON），只含密文、盲索引、占位符 id 和时间。新增或淘汰映射的提交先 fsync 再转发；启动时回放，撕裂的尾部被截断，其他损坏拒绝启动且不改动文件；超过 32 MiB 后按当前状态重写 |
| `sent.bin` | 已发送文本记录：`RMASKS1\n` + nonce + AES-256-GCM 密文，每 30 秒（有变化时）和关闭时保存；读不出就忽略 |
| `kek.key` | 32 字节 KEK，仅 `rmask serve` 与 App 开发版；App 正式版的 KEK 在钥匙串条目 `local-kek-v1` |

本地服务只有一个用户，映射按会话信号（例如 `X-Rmask-Session` 请求头）收窄作用域；每个作用域默认最多 200000 条，最后一次使用 21 天后过期。密钥材料缺失而映射仍在、或 KEK 打不开密钥材料时，服务拒绝启动，不新建密钥、不改动任何文件。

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
- **LLM 请求**（`llm/`）：在上面的引擎之上，按协议把请求体解码为「逻辑值」（解开 JSON 转义，tool 参数里嵌套的 JSON 递归解开）后再检测；同一作用域内同一个值始终得到同一个占位符（带密钥的 HMAC 生成确定性 id），以便 Prompt Cache 命中；流式回答用最多缓冲 47 字节的有界还原器逐段还原，tool 参数完整缓冲后再还原。

## 架构

```
core/                      rmask/core（Go 1.24，仅标准库）
  detect/   Detector 接口 + 规则检测器 + 熵启发式检测器（只返回位置，不改文本）
  engine/   Analyze（脱敏 + 自检）、Restore、Redact（日志清洗）、占位符格式；两阶段计划与有界流式还原
  vault/    AES-256-GCM 加密的单文件映射库，KeyProvider 接口，保留策略
  policy/   检测策略（按类别动作、总是脱敏的词、从不脱敏的值、自定义规则）+ 加密存储
llm/                       rmask/llm（Go 1.24，仅标准库 + rmask/core）：可复用的 LLM 协议脱敏层
  protocol/   三种协议的 Adapter：字段白名单、逻辑值解码、按块的流式还原
  filter/     过滤事务：Begin（解码 → 作用域 → 脱敏 → 提交 → 复检）→ Txn（转发所需内容、还原、Close）；CheckPolicy
  store/      Store / SentStore 接口、内存实现与持久化钩子；storetest/ 是所有存储实现共用的契约测试
  identity/ authz/ keys/ known/ audit/ httpshell/   身份与作用域、还原授权、密钥派生、已知值匹配器、无明文审计、错误信封与 SSE 写出
local/                     rmask/local（Go 1.24，仅标准库 + core + llm）：可嵌入的本地服务
  service.go handler.go keys.go stats.go   Options/New/Start/Serve/Shutdown/Stats；回环与 Host/Origin 检查；凭据透传
  internal/filestore/  追加日志存储（实现 llm/store 的接口）
  cmd/rmask/           CLI：rmask serve、rmask env
app/                       rmask/app（Wails v2.17）
  app.go            UI 调用的 API；预览占位符缓存；剪贴板自动清除
  proxy.go          内嵌本地代理（rmask/local）的启停、端口、规则变化后重启、固定错误码
  menu.go           原生菜单（按界面语言重建）；locale_darwin.go 读取系统首选语言
  keychain_darwin.go  映射库密钥与本地代理 KEK 存 macOS Keychain（cgo / Security.framework）
  clipboard_darwin.go NSPasteboard，还原结果带 Concealed/Transient 标记
  devkey.go         仅 -tags rmaskdev：映射库密钥存 Rmask-dev/dev.key，代理 KEK 存 Rmask-dev/local/kek.key
  frontend/         React + TypeScript，无运行时远程资源，构建时注入严格 CSP；ProxyView.tsx 为本地代理页；i18n.tsx 为中英文文案
gateway/                   rmask/gateway（Go 1.24；依赖 go-redis、yaml.v3）：llm 之上的多租户参考部署
  cmd/rmask-gateway/      进程入口：加载配置、Redis 部署预检、HTTP 服务（默认监听 127.0.0.1:8080）
  internal/proxy/         虚拟 Key 鉴权 → 租户 → 路由 → filter.Begin → 带租户凭据转发 → 还原 → 审计
  internal/redisstore/    llm/store 接口的 Redis 实现（Lua 原子提交）
  internal/authn/ config/ 虚拟 Key 鉴权、YAML 配置
```

依赖方向自下而上：`core` ← `llm` ← `local` / `gateway`；`app` 引用 `core`、`llm`、`local`，不引用 `gateway`。

**设计原则：检测器负责识别，确定性程序负责脱敏和还原。** `detect.Detector` 只返回 `Finding{Start, End, Kind, Confidence, …}`；替换、去重、占位符分配、还原全部在 `engine` 中确定性完成。未来的 Decision Model / 本地模型只需实现同一个接口，无法直接改写原文。

### 技术选型

| 选项 | 结论 |
|---|---|
| **Go Core** | Magpie 本身是 Go，规则与校验逻辑可直接移植；单一静态二进制，适合本地服务与 CLI；标准库自带 AES-GCM / crypto/rand。 |
| **Wails v2**（而非 Electron） | 使用系统 WKWebView，包体约 17 MB（universal），后端与 Core 同语言、进程内调用，界面与后端之间没有本地 HTTP 端口（本地代理是单独的、默认关闭的功能）；支持原生菜单、隐藏式标题栏、毛玻璃侧栏。 |
| **单文件加密存储**（而非 SQLite） | App 的映射是 KV，一个原子写入的加密文件足够；无额外依赖、无服务，整个文件（包括占位符和字段名）都在密文里。 |
| **追加日志**（本地服务） | 每次请求只追加少量变更，先 fsync 再转发；不需要每次重写整个文件，也不引入嵌入式数据库。 |
| **Keychain**（cgo 直接调用 Security.framework） | 不经过 `security` 命令行（避免密钥出现在进程参数里）。 |

### 对 Magpie 的复用与重新设计

参考 [yetone/magpie](https://github.com/yetone/magpie) `internal/redact`（MIT，见 `third_party/MAGPIE_LICENSE`，移植文件头部有注明）。

- **直接移植**：厂商凭据格式表（sk-、ghp_、glpat-、AIza、xox、Stripe、AWS、PEM、JWT、Cloudflare 等）、URL userinfo 密码规则与 `hiddenInURL`、`notASlug`/`notAVariable` 等误报防护、密钥字段名词表与 `sort_key`/`public_key` 等例外、中日韩「密码：」类规则、评测用例的一部分（见 `core/engine/corpus_test.go`）。
- **重新设计**：
  - **字段值解析**：Magpie 用一个正则匹配「名字 + 值」，值字符集固定，`"p@ss w0rd;$x"` 这类值会被截断、部分泄漏。Rmask 先找字段名，再按引号/转义规则解析值（JSON 转义字符串、YAML、.env、TOML、XML、CLI 参数、HTTP 头、K8s `name/value`、连接串）。
  - **占位符**：Magpie 为网关设计 `{{KIND_hash}}`（HMAC 确定性、内存保存）。Rmask 用 `RMASK_<KIND>_<id>`：App 中为随机 id、存入加密库，LLM 层为作用域内带密钥的确定性 id、加密后存入存储；只含字母数字下划线，在 YAML/JSON/.env/Shell/URL/模板引擎/Markdown 中都安全；id 必含数字，避免两个占位符粘连时被误解析（模糊测试发现的问题）。
  - **无全局状态**：Magpie 的 redact 包有全局映射表；Rmask Core 通过 `Mappings`/`Source` 接口取映射，可同时服务多个调用方。
  - **LLM 协议相关能力**（流式还原、tool 参数 JSON、按作用域的映射存储、已发送文本记录）在 `llm/` 中自行实现，没有移植 Magpie 的代码；其中已发送文本记录借鉴了 Magpie 的思路（源码注释中注明）。个人信息检测为 Rmask 自行实现（`core/detect/pii.go`），未移植 Magpie 的 PII 部分。

`docs/` 下的文档为中文：[docs/architecture.md](docs/architecture.md)（模块归属）、[docs/engineering-standards.md](docs/engineering-standards.md)（工程规范）、[docs/integration.md](docs/integration.md)（集成指南）、[docs/gateway-plan.md](docs/gateway-plan.md)（网关设计）。

## 已验证

以下结果来自本机运行，没有 CI。

- `core`：检测语料（.env / YAML / JSON / 转义 JSON / Python / JS / Go / curl / HTTP 头 / 日志 / 中文 / PEM / XML / TOML / 连接串 / 厂商 token / 中英文个人信息，以及一组不应脱敏的样本（含时间戳、雪花 ID、订单号、IP、`git@host:repo`、`pkg@版本`）：git SHA、sha256、UUID、版本号、`max_tokens`、占位示例等），每例都校验往返还原逐字节一致；重复值、跨文本已知值、忽略/手动、建议、已有占位符、占位符唯一性、检测器失败、越界结果、映射不一致触发安全检查、重叠合并、还原容错与问题报告、库加密/重开/错误密钥/保留策略/删除/清空/写失败回滚。`FuzzRoundTrip` 约 50 万次执行无失败。
- 打包后的 App（真实 Keychain，本地代理加入之前）：脱敏复制 → 完全退出 → 重新启动 → 粘贴修改过字段名并新增行的回复 → 7 个占位符全部还原，与预期逐字节一致；`vault.bin` 中搜不到任何原值、占位符或字段名；还原后的剪贴板带 Concealed 标记，60 秒后被清空；运行中进程无任何网络 socket。这次检查早于本地代理；加入代理之后，「代理关闭时没有网络 socket」**尚未用打包版重新测量**。
- `gateway`（Phase 0，本机，Redis 8.0.1）：`make test-gateway`（`go test -race`）通过。覆盖的内容包括：
  - 三种协议的 mock 上游往返（流式和非流式）；
  - 逻辑值一致与双层转义；
  - 块级工具授权，包括 `response.failed` / `response.incomplete` 的收尾副本；
  - Responses 续接归属；
  - 6 个网关实例共享同一个 Redis 作用域时收敛为同一个映射；
  - 单请求复用 640 个历史值；
  - 长流式请求期间 lease 防止映射被淘汰；
  - 应答丢失注入与 Redis 进程重启；
  - 审计与存储中不含明文。

  20 万条映射的作用域实测数据见 [docs/gateway-plan.md §8.3](docs/gateway-plan.md#83-本机实测20-万条作用域真实-redis-8)。

- **2026-12-17，拆出 `llm/`、新增 `local/` 与 App 本地代理之后**（本机 macOS）：
  - `cd core && go test -race ./...`、`cd llm && go test -race ./...`、`cd local && go test -race ./...` 通过；`make test-gateway`（Redis 8.0.1）通过，网关测试数从拆分前的 178 个变为 182 个，原有测试全部保留，新增 4 个；`make test`（core + app + 带 `rmaskdev` 标签的 app）通过，app 的两种构建在 `go test -race` 下也通过；`cd app/frontend && npx tsc --noEmit` 通过；`go vet` 对 llm、local、gateway、app 无告警。
  - `make fuzz-stream` 60 秒（约 1295 万次执行）无失败；20 万条映射压测重跑：冷缓存首请求约 1.2 秒，热缓存 p50 2.07 ms。
  - 用 `make local` 构建的 `rmask` 对本机 mock 上游手工冒烟：上游只看到占位符，客户端拿到还原后的文本（流式和非流式）；伪造的 `Host` 返回 403；`/v1/models` 返回 404；在数据目录中 grep 不到植入的种子密钥和客户端凭据；重启进程后，上一次运行产生的占位符仍能还原。
  - `make app` 构建出 universal `Rmask.app`（没有启动这个正式构建）；开发版用 `make dev` + 浏览器访问 `localhost:34115` 检查了本地代理页（中文界面）：打开开关后在 `127.0.0.1:8787` 上监听，计数随请求更新，端口被占用时显示错误，换端口后错误消失。
- **尚未验证**：启动正式构建的 App；真实钥匙串条目 `local-kek-v1`；原生窗口中的点击；英文界面；真实的 Anthropic / OpenAI 流量；真实 Claude Code / Codex / SDK 经过本地服务或网关的运行（`TestSDKReplay` 因本机没有 Python SDK 而跳过）；extended thinking 的逐模型支持矩阵；Redis 主从切换故障注入；8192 复用上限压测；打包版在代理关闭时「没有网络 socket」的重新测量。

## 开发

`make dev` 以 `-tags rmaskdev` 运行：使用独立的 `Rmask-dev` 数据目录，从不访问 Keychain 和正式库（否则每次重新编译都会因签名变化触发钥匙串授权弹窗）。映射库密钥存在 `Rmask-dev/dev.key`，本地代理的 KEK 存在 `Rmask-dev/local/kek.key`，重启后可以继续使用；这些文件与数据放在同一目录，开发数据因此不受加密保护，只用于开发。从旧版本（进程内随机密钥）升级后，第一次启动还需要新建一次映射库。浏览器访问 `http://localhost:34115` 可调试同一套后端。

常用命令（见 `Makefile`）：

- `make test`：core 与 app 的 Go 测试，其中包含带 `rmaskdev` 标签的 app 测试（不含前端类型检查）。
- `cd app/frontend && npx tsc --noEmit`：前端类型检查（首次需要先在 `app/frontend` 下 `npm install`；`make app` 构建时也会执行）。
- `make fuzz`：脱敏/还原往返模糊测试 60 秒。
- `make dev`：见上。
- `make app`：先跑 `make test`，再构建 universal `Rmask.app`。
- `make test-llm`：`llm/` 的测试（`go test -race`，不需要 Redis）。
- `make test-local`：`local/` 的测试（`go test -race`，只用临时目录和 httptest 模拟上游，不联网）。
- `make local`：构建 `local/build/rmask`。开发和手工验证时请加 `--data-dir <临时目录>`，不要使用默认数据目录，也不要指向 App 的 `Rmask/` 或 `Rmask-dev/`。
- `make test-gateway`：网关测试（`go test -race`），Redis 相关测试需要本机有 ≥ 7.4 的 `redis-server`；`make test` 不包含网关、`llm/`、`local/`。
- `make fuzz-stream`：有界流式还原模糊测试 60 秒。
- `make gateway`：构建 `gateway/build/rmask-gateway`。
- 20 万条压测：`cd gateway && RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`。

## 已知限制

- App 为 ad-hoc 签名，钥匙串按代码签名识别 App。旧版本写入的密钥条目只信任写入它的那次构建，升级后第一次启动仍会要求输入一次登录密码；之后 Rmask 以同一密钥重写条目（删除再写入，不弹窗），不再询问。正式分发需要 Developer ID 签名与公证。
- 映射库在 App 运行期间解密驻留内存（用于值→占位符复用和还原）。本地服务在内存中保存映射的密文，密钥在运行期间驻留内存，处理请求时按需解密。
- Agent 把值移到另一种格式时（如 YAML → JSON），包含引号/反斜杠/空格的值可能需要人工调整转义，界面会标出这类条目。
- `kind-changed` 等情况不会自动修复，需要用户把占位符改回原样。
- App 仅支持 macOS；Windows 暂不支持。
- 本地服务与本地代理：
  - 真实 Claude Code、Codex、Anthropic / OpenAI SDK 经过代理的运行**尚未验证**；Claude Code 订阅登录时的请求是否都落在上述四个端点内、字段是否都在白名单中，也未确认。
  - 客户端新版本新增的请求字段会被拒绝（400），需要更新 `llm/protocol` 的白名单。
  - extended thinking 带工具往返的逐模型支持矩阵还没有做。
  - `?beta=true` 只有本地服务接受；`rmask-gateway` 对任何 query 都返回 400。
  - `rmask serve` 没有自定义检测策略的参数；App 代理的上游不能在界面上修改。
  - 代理的占位符不能在 App 的「还原」页还原（映射不相通）。
- 库 `rmask/llm`：模块路径是 `rmask/llm` / `rmask/core`，不是可以 `go get` 的地址，目前需要克隆仓库并在自己的 `go.mod` 中用 `replace` 指向本地目录；还没有发布版本，API 可能变化。

## 未来

- **出站 LLM 调用是主防线**：MCP Server 只能在工具入口脱敏，挡不住 Agent 通过读文件、执行终端命令或已有上下文拿到的明文；在 LLM 请求出站时拦截，与内容从哪个入口进来无关。Rmask 只负责 LLM 这一个出口，Agent 自己发起的其他网络请求仍需要其他手段管控。
- **不做网关插件**：Rmask 不为 Envoy、Higress、Kong 等其他网关开发插件。集成方自行选择：引用 `rmask/llm`，或者把本地服务 / 自己部署的服务放在网关前面（见 [docs/integration.md](docs/integration.md)）。
- **Windows**：App 暂不支持 Windows，以后再考虑。
- **参考部署 `gateway/` 的后续设想**（未排期）：KMS 或 Vault Transit 托管密钥、可选的 PG 存储、OIDC 与管理 API；更多协议（Gemini / Bedrock / Vertex）。见 [docs/gateway-plan.md](docs/gateway-plan.md) 第 7 章。
- **模型接入**：实现 `detect.Detector` 即可；模型只返回位置与置信度，替换与还原仍由 engine 完成。检测器报错时整体失败，不会降级为「未脱敏输出」。模型应默认在本地运行；若接入远程或用户自建的模型服务，需要明确该服务是可信边界，且不应把原文默认发往远程。
- **MCP Server**：不作为主路径。如果以后要做，可以直接引用 `rmask/core`（`engine` + `vault`，使用 `vault.StaticKey` 或自定义 `KeyProvider`），并且仍需满足以下要求：映射库不通过任何工具暴露给 Agent；还原在可信执行层完成，不把明文返回给 Agent。目前未实现。

## 贡献

参见 [CONTRIBUTING.md](CONTRIBUTING.md)（英文）。项目规则与验收要求见 [AGENTS.md](AGENTS.md) 和 [docs/engineering-standards.md](docs/engineering-standards.md)。

## 安全问题反馈

请通过 GitHub 的私密漏洞报告提交，不要在公开 issue 中贴出真实密钥。详见 [SECURITY.md](SECURITY.md)（英文）。

## 许可证

Rmask 以 [MIT 许可证](LICENSE) 发布。

## 致谢

脱敏规则的一部分移植自 [yetone/magpie](https://github.com/yetone/magpie) `internal/redact`（MIT，见 [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE)，移植文件头部有注明）。直接移植与重新设计的部分见上文「架构」中的「对 Magpie 的复用与重新设计」。
