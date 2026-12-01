# ReviewFlow · AI 自动代码检视助手

针对「人工检视 MR/PR 费时、考虑不够完善」，用 **Webhook + 静态 Checklist + Skills + AI** 自动完成第一遍审查，同时支持 **GitLab MR** 与 **GitHub PR**：把 200–400 行最佳实践（描述完整性、变更量、测试、CI、调试代码、敏感信息、边界与安全等）落到可执行的规则与分级评论中，人工 reviewer 只需聚焦真正需要决策的问题。

## 工作方式

```
GitLab MR 事件 → POST /webhook/gitlab（校验 Secret Token）
GitHub PR 事件 → POST /webhook/github（校验 X-Hub-Signature-256）
              ↓
              → Provider 抽象层拉取 diff / notes / CI 状态
              → 静态检查（确定性规则） + AI 审查（OpenAI 兼容接口）
              → 按变更语言自动注入 Skill 指导（安全/Go/TypeScript）
              → 校验 AI 给出的文件/行号（拒绝臆造位置）
              → 写回 1 条总结评论 + N 条独立行内评论
```

设计要点：

- **分级评论**：`BLOCKER` / `SUGGESTION` / `NIT` / `Question`，与团队实践中的前缀一致；每个问题单独 thread，便于逐条 resolve。
- **幂等**：用 `<!-- reviewflow:review:<head sha> -->` 标记总结；同一 commit 重复触发不会重复发帖。Webhook 处理异步执行并做在途去重，避免 GitLab/GitHub 超时重试造成重复审查。
- **只信真实 diff**：AI 给出的 `file/line` 必须在新增行中真实存在，否则降级为普通讨论，不会把评论挂到错误的代码行上。
- **安全边界**：GitLab 校验 `X-Gitlab-Token`（常量时间比较），GitHub 校验 `X-Hub-Signature-256`（HMAC-SHA256）；Draft/WIP、无关事件、非白名单项目直接跳过。
- **失败降级**：AI 不可用或返回非法 JSON 时，仍输出静态检查结果，并在总结中说明 AI 不可用。
- **技能驱动**：启动时从官方仓库同步 SKILL.md 到内存（24 小时刷新），按 diff 语言选择通用安全 + Go/TypeScript 技能注入提示词；离线时用内置摘要或磁盘缓存兜底。

### 静态检查覆盖

| 检查项 | 级别 |
| --- | --- |
| 描述缺少 Why / What / How to test | SUGGESTION |
| 未关联 Issue（`#123` 或 `/issues/123`） | Question |
| 变更量超过 `RF_MAX_DIFF_LINES`（默认 400） | SUGGESTION |
| 修改源码但无测试文件变更 | SUGGESTION |
| 新增行含 `console.log` / `debugger` / `fmt.Print*` / `print` / `pdb.set_trace` | SUGGESTION |
| 新增行疑似硬编码凭据（私钥、AKIA、password/token 字面量） | BLOCKER |
| CI 流水线失败 | BLOCKER |
| CI 运行中 / 无状态 | 仅体现在 Checklist |

## 快速开始

### 1. 配置环境变量

参考 [.env.example](.env.example)，通过 shell `export`、systemd 或 K8s 注入环境变量（程序本身不自动读取 `.env` 文件）。

| 变量 | 必填 | 说明 |
| --- | --- | --- |
| `RF_GITLAB_TOKEN` | 是 | 具备 `api` scope 的 PAT / Project Access Token，需有 MR 评论权限 |
| `RF_WEBHOOK_SECRET` | 是 | 与 GitLab Webhook 中填写的 Secret Token 一致 |
| `RF_GITLAB_BASE_URL` | 否 | 自托管示例 `https://gitlab.example.com/api/v4`，默认 `https://gitlab.com/api/v4` |
| `RF_ALLOWED_PROJECTS` | 否 | 逗号分隔的 GitLab 数字 ID / `group/project` 或 GitHub `owner/repo`，为空表示不限制 |
| `RF_GITHUB_TOKEN` | 否 | GitHub PAT（需 PR 评论权限）；设置后启用 GitHub 审查 |
| `RF_GITHUB_WEBHOOK_SECRET` | 启用 GitHub 时必填 | 与 GitHub Webhook 的 Secret 一致 |
| `RF_GITHUB_BASE_URL` | 否 | GitHub API 地址，默认 `https://api.github.com`（Enterprise 改成 `https://ghe.example.com/api/v3`） |
| `RF_AI_BACKEND` | 否 | `openai`（默认）、`opencode`（HTTP 服务）或 `opencode-cli`（本机 CLI）；后两者复用 OpenCode 的模型，无需 API key |
| `RF_AI_BASE_URL` | 否 | OpenAI 兼容地址，默认 `https://api.openai.com/v1` |
| `RF_AI_API_KEY` | 否 | OpenAI 后端使用；为空则只跑静态检查 |
| `RF_AI_MODEL` | 否 | OpenAI 后端模型，默认 `gpt-4o-mini` |
| `RF_AI_ENABLED` | 否 | `false` 可临时关闭 AI |
| `RF_OPENCODE_BASE_URL` | 否 | OpenCode 服务地址，默认 `http://127.0.0.1:4096`（可用 `opencode api get /api/info` 查看实际地址） |
| `RF_OPENCODE_PROVIDER_ID` / `RF_OPENCODE_MODEL_ID` | 否 | 默认 `opencode` / `hy4-flash-free` |
| `RF_OPENCODE_VARIANT` / `RF_OPENCODE_AGENT` | 否 | 默认空 / `plan`（只读 agent，避免审查时改文件） |
| `RF_OPENCODE_PASSWORD` | 否 | OpenCode 服务密码；留空则读取 `~/.config/opencode/service.json` 或 `OPENCODE_PASSWORD` |
| `RF_OPENCODE_CLI` | 否 | CLI 可执行文件路径；留空自动查找 `opencode.cmd` / `opencode` |
| `RF_OPENCODE_MODEL` | 否 | CLI 模型引用 `provider/model#variant`；留空则由 providerID/modelID/variant 拼出 |
| `RF_SKILLS_ENABLED` | 否 | 默认 `true`；设为 `false` 则不注入技能 |
| `RF_SKILLS_CACHE_DIR` | 否 | SKILL.md 磁盘缓存目录，默认系统临时目录下的 `reviewflow-skills` |
| `RF_SKILLS_TIMEOUT` / `RF_SKILLS_MAX_RUNES` | 否 | 默认 15s / 12000（技能提示词预算） |
| `RF_MAX_DIFF_LINES` | 否 | 默认 400 |
| `RF_HTTP_TIMEOUT` / `RF_AI_TIMEOUT` | 否 | 默认 30s / 90s |
| `RF_PORT` | 否 | 默认 8080 |

### 2. 启动

```bash
go build -o reviewflow ./cmd/reviewflow
./reviewflow
```

健康检查：`GET http://localhost:8080/healthz` → `{"status":"ok"}`。

### 3. 配置 GitLab Webhook

在项目的 **Settings → Webhooks** 添加：

- URL：`http://<your-host>:8080/webhook/gitlab`
- Secret Token：与 `RF_WEBHOOK_SECRET` 一致
- Trigger：勾选 **Merge request events**
- 建议把 Webhook 超时设为大于 `RF_AI_TIMEOUT`（因为审查是异步的，其实不太依赖该值）

GitLab 触发的事件中 `open` / `reopen` / `update` 会审查；`close` / `merge` / `approved` 及 Draft MR 会跳过。

### 4. 配置 GitHub Webhook

先设置 `RF_GITHUB_TOKEN` 与 `RF_GITHUB_WEBHOOK_SECRET`，然后在仓库 **Settings → Webhooks → Add webhook** 添加：

- Payload URL：`http://<your-host>:8080/webhook/github`
- Content type：`application/json`
- Secret：与 `RF_GITHUB_WEBHOOK_SECRET` 一致
- Events：勾选 **Pull requests**

GitHub 事件中 `opened` / `reopened` / `synchronize` / `ready_for_review` 会审查；`closed` / `labeled` / `edited` 及 Draft PR 会跳过。行内评论通过 `pulls/{n}/comments` 写入（commit_id + path + line + side=RIGHT），总结评论通过 `issues/{n}/comments` 写入。GitHub Actions 的检查结果会合并进 CI 状态。

## AI 接口约定

使用 OpenAI Chat Completions 协议：`POST {RF_AI_BASE_URL}/chat/completions`。任何兼容该协议的本地模型服务（如 vLLM、Ollama 的 OpenAI 兼容端点）都可接入。模型被要求只输出如下 JSON，并容忍 ````json` 代码块包裹：

```json
{
  "summary": "整体评价",
  "findings": [
    {
      "severity": "BLOCKER|SUGGESTION|NIT|Question",
      "title": "一句话标题",
      "detail": "问题与原因",
      "file": "仓库内路径或空字符串",
      "line": 42,
      "suggestion": "具体修改建议"
    }
  ]
}
```

## 使用 OpenCode 的模型评审

ReviewFlow 支持两种方式复用 OpenCode 中已配置的模型与凭据，**都不需要单独的 API key**。

### 方式 A：本机 CLI（Windows 本地运行推荐）

```powershell
$env:RF_AI_BACKEND = "opencode-cli"
$env:RF_OPENCODE_MODEL = "opencode/hy4-flash-free"   # provider/model#variant
# 可选：$env:RF_OPENCODE_CLI = "D:\npm-global\opencode.cmd"
```

直接调用 `opencode run`：提示词通过 **stdin** 传入（规避 Windows 命令行长度限制），使用 `--format json --archived --agent plan`，从 JSONL 事件里提取 `text` 片段。CLI 路径优先取 `RF_OPENCODE_CLI`，否则依次查找 `opencode.cmd`、`opencode`（优先 `.cmd` 是为了绕开 PowerShell 对 `.ps1` 的执行策略限制）。模型引用也可由 `RF_OPENCODE_PROVIDER_ID` + `RF_OPENCODE_MODEL_ID`（+ `RF_OPENCODE_VARIANT`）拼出。

### 方式 B：OpenCode HTTP 服务

```bash
opencode api get /api/info
# {"version":"...","urls":["http://127.0.0.1:4096"],...}

export RF_AI_BACKEND=opencode
export RF_OPENCODE_BASE_URL=http://127.0.0.1:<port>
```

调用链路：`POST /api/session`（以只读 `plan` agent 创建会话）→ `POST /prompt` → `POST /experimental/session/{id}/wait` → `GET /message` 取最新 assistant 文本 → 删除会话。鉴权使用 `Authorization: Basic base64("opencode:<password>")`，密码优先取 `RF_OPENCODE_PASSWORD`，其次 `OPENCODE_PASSWORD`，最后自动读取 `~/.config/opencode/service.json`。

两种方式返回的是纯文本，模型被要求只输出约定的 JSON；解析器兼容 ````json` 代码块和前后说明文字。若模型不遵循格式，会在 MR/PR 总结里说明「AI 输出无法解析」并只保留静态检查结果。

## 审查技能（Skills）

服务启动时会同步以下技能内容，按变更文件后缀自动选择并注入 AI 的 system prompt（总结评论里会列出本次启用的技能）：

| 技能 | 适用语言 | 来源 |
| --- | --- | --- |
| `security-best-practices` | 通用 | [openai/skills](https://github.com/openai/skills/tree/main/skills/.curated/security-best-practices) |
| `security-review` | 通用 | [getsentry/skills](https://github.com/getsentry/skills/tree/main/skills/security-review)（基于 OWASP Cheat Sheet Series, CC BY-SA 4.0） |
| `golang-security` | `.go` | [openai/skills golang security spec](https://github.com/openai/skills/blob/main/skills/.curated/security-best-practices/references/golang-general-backend-security.md) |
| `code-review-typescript` | `.ts/.tsx/.js/.jsx/.vue` | [Exploration-labs/typescript-code-review](https://github.com/Exploration-labs/typescript-code-review) |
| `security-review-javascript` | `.ts/.tsx/.js/.jsx/.vue` | [getsentry/skills javascript.md](https://github.com/getsentry/skills/blob/main/skills/security-review/languages/javascript.md) |

规则：通用安全技能始终启用；Go 变更追加 `golang-security`；TS/JS 变更追加两个前端/TS 技能。每个技能按 `RF_SKILLS_MAX_RUNES` 平分预算截断，避免挤占 diff 上下文。技能内容只作为提示词上下文，不执行其中任何工具或命令；来源与许可说明见 [SOURCES.md](internal/skills/data/SOURCES.md)。

## 代码结构

```
cmd/reviewflow/main.go          入口
internal/config/                环境变量配置与校验
internal/provider/              平台无关模型与 Provider 接口
internal/gitlab/                GitLab API 客户端、Webhook 数据结构、Provider 实现
internal/github/                GitHub PR 客户端、签名校验、Provider 实现
internal/review/finding.go      分级与评论渲染
internal/review/static.go       diff 行号解析与确定性规则
internal/review/ai.go           OpenAI / OpenCode HTTP / OpenCode CLI 三后端、JSON 容错、字段标准化
internal/review/engine.go       审查编排、幂等、行号校验、总结渲染
internal/skills/                技能同步/缓存/语言选择/提示词注入
internal/server/server.go       Webhook HTTP 入口、来源校验、在途去重
```

## 测试

```bash
go test ./...
```

测试覆盖：diff 行号解析、描述/敏感信息/调试代码规则、AI JSON 容错与截断、行号幻觉降级、OpenCode HTTP 会话链路与凭据读取、OpenCode CLI 的 JSONL 解析与模型引用、两个平台的 Webhook 鉴权与跳过逻辑、GitLab 客户端分页与项目路径转义、GitHub 客户端 Fetch/Status/Notes/Post 与签名校验、端到端的审查发帖与幂等（含 GitHub 行内位置）、技能的语言选择/渲染/远端-缓存-兜底降级。

## 已知限制与后续方向

- 敏感信息与调试代码是**正则启发式**，存在误报/漏报；BLOCKER 建议人工确认后再阻止合并。
- 目前不执行自动 Approve / Request Changes，只发表评论；合并决定仍由人负责。GitHub 端不会自动 resolve review thread，也不会提交 review 结论。
- GitHub 的 check runs 需要 PAT 具备相应读取权限；取不到时只使用 commit status，结果可能显示为 `unknown`。
- 静态规则内置在代码中；如需团队可配置 checklist，可下一步抽成配置文件。
- AI 只看到 diff 与描述，不读取仓库全文；跨文件语义问题可能需要补充上下文检索。
- OpenCode 后端依赖本机 OpenCode 已登录且模型有额度；CLI/服务不可用或执行失败时自动降级为静态检查。CLI 方式不需要常驻服务，更适合 Windows 本地运行。
