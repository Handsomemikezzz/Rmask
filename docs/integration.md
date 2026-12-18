# 集成指南：在自己的程序或网关中使用 Rmask

本页写给要把 Rmask 的脱敏能力放进自己系统的集成方。Rmask 不为其他网关开发插件，集成方式由你选择：在 Go 程序里引用 `rmask/llm`，或者把 Rmask 的服务放在你的网关前面。产品行为以 [README.zh-CN.md](../README.zh-CN.md) 为准；模块归属见 [architecture.md](architecture.md)；脱敏库的设计、安全模型和失败语义见 [gateway-plan.md](gateway-plan.md)（第 4、5 章与 §8）。

本页提到的类型和函数都在当前源码中，实现以源码为准。两个可以对照的调用方：本地服务 [local/handler.go](../local/handler.go)、[local/service.go](../local/service.go)，以及多租户参考部署 [gateway/internal/proxy/forward.go](../gateway/internal/proxy/forward.go)。

## 1. 选择接入方式

| | 引用库 `rmask/llm` | 把服务放在前面 |
|---|---|---|
| 形式 | 在你的 Go 进程里调用 `filter.Begin` → 转发 → 还原 | 客户端 → `rmask serve`（或你部署的 `rmask-gateway`）→ 你的网关或上游 |
| 身份 | 由你的鉴权给出 `identity.Principal`，可以按用户隔离映射 | `rmask serve` 只有一个用户（tenant 与 principal 固定为 `local`）；`rmask-gateway` 用虚拟 Key |
| 鉴权、路由、上游凭据 | 都由你负责 | `rmask serve` 原样透传客户端的 `x-api-key` / `Authorization`；`rmask-gateway` 用租户托管的凭据 |
| 存储 | 实现 `store.Store`，或使用内存实现 | 本地追加日志（`rmask serve`）或 Redis（`rmask-gateway`） |
| 适合 | 已有 Go 网关或代理；需要多用户隔离；需要自己的错误格式和审计 | 不改代码；单人或单个可信调用方 |

选择建议：

- 多人共用、需要按人隔离映射时，引用库，或者参考 `gateway/` 的做法。
- `rmask serve` 的所有请求共用一个 principal：能把占位符送进服务的人，就能拿到还原后的明文（还原等于解密，见 [gateway-plan.md §5.2](gateway-plan.md#52-作用域与隔离)）。不要把它当作多人共用的服务。

## 2. 引用方式

- 模块路径是 `rmask/llm` 和 `rmask/core`，不是可以 `go get` 的地址。目前需要克隆仓库，在自己的 `go.mod` 中写 `require rmask/llm v0.0.0`、`require rmask/core v0.0.0`，并用 `replace` 指向本地目录（`local/go.mod` 就是这样写的）。
- `rmask/llm` 只依赖 Go 标准库和 `rmask/core`，声明 Go 1.24。
- 目前没有发布版本，API 可能变化。

## 3. 组装一个 Filter

一个 `filter.Filter` 并发安全，可以服务所有租户。

```go
db := store.NewMemory(store.Options{})        // 或你自己的 store.Store 实现（第 6 节）
f, err := filter.New(filter.Options{
    Store: db,
    Sent:  db,                                // 可选：已发送文本记录；nil 表示关闭
    Known: known.New(db, known.DefaultOptions()), // 可选：nil 时按默认选项新建
})
```

每个请求都要带上该租户的 `filter.Settings`：

| 字段 | 内容 | 说明 |
|---|---|---|
| `Keys` | `*keys.TenantKeys` 密钥环 | 用 `keys.NewTenantKeys(tenant, root, deks)` 由原始密钥构造，或用 `keys.OpenTenantKeys(ctx, provider, tenant, wrappedRoot, wrappedDEKs)` 由 KEK 解包（`keys.KeyProvider`，本地 KEK 可用 `keys.NewLocalKeyProvider`）。为 nil 时每个请求都返回 503 |
| `Policy` | `*policy.Compiled` | `policy.Compile(policy.Default())` 或你自己的策略。启动时先用 `filter.CheckPolicy` 检查：凭据类不能降级，放行的值不能被凭据规则命中 |
| `Restore` | `*authz.Policy` | `authz.Compile(authz.Config{Default: authz.ActionRestore})`；可按角色、principal、Key、端点、工具名加规则，例如某些工具的参数保持脱敏（`authz.PositionToolArgs` + `authz.ActionMasked`） |
| `AllowUnscannedMedia` | 是否转发不可扫描的媒体 | false 时带图片、PDF 等的请求返回 400 |
| `RemaskRestoredShortValues` | 还原过的短值下次是否强制重新脱敏 | 见 [gateway-plan.md §5.9](gateway-plan.md#59-短值回流与冷会话) |
| `RetentionTTL` | 映射保留期 | 续接归属至少保留这么久 |
| `Limits` | 请求、节点、输出、响应、SSE 事件、tool 参数的上限 | `filter.DefaultLimits()`；字段为 0 会拒绝所有需要它的请求 |

同一租户的 `Keys` 应当始终是同一份密钥材料，租户名与 `Principal.Tenant` 一致（`local/` 与 `gateway/` 都如此）。换了密钥，已有映射就解不开。

## 4. 事务契约

### 4.1 流程

```go
// 可选：先按协议选路由。未匹配的请求以 404 应答。
adapter, endpoint, ok := filter.Match(r.Method, r.URL)

txn, rej := f.Begin(ctx, filter.Request{
    Principal: principal,             // 来自你的鉴权
    Settings:  settings,
    Route:     filter.Route{ID: routeID, Memo: memo},
    Method: r.Method, URL: r.URL, Header: r.Header,
    ContentLength: r.ContentLength, Body: r.Body,
    Audit: &event,                    // 可选：*audit.Event
})
if rej != nil {
    // 以 rej.Status 与 rej.Code 应答，请求的任何部分都不得转发
    return
}
defer txn.Close()

req, _ := http.NewRequestWithContext(txn.Context(), http.MethodPost,
    upstreamBase+txn.Endpoint().Path, bytes.NewReader(txn.Body()))
for name, values := range txn.Header() {
    req.Header[name] = values
}
// 由你添加上游凭据（托管凭据，或你决定透传的客户端凭据）
res, err := client.Do(req)
if err != nil { /* 502；txn.Context() 已取消时按 503 处理 */ return }
defer res.Body.Close()

if !txn.UpstreamStatus(res.StatusCode) {
    e := filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
    // 只转发净化后的 e.Status / e.Type / e.Code / e.Message
    return
}
if filter.IsEventStream(res.Header) {
    if rej := txn.RestoreStream(res.Header, res.Body, write); rej != nil {
        // 还没有写出任何内容：以 rej 应答
    }
    return
}
out, rej := txn.RestoreBody(res.Header, res.Body)
// rej 非 nil 时不得发送任何还原内容；否则把 out 作为响应体
```

`llm/httpshell` 提供了 `local/` 和 `gateway/` 共用的写出工具：`NewResponseWriter`（记录是否已经开始响应）、`FrameWriter`（可直接作为 `RestoreStream` 的 `write`）、`WriteBody`、`WriteError`（错误信封 `{"error":{status,type,code,message}}`）。也可以用自己的格式。

### 4.2 必须遵守的规则

| 规则 | 原因 |
|---|---|
| **fail closed**：`Begin` 返回 `Rejection` 时，请求的任何部分都不得转发，也不得改发原始请求体 | 拒绝的原因包括未知字段、无法扫描的媒体、超限、存储或密钥不可用、复检失败；这时请求里可能还有明文 |
| **只转发 `txn.Body()`**，控制头只用 `txn.Header()`（`anthropic-version`、`anthropic-beta` 或 `OpenAI-Beta`，已校验） | `Begin` 返回事务时，映射已经提交并确认，重新解码后的请求体也已复检通过。客户端的其他头不要转发 |
| **在 `txn.Context()` 下发上游请求** | 这个 context 在映射的 lease 丢失或事务关闭时取消；上游可能在回答里回显占位符，期间映射必须保持被 pin 住 |
| **调用 `UpstreamStatus`**，非 2xx 只转发 `ReadUpstreamError` 的结果 | 2xx 之后才写已发送文本记录、才允许还原；上游错误正文可能回显请求内容，`ReadUpstreamError` 只保留白名单内的类型、代码和经 `engine.Redact` 的诊断文字 |
| **还原走 `RestoreBody` / `RestoreStream`**，一个事务只还原一个 2xx 响应 | 还原按块授权、授权确定前不解密；流式中途失败时写出协议自己的中止帧，不发正常结束标记，不交出残缺的 tool 参数 |
| **总是 `Close`**（`defer txn.Close()`，可重复调用） | 释放 lease，安排已还原标记的写入 |
| 进程退出前调用 `f.Wait()` | 等待后台的已发送文本记录写完 |
| 请求带 query 时 `Begin` 返回 400 | 如果某个客户端固定带一个已知 query（例如 Anthropic SDK 的 `?beta=true`），在调用 `Begin` 之前去掉，转发时再加回（见 [local/handler.go](../local/handler.go)） |
| 不跟随上游重定向，不保存 Cookie | 脱敏后的请求和凭据只能发往你配置的地址（`local/` 的 HTTP 客户端就是这样设置的） |

### 4.3 调用方负责的部分

过滤器不发任何网络请求，也不接触上游凭据。以下都由调用方负责：

- **鉴权**：确认调用者是谁，给出 `identity.Principal`。
- **路由**：选择上游，构造 `filter.Route`。
- **上游凭据**：托管凭据，或者透传客户端自己的凭据（`local/` 的选择）。透传时凭据不得写入日志、审计或磁盘。
- **错误信封**：`Rejection` 只有状态码和稳定的错误码（如 `not_found`、`bad_request`、`unknown_field`、`unscanned_media`、`too_large`、`forbidden`、`store_unavailable`、`mapping_conflict`、`policy`、`unsafe_render`），应答格式由你决定，不要把请求内容拼进错误信息。
- **审计与日志**：`filter.Request.Audit` 收到的是不含明文的字段，用 `audit.New(w).Write(event)` 写出或自行处理；不要记录请求体或响应体。HTTP 服务器的错误日志也可能引用请求字节，`local/` 和 `gateway/` 都把它丢弃。
- **并发与限流**：`local/` 最多同时处理 64 个请求，`gateway/` 按租户限并发。

## 5. 身份、作用域与路由

### 5.1 Principal 只能来自你的鉴权

- `Request.Principal` 必须来自调用方的鉴权结果，**不得取自请求体**或客户端自报的字段。映射的作用域上限是 `tenant + principal`：谁属于同一个 principal，谁就能还原彼此的占位符。
- `Principal.Tenant` 必须满足 `identity.ValidLabel`（1–64 个字母、数字、`_`、`-`、`.`）；`PrincipalID` 经 `identity.NormalizeIdentity` 规范化（去首尾空白，不含控制字符，不超过 256 字节），不能为空。
- 作用域 ID 是 `HMAC(租户作用域密钥, principal ‖ session)`（`identity.ComputeScopeID`），存储里只有这个 ID，不含 principal 原文。
- 作用域会按会话信号进一步收窄：`X-Rmask-Session` 请求头，或请求体中的会话字段（见 [gateway-plan.md §5.2](gateway-plan.md#52-作用域与隔离)）。会话标识由客户端控制，只能用来**收窄**，不能用来扩大范围。
- 不要让多个互不信任的用户共用一个 principal，除非他们本来就可以看到彼此的原值。

### 5.2 Route.ID 与 Route.Memo

- `Route.ID` 给上游路由命名。Responses 的续接（`previous_response_id`）只在签发它的路由上有效，同一 principal 换了路由也会被拒绝（403）。
- `Route.Memo` 是已发送文本记录用来识别「同一个上游」的身份：只有 `Memo` 相同的记录才会命中。**上游目标地址或上游账号一变，`Memo` 就必须跟着变**，否则曾经以明文发给 A 账号的文本，可能按记录以明文重发给 B 账号。
  - `gateway/` 用长度前缀编码的「路由 id ‖ 规范化目标地址 ‖ 凭据变量名」。
  - `local/` 用「路由 id ‖ 规范化目标地址 ‖ 客户端凭据头的带密钥 HMAC」：凭据不同，记录就不通用；凭据本身不保存。
  - 用 `keys.EncodeLengthPrefixed` 拼接，避免歧义；不要把凭据原文放进 `Memo`。
  - `Memo` 为空时，该请求不使用已发送文本记录（每次都按当前规则重新脱敏，Prompt Cache 前缀可能更早失效）。

## 6. 存储：实现 `store.Store`

### 6.1 接口

`store.Store`（[store.go](../llm/store/store.go)）：`Meta`、`Snapshot`、`Changes`、`Get`、`GetByValueIndex`、`Commit`、`CheckCommit`、`RenewLease`、`MarkRestored`、`PutResponseOwner`、`GetResponseOwner`。可选实现 `store.LeaseReleaser`（`ReleaseLease`，请求结束后立即解除 pin）。已发送文本记录是另一个接口 `store.SentStore`（`GetSent`、`PutSent`，[sent.go](../llm/store/sent.go)）。

实现时要满足的语义（详见 [gateway-plan.md §5.7](gateway-plan.md#57-存储接口与原子提交) 与 [§8.2](gateway-plan.md#82-已落地的契约与-17-的设计相比有补充或改动)）：

- `Commit` 原子：先完成全部校验，再一次性写入；占位符 id 与盲索引双向唯一；被 lease 引用的映射不被淘汰；墓碑防止回放窗口内同一 id 绑到另一个值。
- `CheckCommit` 按幂等键返回已记录的结果，供「提交结果未知」时核查；核查不了时，过滤器以 503 拒绝，不会转发。
- 存储里只有密文、盲索引、占位符 id 和时间，**不存明文**。`store.ValidateCommit`、`store.ValidateScope` 等校验函数可以直接复用。
- `SentStore` 的失败从不让请求失败：读写出错时，过滤器把相关文本当作没有记录，按正常流程脱敏。

### 6.2 用契约测试验证

`llm/store/storetest` 是所有实现共用的契约测试，内存实现、`local/` 的文件存储和 `gateway/` 的 Redis 存储都跑这同一套：

```go
func TestMyStoreContract(t *testing.T) {
    storetest.Contract(t, func(o store.Options) store.Store { return newMyStore(t, o) })
}

func TestMySentStoreContract(t *testing.T) {
    storetest.SentContract(t, func(o store.Options) store.SentStore { return newMyStore(t, o) })
}
```

契约测试只使用合成数据（如 `storetest.SeedPlain`）。另外建议像 `local/` 和 `gateway/` 一样，加一条「存储的原始字节中 grep 不到种子值」的测试。

### 6.3 另一种做法：给内存实现加持久化

`store.MemoryStore` 提供持久化钩子：`SetMutationHook` 报出每个持久变更（`store.Mutation`，只含密文、盲索引、id 与时间），`Apply` 回放，`Dump` 导出当前状态，`ExportSent` / `ImportSent` 导出导入已发送文本记录（[durable.go](../llm/store/durable.go)）。钩子返回错误之后，`Commit`、`CheckCommit`、`MarkRestored`、`PutResponseOwner` 一律返回 `ErrUnavailable`（fail closed）。`local/internal/filestore` 就是这样做的：每个变更追加到日志，新增或淘汰映射的提交先 fsync 再返回。

## 7. 把服务放在网关前面

不写代码时，可以把 `rmask serve` 作为客户端与网关之间的一跳：

```
客户端 → rmask serve（脱敏、还原）→ 你的网关 → 上游 LLM
```

- 用 `--anthropic-upstream` / `--openai-upstream` 指向你的网关（https；只有回环地址允许 http；地址里不能带凭据或 query）。`rmask serve` 不跟随重定向。
- 客户端的 `x-api-key` / `Authorization` 原样转给你的网关；`rmask serve` 不改写凭据，也不替客户端补凭据。
- `rmask serve` 只接受四个端点（`/v1/messages`、`/v1/messages/count_tokens`、`/v1/chat/completions`、`/v1/responses`），其余路径 404，不透传。你的网关提供的其他接口需要客户端直接访问。
- 默认只监听回环地址，所以通常与客户端运行在同一台机器上。`--allow-non-loopback` 允许监听其他地址，但：
  - 任何能访问这个端口的人都能使用服务并拿到还原结果，而且他们共用一个 principal；
  - `Host` 头必须是 IP 字面量或 `localhost`，用域名访问会被 403 拒绝（防 DNS rebinding）；
  - 服务只提供明文 HTTP。
- 多人共用、需要按人隔离时，用 `gateway/` 作参考自行部署，或引用库自己实现鉴权。

## 8. 集成方继承的安全边界

接入 Rmask 之后，以下边界仍然存在，需要如实告诉你的用户。完整列表与取舍见 [gateway-plan.md §2.4](gateway-plan.md#24-已知安全边界)。

- **只保护经过过滤器的 LLM 请求**。不经过它的请求、Agent 自己发起的其他网络请求都不受保护。
- **检测边界**：规则识别不到的值不会被脱敏。可以在策略里加「总是脱敏」的词和自定义规则。
- **不可扫描的媒体**：`AllowUnscannedMedia` 为 true 时，图片、PDF 等原样转发。
- **已发送文本按原样重发**：同一作用域、同一 `Memo` 内，当时以明文发出的值会继续以明文发往同一个上游。`Memo` 的划分直接决定这条边界的范围（第 5.2 节）。
- **短值回流**：还原给客户端的短值作为历史再次发出时，规则识别不到就会以明文发出；可开启 `RemaskRestoredShortValues`。
- **提示注入外泄**：模型可能被诱导把占位符写进外发类工具的参数，还原后由客户端执行。用 `authz` 规则让这类工具的参数保持脱敏。
- **未知字段拒绝**：客户端新版本新增的字段会让请求返回 400，需要更新 `llm/protocol` 的白名单；上游新增的响应事件类型以脱敏状态透传，不会被还原。
- **明文汇聚**：你的进程内存里会出现经过它的全部明文。不要采集请求体，关闭 core dump，限制谁能访问这个进程。
- **尚未验证**：真实 Claude Code、Codex 和 Anthropic / OpenAI SDK 的回放，以及 extended thinking 的逐模型支持矩阵，目前都没有做（见 [README.zh-CN.md](../README.zh-CN.md)「已验证」）。

## 9. 验证你的集成

- 用 mock 上游跑一遍三种协议的流式和非流式往返：上游收到的请求体里没有种子密钥，客户端拿到的是还原后的文本。可参照 `local/service_test.go`、`gateway/internal/proxy/proxy_test.go`。
- 注入失败（存储不可用、提交结果未知、未知字段、超限），确认 mock 上游**一次都没有被调用**。
- 在日志、审计、存储原始字节、错误响应中 grep 种子值和客户端凭据，确认都找不到。
- 测试只使用合成密钥，不要用真实凭据。
