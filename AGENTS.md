# Rmask — Agent 入口

本文件适用于整个仓库。产品行为与设计取舍以 [README.zh-CN.md](README.zh-CN.md)（中文原文；英文版 [README.md](README.md) 为其翻译）为准；模块归属与调用路径见 [docs/architecture.md](docs/architecture.md)；不变量、事件响应与验收见 [docs/engineering-standards.md](docs/engineering-standards.md)。按任务只读需要的部分。

## 仓库与命令

- `core/`：`rmask/core`，Go 1.24，**仅标准库**。检测（`detect`）、脱敏/还原（`engine`）、加密映射库（`vault`）。不得依赖 `app/`、`gateway/`、UI 或 macOS。
- `app/`：`rmask/app`，Wails v2 + React/TS 的 macOS 应用，通过 `replace rmask/core => ../core` 引用 Core。
- `gateway/`：`rmask/gateway`，Go 1.24，面向团队内部部署的多租户出站 LLM 脱敏网关（Anthropic Messages、OpenAI Chat Completions、OpenAI Responses），通过 `replace rmask/core => ../core` 引用 Core。允许外部依赖，目前有 go-redis 和 yaml.v3。设计与实现状态见 [docs/gateway-plan.md](docs/gateway-plan.md)。
- `make test`：core + app 的 Go 测试（不含前端类型检查）。
- `cd app/frontend && npx tsc --noEmit`：前端类型检查（`make app` 构建时也会执行）。
- `make fuzz`：脱敏/还原往返模糊测试 60 秒。
- `make dev`：`-tags rmaskdev`，密钥存 `Rmask-dev/dev.key` + `Rmask-dev` 数据目录，不碰 Keychain 和正式库。
- `make app`：先跑 `make test`，再构建 universal `Rmask.app`。
- `make test-gateway`：`cd gateway && go test -race ./...`。Redis 相关测试需要本机有 ≥ 7.4 的 `redis-server`；`make test` 不包含这一项。
- `make fuzz-stream`：有界流式还原（`FuzzStreamRestore`）模糊测试 60 秒。
- `make gateway`：构建 `gateway/build/rmask-gateway`（该目录已加入 `.gitignore`）。
- 20 万条压测：`cd gateway && RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`（不设置该环境变量时跳过）。

## 始终适用的底线

- MUST：不扩大获准范围，不覆盖用户未提交的修改，不改变 README 已承诺的行为、占位符格式或映射库文件格式，除非获得明确授权；破坏性变更交给维护者决定。
- MUST：用户粘贴的原文、敏感值、还原结果和密钥不得进入日志、错误信息、`settings.json`、网络请求或测试快照之外的任何持久位置。具体条款见 [engineering-standards.md「安全不变量」](docs/engineering-standards.md#安全不变量)。
- MUST：脱敏失败时不输出、不复制（fail closed）；不得为“可用”而降级为未脱敏输出。
- MUST：不读取、修改或删除真实的 `~/Library/Application Support/Rmask/` 与 Keychain 条目 `dev.rmask.vault`；本地运行用 `make dev`，测试用 `t.TempDir()` + `vault.StaticKey`。
- MUST：如实报告验证。写明实际运行的命令和结果；未运行的检查、只读过的测试、手工打包验证要分别说明。
- SHOULD：修根因，选满足需求的最简单实现；不做无关重构，不新增第二份权威状态。

## 开发事件 → 去哪里查

| 事件 | 查阅 | 要确认的结果 |
|---|---|---|
| 修改某个子系统 | [architecture.md](docs/architecture.md) 对应小节 | 归属方、权威状态、失败由谁处理仍成立 |
| 改检测规则 / 新增 Detector | [standards「检测」](docs/engineering-standards.md#检测规则与-detector) | 语料往返一致，误报样本仍不脱敏 |
| 改占位符格式、还原语义 | [standards「占位符与还原」](docs/engineering-standards.md#占位符与还原) | 旧占位符仍可还原；前端正则同步 |
| 改映射库文件、密钥、保留策略 | [standards「映射库」](docs/engineering-standards.md#映射库与密钥) | 旧 `vault.bin` 可读或有迁移；失败不覆盖 |
| 改网关协议适配 / 存储 / 还原授权 / 续接校验 | [standards「企业网关」](docs/engineering-standards.md#企业网关gateway)、[gateway-plan.md](docs/gateway-plan.md) 第 4 章（协议）、第 5 章（安全模型）、[§8](docs/gateway-plan.md#8-phase-0-实现状态与实测)（已落地的契约） | 请求侧 fail closed、先提交后转发、逻辑值为准、块级还原授权、续接归属仍然成立；`make test-gateway` 通过，必要时跑 `make fuzz-stream` |
| 改 Go 绑定方法或返回结构 | [standards「Go ↔ 前端契约」](docs/engineering-standards.md#go--前端契约) | `api.ts` 类型、中文错误表同步 |
| 修 Bug | [standards「验收」](docs/engineering-standards.md#验收与证据) | 有能区分修复前后的回归证据 |
| 发现可复用的工程教训 | [standards「经验沉淀」](docs/engineering-standards.md#经验沉淀) | 有证据才记录 |

普通内部调整且上述契约、事实、链接仍成立时，无需更新文档。
