# ReviewFlow · AI 自动 MR 审查助手

针对「人工检视 MR 费时、考虑不够完善」，用 **GitLab Webhook + 静态 Checklist + AI** 自动完成第一遍审查：把 200–400 行最佳实践（描述完整性、变更量、测试、CI、调试代码、敏感信息、边界与安全等）落到可执行的规则与分级评论中，人工 reviewer 只需聚焦真正需要决策的问题。

## 工作方式

```
GitLab MR 事件 → POST /webhook/gitlab（校验 Secret Token）
              → 拉取 MR changes / notes / CI 状态
              → 静态检查（确定性规则） + AI 审查（OpenAI 兼容接口）
              → 校验 AI 给出的文件/行号（拒绝臆造位置）
              → 写回 1 条总结讨论 + N 条独立行内 thread
```

设计要点：

- **分级评论**：`BLOCKER` / `SUGGESTION` / `NIT` / `Question`，与团队实践中的前缀一致；每个问题单独 thread，便于逐条 resolve。
- **幂等**：用 `<!-- reviewflow:review:<head sha> -->` 标记总结；同一 commit 重复触发不会重复发帖。Webhook 处理异步执行并做在途去重，避免 GitLab 超时重试造成重复审查。
- **只信真实 diff**：AI 给出的 `file/line` 必须在新增行中真实存在，否则降级为普通讨论，不会把评论挂到错误的代码行上。
- **安全边界**：Webhook 强制校验 `X-Gitlab-Token`（常量时间比较）；Draft/WIP、非 MR 事件、非白名单项目直接跳过。
- **失败降级**：AI 不可用或返回非法 JSON 时，仍输出静态检查结果，并在总结中说明 AI 不可用。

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
| `RF_ALLOWED_PROJECTS` | 否 | 逗号分隔的数字 ID 或 `group/project`，为空表示不限制 |
| `RF_AI_BASE_URL` | 否 | OpenAI 兼容地址，默认 `https://api.openai.com/v1` |
| `RF_AI_API_KEY` | 否 | 为空则只跑静态检查 |
| `RF_AI_MODEL` | 否 | 默认 `gpt-4o-mini` |
| `RF_AI_ENABLED` | 否 | `false` 可临时关闭 AI |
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

## 代码结构

```
cmd/reviewflow/main.go          入口
internal/config/                环境变量配置与校验
internal/gitlab/                GitLab API 客户端、Webhook 数据结构
internal/review/finding.go      分级与评论渲染
internal/review/static.go       diff 行号解析与确定性规则
internal/review/ai.go           AI 调用、JSON 容错、字段标准化
internal/review/engine.go       审查编排、幂等、行号校验、总结渲染
internal/server/server.go       Webhook HTTP 入口、来源校验、在途去重
```

## 测试

```bash
go test ./...
```

测试覆盖：diff 行号解析、描述/敏感信息/调试代码规则、AI JSON 容错与截断、行号幻觉降级、Webhook 鉴权与跳过逻辑、GitLab 客户端分页与项目路径转义、端到端的审查发帖与幂等。

## 已知限制与后续方向

- 敏感信息与调试代码是**正则启发式**，存在误报/漏报；BLOCKER 建议人工确认后再阻止合并。
- 目前不执行自动 Approve / Request Changes，只发表评论；合并决定仍由人负责。
- 静态规则内置在代码中；如需团队可配置 checklist，可下一步抽成配置文件。
- AI 只看到 diff 与描述，不读取仓库全文；跨文件语义问题可能需要补充上下文检索。
