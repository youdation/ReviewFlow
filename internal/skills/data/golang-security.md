# Golang Security（本地兜底摘要）

来源：openai/skills · skills/.curated/security-best-practices/references/golang-general-backend-security.md
远端可用时会加载官方完整规范。

不可信输入：`*http.Request` 的 URL/Header/Cookie/Body、路由参数、JSON/YAML 请求体、上传文件、Webhook 与消息队列数据、持久化的用户内容。

必须关注：
- HTTP 服务配置：Read/Write/Idle Timeout、MaxHeaderBytes、请求体大小限制、信任代理与转发头、安全响应头。
- 鉴权与授权边界：会话/Cookie 属性（HttpOnly、Secure、SameSite）、token 校验、CSRF 防护。
- 注入面：SQL 字符串拼接、`os/exec` 执行用户输入、SSRF（用户可控 URL）、开放重定向、路径穿越、模板注入。
- 输出编码：把用户输入直接写入 HTML 模板或 `template.HTML` 的风险。
- 并发与资源：无界 goroutine/队列、缺失 context 与超时、无界解析、pprof/expvar 暴露。
- 依赖与工具链：使用受支持 Go 版本、提交 go.mod/go.sum、运行 govulncheck、不为公共模块关闭校验和数据库。
- 密码学：使用 crypto/rand、禁止弱哈希/DES/MD5 做安全用途，口令使用 Argon2id/bcrypt/scrypt。
- 调试端点：pprof、expvar、metrics 不应暴露在公网。

报告格式：规则、严重级别、位置、证据片段、影响、最小修复、缓解措施与误报核实说明。
