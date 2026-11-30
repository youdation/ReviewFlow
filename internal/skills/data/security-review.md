# Security Review（本地兜底摘要）

来源：getsentry/skills · skills/security-review/SKILL.md（基于 OWASP Cheat Sheet Series, CC BY-SA 4.0）
远端可用时会加载官方完整版本。

核心原则：只报告**高置信度**漏洞——存在明确的易受攻击模式，且输入确实可由攻击者控制。

- 报告范围仅限用户提供的 diff；但判断置信度时要追踪数据流、校验、配置与框架防护。
- 置信度分级：HIGH（模式 + 攻击者可控输入，报告）、MEDIUM（来源不明，标注需核实）、LOW（理论/纵深防御，不报告）。
- 不要报告：测试文件、死代码、常量或服务端配置值、需要事先鉴权才能到达的路径（注明鉴权要求即可）。
- 常见误报：Django/React/Vue 模板默认转义、ORM 参数化查询、常量 innerHTML。只在 `|safe`、`mark_safe`、`dangerouslySetInnerHTML`、`v-html`、`.raw()`/字符串拼接 SQL 等场景报告。
- 重点类别：注入、认证、授权、CSRF、SSRF、XSS、会话与 Cookie、加密、敏感信息泄露。
