# Skill 来源与版权说明

`data/*.md` 是本项目为离线可用性编写的**摘要**，不是上游文件的逐字副本。启动时若网络可用，ReviewFlow 会从下列官方地址拉取完整 SKILL.md 并覆盖摘要；拉取失败则回退到本地摘要或磁盘缓存。

| Skill | 来源 | 许可/说明 |
| --- | --- | --- |
| security-best-practices | https://github.com/openai/skills/tree/main/skills/.curated/security-best-practices | 见该目录 LICENSE.txt |
| golang-security | https://github.com/openai/skills/blob/main/skills/.curated/security-best-practices/references/golang-general-backend-security.md | 同上目录许可 |
| security-review | https://github.com/getsentry/skills/tree/main/skills/security-review | 见该目录 LICENSE；参考材料基于 OWASP Cheat Sheet Series (CC BY-SA 4.0) |
| code-review-typescript | https://github.com/Exploration-labs/typescript-code-review/blob/main/SKILL.md | 见上游仓库说明 |
| security-review-javascript | https://github.com/getsentry/skills/blob/main/skills/security-review/languages/javascript.md | 见 getsentry/skills 许可 |

skill 内容只作为 AI 审查的提示词上下文注入，不会自动执行其中任何工具或命令。
