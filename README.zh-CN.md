<p align="center">
  <img src="app/build/appicon.png" alt="Rmask" width="112" height="112">
</p>

<h1 align="center">Rmask</h1>

<p align="center"><b>面向 AI 编程助手的 Local-first 敏感信息脱敏与无损还原工具。</b></p>

<p align="center">
  <a href="https://github.com/Handsomemikezzz/Rmask/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Handsomemikezzz/Rmask/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg"></a>
  <img alt="Platform: macOS" src="https://img.shields.io/badge/platform-macOS%2011%2B-lightgrey.svg">
  <img alt="Go: 1.24 (core) | 1.26 (app)" src="https://img.shields.io/badge/Go-1.24%20%7C%201.26-00ADD8.svg">
  <img alt="Local-first · Zero Telemetry" src="https://img.shields.io/badge/privacy-local--first%20%7C%20%E9%9B%B6%E9%81%A5%E6%B5%8B-2ea44f.svg">
</p>

<p align="center">
  <a href="README.md">English</a> · <b>简体中文</b>
</p>

<p align="center">
  <a href="#效果示例">效果示例</a> ·
  <a href="#界面预览">界面预览</a> ·
  <a href="#工作原理">工作原理</a> ·
  <a href="#安装从源码构建">安装</a> ·
  <a href="#安全模型">安全模型</a> ·
  <a href="#架构">架构</a>
</p>

---

Rmask 在内容离开本机发给 AI 之前，把密码、API Key、Token 与个人信息替换为确定性占位符；在 AI 回复返回后，按占位符无损还原原值，同时原样保留 AI 对其他内容的全部修改。**模型始终看不到你的真实密钥。**

## 效果示例

```env
# 1. 原始输入（虚构示例）
OPENAI_API_KEY=sk-proj-fakeDemoKey000000000000000000000000
GITHUB_TOKEN=ghp_0123456789abcdef0123456789abcdef0123
DATABASE_URL=postgres://admin:FakeDemoPass9876!@db.internal:5432/app
SUPPORT_EMAIL=alice@example.com
```

```env
# 2. AI 实际看到的内容（引号、缩进与注释原样保留）
OPENAI_API_KEY=RMASK_API_KEY_ahmn7cfk
GITHUB_TOKEN=RMASK_TOKEN_0424vmyc
DATABASE_URL=postgres://admin:RMASK_PASSWORD_yd3sdcsj@db.internal:5432/app
SUPPORT_EMAIL=RMASK_EMAIL_nmae1tkj
```

```yaml
# 3. AI 改写为 YAML 返回后，Rmask 仅还原占位符
openai_api_key: "sk-proj-fakeDemoKey000000000000000000000000"
github_token: "ghp_0123456789abcdef0123456789abcdef0123"
database_url: "postgres://admin:FakeDemoPass9876!@db.internal:5432/app"
support_email: "alice@example.com"
```

## 为什么选择 Rmask

- **失败安全（Fail Closed）**：检测器报错、自检不通过（`Restore(output) != Restore(input)` 或残留已脱敏值）、规则文件损坏或映射落盘失败时，App 不输出不复制，本地代理直接拒绝请求，绝不把明文放行给上游。
- **保护 Prompt 缓存命中率**：针对多轮对话做了四项保护——原地 JSON 字节补丁（不重排不重序列化）、作用域内确定性 HMAC 占位符、透传 `cache_control` / `prompt_cache_retention`（`prompt_cache_key` 替换为作用域固定假名），以及**已发送文本备忘（Sent-Text Memo）**按上次发出形态重放历史前缀。
- **日志、审计与统计零明文**：审计记录与 App 本地 SQLite 统计（`stats.db`）只存次数、内置类别（自定义规则折叠为 `OTHER`）和固定原因码，绝不记录密钥原值、占位符或自定义规则名。
- **一套零依赖核心，四种使用方式**：仅依赖 Go 标准库的 `rmask/core` 同时驱动 macOS 桌面端、独立 CLI 代理 `rmask serve`、可嵌入 Go 库 `rmask/llm` 和多租户 Redis 参考网关 `gateway/`。
- **100% Local-first**：零统计遥测、零远程资源（`default-src 'self'` CSP）。本地代理关闭（默认）时，桌面端不监听任何端口、不发起任何网络请求。

## 界面预览

| 统一工作台（自动识别脱敏 / 还原） | 内置本地代理（SQLite 历史统计与 SVG 趋势） |
| :---: | :---: |
| <img src="docs/assets/workbench-zh.png" alt="Rmask 工作台（中文）" width="100%"> | <img src="docs/assets/proxy-zh.png" alt="Rmask 本地代理（中文）" width="100%"> |
| 左右双栏实时对照：左侧高亮敏感项、支持选中手动脱敏（`⌘M`），右侧输出占位符并可点击切换保留/脱敏，粘贴含占位符文本自动切至还原（`⌘1` / `⌘2`）。 | 默认关闭，开启后监听 `127.0.0.1:8787`；提供「今日 / 近 7 天 / 近 30 天 / 全部」统计、纯 SVG 每日趋势图与可复制的客户端环境变量。 |

## 工作原理

```mermaid
flowchart LR
    subgraph Manual["手动工作台（macOS App）"]
        direction LR
        U1["粘贴文本"] --> M1["本机脱敏"] --> C1["复制并写入加密库"] --> AI1["AI Agent"] --> R1["粘贴并还原"]
    end

    subgraph Proxy["本地代理 / rmask serve（127.0.0.1:8787）"]
        direction LR
        CLI["LLM 客户端 / SDK"] --> F1["协议解码与脱敏"] --> J1["映射先落盘"] --> UP["Anthropic / OpenAI"] --> S1["流式还原"] --> CLI
    end
```

1. **手动工作台**：左侧粘贴配置、代码或日志，Rmask 实时高亮敏感值并预览 `RMASK_<KIND>_<id>` 占位符。**仅在点击复制时**才把映射写入钥匙串加密的本地库。把 AI 回复粘回后自动还原（真实值默认以 `•••` 隐藏，复制时写入 Concealed 标记并在 60 秒后自动清空剪贴板）。
2. **本地代理**：将 `ANTHROPIC_BASE_URL` 或 `OPENAI_BASE_URL` 指向 `http://127.0.0.1:8787`。请求按协议解码为逻辑值（含 tool 参数内嵌套 JSON），映射加密并 fsync 落盘**之后**才转发给上游，响应（含 SSE 流式输出）按块还原后返回客户端。客户端自己的 API Key 仅透传，不保存。

## 四种用法

| 用法 | 适用场景 | 接入方式 | 外部依赖 |
| --- | --- | --- | --- |
| **macOS App**（`app/`） | 个人开发者 | 手动粘贴脱敏/还原工作台、加密映射库、自定义规则、内置可选本地代理 | Wails v2（系统 WKWebView）、纯 Go SQLite（`stats.db`） |
| **本地服务** `rmask serve`（`local/`） | 终端 / SDK 工作流 | 启动 `rmask serve`，终端执行 `eval "$(local/build/rmask env)"` | 仅 Go 标准库 + `core` + `llm` |
| **Go 库** `rmask/llm`（`llm/`） | 集成进自研程序或网关 | 调用 `filter.Begin` → 转发 → `RestoreBody` / `RestoreStream` | 仅 Go 标准库 + `core` |
| **多租户参考网关**（`gateway/`） | 企业多租户参考部署 | YAML 配置、虚拟 Key 鉴权、按租户托管上游凭据、Redis Lua 原子提交 | Redis ≥ 7.4、`go-redis`、`yaml.v3` |

> **架构立场**：Rmask 提供可复用的**脱敏能力**，不为 Envoy、Higress、Kong 等其他网关开发插件。团队可自行引用 `rmask/llm`，或将 `rmask serve` / `rmask-gateway` 部署在自有网关前面。

## 安装（从源码构建）

当前暂无预编译 GitHub Release，请从源码构建。

**环境要求**

- **macOS 11+**（桌面端）。`core/`、`llm/`、`local/` 本身不依赖 macOS，但目前仅在 macOS 上完成运行验证。
- **Go 1.24+**（`core/`、`llm/`、`local/`、`gateway/`）；**Go 1.26.0**（`app/`）。
- **仅构建 `app/` 额外需要**：Node.js 与 npm（Vite 7 + TypeScript）、[Wails CLI v2](https://wails.io/)（`v2.17.1`），以及 Xcode 命令行工具（cgo 调用 macOS `Security.framework` 读写钥匙串）。

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask

make local        # 构建独立本地服务 → local/build/rmask（仅需 Go）
make app          # 测试通过后构建通用版 app/build/bin/Rmask.app
```

## 快速开始

### 1. macOS 桌面端

```bash
make app
open app/build/bin/Rmask.app
```

| 快捷键 | 功能 |
| --- | --- |
| `⌘1` / `⌘2` | 切换「脱敏 / 还原」模式（粘贴含 `RMASK_` 占位符内容自动进入还原） |
| `⌘M` | 手动脱敏左侧选中文本（全文所有出现处） |
| `⌘↵` | 复制结果（脱敏映射仅在复制时写入加密库） |
| `⌘3` / `⌘4` / `⌘,` | 打开「映射库 / 本地代理 / 规则与设置」 |

- 「本地代理」（`⌘4`）**默认关闭**。开启后监听 `127.0.0.1:8787`（支持 `1024–65535`），复用「规则与设置」中的检测策略，并在 `<appDataDir>/stats.db` 按天记录无明文计数（今日 / 近 7 天 / 近 30 天 / 全部）。
- 界面与原生菜单支持**简体中文 / English**（可在设置中切换或跟随系统）。

### 2. 独立本地代理 CLI（`rmask serve`）

```bash
make local
local/build/rmask serve --data-dir "$(mktemp -d)"   # 默认监听 127.0.0.1:8787
eval "$(local/build/rmask env)"                     # 在另一终端执行
```

`rmask env` 输出：

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export OPENAI_BASE_URL=http://127.0.0.1:8787/v1
```

常用参数：`--listen ADDR`、`--data-dir DIR`、`--anthropic-upstream URL`、`--openai-upstream URL`（仅 `https` 或回环地址 `http`）、`--deny-restore-tool NAME`（可重复）、`--reject-unscanned-media`、`--audit FILE|-`（仅含计数的 JSONL）、`--allow-non-loopback`。

> **提示**：真实 Claude Code、Codex CLI 与官方 SDK 经过 `rmask serve` 的端到端运行**尚未验证**；建议先用虚构测试样本验证（见[架构](#架构)下的「开发命令、已验证结果与已知限制」）。

### 3. 可复用 Go 库（`rmask/llm`）

```go
txn, rej := f.Begin(ctx, filter.Request{
    Principal: principal, // 来自你自己的鉴权，不得取自请求体
    Settings:  settings,  // 密钥环、检测策略、还原规则、上限
    Route:     filter.Route{ID: "anthropic", Memo: memo},
    Method: r.Method, URL: r.URL, Header: r.Header,
    ContentLength: r.ContentLength, Body: r.Body,
})
if rej != nil {
    // 返回 rej.Status / rej.Code；请求的任何部分均不得转发
    return
}
defer txn.Close()
// 在 txn.Context() 下把 txn.Body() 与 txn.Header() 发给上游，凭据由你添加
if !txn.UpstreamStatus(res.StatusCode) {
    // 转发 filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
}
out, rej := txn.RestoreBody(res.Header, res.Body) // SSE 流式请用 txn.RestoreStream
```

完整接入契约（fail closed、作用域隔离、存储契约测试）：[docs/integration.md](docs/integration.md)。

### 4. 多租户参考网关（`gateway/`）

```bash
make gateway   # 构建 gateway/build/rmask-gateway
```

运行时要求 **Redis ≥ 7.4**，并配置 `maxmemory-policy noeviction` 与 `appendonly yes`（否则拒绝启动，除非显式设置 `storage.backend: memory`）。默认在 `127.0.0.1:8080` 提供明文 HTTP，生产环境需前置 TLS 终止。详见 [docs/gateway-plan.md](docs/gateway-plan.md)。

## 支持的协议与检测范围

| 协议 | 端点 | 流式与工具参数 |
| --- | --- | --- |
| **Anthropic Messages** | `POST /v1/messages`、`POST /v1/messages/count_tokens`（本地服务支持 `?beta=true`） | ✅ 有界 SSE 还原 + JSON 工具输入 |
| **OpenAI Chat Completions** | `POST /v1/chat/completions` | ✅ 有界 SSE 还原 + JSON 工具参数 |
| **OpenAI Responses** | `POST /v1/responses` | ✅ 有界 SSE 还原 + 续接归属校验 |

| 类别 | 示例 | 策略 |
| --- | --- | --- |
| **厂商凭据** | OpenAI `sk-`、GitHub `ghp_`、GitLab `glpat-`、Google `AIza`、Slack `xox`、Stripe、AWS、PEM、JWT、Cloudflare | 高置信度，强制脱敏（不可关闭） |
| **敏感字段与 URL** | `password`、`api_key`、`token`、`secret`、中文 `密码：`、`scheme://user:pass@host`（含未编码 `@`） | 按引号与转义规则解析 `.env` / JSON / YAML / TOML / XML / CLI / HTTP 头 / K8s |
| **个人信息（PII）** | 手机号与电话（中国/美国/`+国家码`）、邮箱、身份证号（地区/日期/校验位）、SSN、护照、银行卡/IBAN | 可配置（脱敏 / 仅建议 / 关闭）；排除时间戳、IP、SHA、订单号、`git@host:repo` |
| **启发式与自定义规则** | 高熵随机串；「总是脱敏」词、「从不脱敏」值、自定义规则 | 随机串默认仅建议（蓝色虚线）；自定义规则加密存于 `policy.bin` |

## 安全模型

- **零远程资源与遥测**：桌面端构建注入 `default-src 'self'` CSP。代理关闭（默认）时不监听任何端口、不发起任何网络请求。
- **日志、错误与设置无明文**：日志级别为 Error；`settings.json` 仅存界面语言、剪贴板延时、代理开关与端口。还原值默认隐藏在 `•••` 后，复制时标记 `org.nspasteboard.ConcealedType` 并默认 60 秒后清空剪贴板。
- **回环与协议白名单防护**：默认仅监听回环地址；拒绝带 `Origin` 头或非回环 `Host` 的请求（`403`）；拒绝未知端点（`404`）；未知协议字段一律 fail closed 返回 `400` 不转发。

**已知安全边界（重要）**

- **规则无法覆盖所有敏感信息**：无字段名的短密码、姓名、住址、内网主机名、公司代号等默认不会检测，分享前请检查并按需使用 `⌘M` 手动脱敏。
- **仅保护经过代理的流量**：未走代理的请求、Agent 自行发起的终端 `curl` 或其他服务不受保护。
- **白名单严格拦截**：客户端升级后新增的请求字段会被拒绝（`400`），需更新 `llm/protocol` 白名单；上游新增的响应事件会以脱敏状态透传。
- **不可扫描媒体**（图片、PDF）默认原样转发并计数，`rmask serve` 可加 `--reject-unscanned-media` 拒绝。
- **已发送文本重放与短值回流**：为保证 Prompt Cache 命中，同一作用域发往同一上游账号的历史节点会按上次形态重发；还原给客户端的短值（< 8 字节或不够独特）回流历史且未被规则命中时，会以明文发出。
- **存储相互独立**：App 的 `vault.bin` 与本地代理的 `mappings.journal` 互不相通。`rmask serve` 的 KEK 存于数据目录的 `kek.key`；正式版 App 的 KEK 存于钥匙串条目 `local-kek-v1`。
- **尚未正式分发**：当前为 ad-hoc 签名、暂无 Developer ID 公证与 Release；从旧版本升级首次启动会提示一次钥匙串授权。

## 架构

```text
core/                      rmask/core（Go 1.24，仅标准库）
  detect/                  Detector 接口、规则、PII、熵启发式
  engine/                  Analyze（脱敏 + 自检）、Restore、Redact、有界流式还原
  vault/                   AES-256-GCM 单文件加密库、KeyProvider、LRU 保留策略
  policy/                  检测策略与加密 policy.bin 存储
llm/                       rmask/llm（Go 1.24，仅标准库 + core）
  protocol/                Anthropic Messages、OpenAI Chat / Responses 适配器（白名单、原地补丁）
  filter/                  Begin → Txn → RestoreBody/RestoreStream、CheckPolicy、已发送文本备忘
  store/                   Store / SentStore 契约、内存实现、storetest/ 契约测试集
  identity/ authz/ keys/ known/ audit/ httpshell/
local/                     rmask/local（Go 1.24，仅标准库 + core + llm）
  service.go handler.go keys.go stats.go   回环 HTTP 服务、Host/Origin 校验、凭据透传、OnEvent 回调
  internal/filestore/      追加式加密映射日志 + 已发送文本备忘
  cmd/rmask/               CLI：rmask serve、rmask env
app/                       rmask/app（Go 1.26，Wails v2.17）
  app.go proxy.go stats.go menu.go keychain_darwin.go clipboard_darwin.go devkey.go
  internal/statsdb/        纯 Go SQLite 每日统计（modernc.org/sqlite，fail-open、零明文）
  frontend/                React 19 + TypeScript + Vite 7（严格 CSP、中英双语）
gateway/                   rmask/gateway（Go 1.24，go-redis + yaml.v3）
  cmd/rmask-gateway/       多租户参考服务（要求 Redis ≥ 7.4）
  internal/proxy/ redisstore/ authn/ config/
```

依赖严格单向：`core` ← `llm` ← `local` / `gateway`；`app` 依赖 `core`、`llm` 与 `local`（不依赖 `gateway`）。

**核心设计原则**：*检测器负责识别，确定性代码负责脱敏和还原。* `detect.Detector` 只返回 `Finding{Start, End, Kind, Confidence, …}`，未来接入的本地模型也只能实现该接口，无法直接改写原文。

<details>
<summary><b>本地存储格式详解</b>（<code>vault.bin</code>、<code>policy.bin</code>、<code>stats.db</code>、<code>mappings.journal</code>、<code>sent.bin</code>）</summary>

**桌面端（`~/Library/Application Support/Rmask/`，开发模式为 `Rmask-dev/`）**
- `vault.bin`：`RMV1` + nonce + AES-256-GCM 密文（目录 0700、文件 0600，临时文件 + fsync + rename 原子写入，失败回滚）。密钥存于登录钥匙串 `dev.rmask.vault` / `vault-key-v1`。默认保留目标 2,000 条（可选 `200` / `2,000` / `200,000`），最近一次复制的映射永不被淘汰。
- `policy.bin`：`RMP1` + nonce + AES-256-GCM 密文，密钥由映射库密钥经 HMAC-SHA256 域分离派生。5 类凭据规则不可关闭，文件损坏时 fail closed，绝不自动重置。
- `stats.db`：纯 Go SQLite（`WAL`、`0600`、启动 `PRAGMA quick_check(1)`），仅记录按天与维度的汇总次数（`requests`、`forwarded`、`rejected`、`masked`、`restored`、`not_found`、内置类别与折叠后的 `OTHER`、固定拒绝原因码）；fail-open 降级，不影响脱敏与代理。
- `settings.json`：仅保存剪贴板清空时长、界面语言、`proxyEnabled`、`proxyPort`。无法打开的旧文件会改名为 `*.unreadable-<时间>` 保留，绝不自动删除。

**本地服务与 App 本地代理（`~/Library/Application Support/rmask-local/` 或 `<appDataDir>/local/`）**
- `lock`：单实例 `flock` 锁。
- `keys.json`：由 KEK 包装的 HMAC 根密钥与数据密钥（正式版 App 的 KEK 位于钥匙串 `local-kek-v1`，`rmask serve` 与开发版位于 `kek.key`）。
- `mappings.journal`：追加写 `RMASKJ1\n` + 长度 + CRC-32C + JSON 变更记录（仅密文、盲索引、占位符 id 与时间）；转发前 fsync，超过 32 MiB 后压缩重写。
- `sent.bin`：`RMASKS1\n` + nonce + AES-256-GCM 加密的已发送文本备忘（每 30 秒按需落盘，退出时保存）。

</details>

<details>
<summary><b>引擎行为、技术选型与 Magpie 溯源</b></summary>

- **占位符**：`RMASK_<KIND>_<id>`（仅含字母、数字、下划线，适配 JSON/YAML/`.env`/Shell/URL/Markdown）；id 必含数字以防相邻占位符粘连误解析（由模糊测试发现）。App 使用随机 id，LLM 层在作用域内用带密钥 HMAC 生成确定性 id。
- **重复值与跨文本复用**：足够独特的值（≥16 字符或含字母+数字/符号）在同一文本及同一映射库/作用域中复用相同占位符。
- **还原反馈**：仅还原精确占位符（忽略大小写，允许与前后文本粘连）；无法还原项保持原样并标明原因（`not-found`、`kind-changed`、`damaged`）。
- **日志清洗**：`engine.Redact` 不可逆地替换为 `[REDACTED:KIND]`，不创建映射。
- **选型理由**：Go 静态二进制适合 core 与 CLI；Wails v2 复用系统 WKWebView（universal 包约 17 MB，前后端进程内直调）；单文件加密库连占位符与字段名一并加密；追加日志避免每次代理请求重写全量文件；cgo 直调 `Security.framework` 避免密钥出现在命令行参数中。
- **复用与重构自 [yetone/magpie](https://github.com/yetone/magpie)**（`internal/redact`，MIT，见 `third_party/MAGPIE_LICENSE`）：移植了厂商凭据格式表、URL 密码规则、误报防护、敏感字段名表、中文「密码：」规则及部分语料；重新设计了引号/转义感知的字段值解析、`RMASK_<KIND>_<id>` 占位符、无全局状态的 `Mappings`/`Source` 接口、独立实现的 PII 检测（`core/detect/pii.go`）及完整 `llm/` 协议过滤层（已发送文本备忘思路在源码中注明致谢）。

</details>

<details>
<summary><b>开发命令、已验证结果与已知限制</b></summary>

**常用命令（`Makefile`）**
```bash
make dev            # 启动桌面开发模式（-tags rmaskdev，独立 Rmask-dev 目录，不碰钥匙串）
make test           # core + app + app (-tags rmaskdev) 测试
make test-llm       # llm/ 测试（-race，无需 Redis）
make test-local     # local/ 测试（-race，离线 httptest mock 上游）
make test-gateway   # gateway/ 测试（-race，Redis 测试需本机 redis-server >= 7.4）
make fuzz           # 60s 脱敏/还原往返模糊测试
make fuzz-stream    # 60s 有界流式还原模糊测试
make local          # 构建 local/build/rmask
make app            # 测试并构建 universal app/build/bin/Rmask.app
make gateway        # 构建 gateway/build/rmask-gateway
```

**已在本机实测通过**
- **2026-12-20**：`local/build/rmask` 隔离 Mock 闭环实测（临时目录、回环 Mock 上游、零联网）：上游仅收到 `RMASK_PASSWORD_*` / `RMASK_TOKEN_*` 占位符（零明文），客户端收到完全还原的响应，`--audit -` 仅记录计数且无密钥/凭据泄露；对 `Rmask-dev` GUI 代理 `127.0.0.1:8787` 的单次拒绝探测（`__rmask_probe__`）返回 `400 unknown_field`，`stats.db` 计数准确增加（`requests +1`、`rejected +1`、`forwarded +0`）。
- **2026-12-17**：`core`、`llm`、`local`、`gateway`（182 个测试，Redis 8.0.1）与 `app`（正式与 `rmaskdev` 标签）均通过 `go test -race ./...`；`make fuzz-stream` 60 秒（约 1295 万次）与 `FuzzRoundTrip`（约 50 万次）零失败；20 万条映射压测冷缓存约 1.2s、热缓存 p50 2.07 ms；`npx tsc --noEmit` 通过；universal `Rmask.app` 构建成功。
- **2026-12-20（UI 与 SQLite 统计）**：在 Chromium（`1280×800`）中英文双语下完成工作台与本地代理页可视化核验；`make test` 与 `make test-local` 通过。

**尚未验证**
- 真实 Claude Code / Codex CLI / Anthropic & OpenAI SDK 经过 `rmask serve` 或 `rmask-gateway` 的流量（离线 Codex `0.174.0` ChatGPT 订阅探测已定位出 `client_metadata`、`namespace` 工具和 `web_search` 的协议白名单缺口）。
- 启动正式版 `Rmask.app` 与真实钥匙串条目 `local-kek-v1`、打包版在代理关闭时「零网络 socket」的复测、原生窗口点击、Redis 主从切换故障注入与 8,192 复用上限压测。
- Go 模块路径（`rmask/core`、`rmask/llm`）目前为本地模块（`go.mod` 中用 `replace`），尚未发布为可直接 `go get` 的版本。

更多细节参见 [docs/architecture.md](docs/architecture.md)、[docs/engineering-standards.md](docs/engineering-standards.md)、[docs/integration.md](docs/integration.md) 与 [docs/gateway-plan.md](docs/gateway-plan.md)。

</details>

## 路线图

- **出站 LLM 调用作为主防线**：在请求离开本机前拦截，无论敏感内容来自文件读取、终端输出还是已有上下文。
- **Windows 桌面端支持**（后续计划；`core/`、`llm/`、`local/` 已跨平台解耦）。
- **兼容新版客户端协议**：安全扩展 `llm/protocol` 白名单以支持新版 OpenAI Responses 工具与字段。
- **参考网关后续设想**（未排期）：KMS / Vault Transit 密钥托管、可选 Postgres 存储、OIDC 与管理 API、Gemini / Bedrock / Vertex 协议。
- **本地检测模型插件**：通过实现 `detect.Detector` 接口接入端侧模型（仅输出位置与置信度，替换还原仍由 `engine` 确定性执行）。

## 贡献

欢迎提交 PR，详见 [CONTRIBUTING.md](CONTRIBUTING.md)（英文）。提交时请附上实际运行的命令结果，并如实说明未验证的部分。

## 安全漏洞报告

请通过 GitHub 仓库的 **Security → Report a vulnerability** 私密提交，切勿在公开 Issue 中粘贴真实密钥或映射文件。详见 [SECURITY.md](SECURITY.md)（英文）。

## 许可证

基于 [MIT License](LICENSE) 开源。

## 致谢

部分检测规则与语料移植或改写自 [yetone/magpie](https://github.com/yetone/magpie) 的 `internal/redact`（MIT，见 [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE)）。
