# TypeScript Code Review（本地兜底摘要）

来源：Exploration-labs/typescript-code-review · SKILL.md；并叠加 getsentry/skills 的 security-review/languages/javascript.md
远端可用时会加载官方完整版本。

类型安全：
- 使用 strict 模式，避免隐式 any；检查类型收窄、泛型、联合/交叉类型与穷尽性检查。
- 谨慎使用 `as`、`!` 断言；用 `satisfies`、`import type`、类型守卫替代。
- 正确处理 null/undefined（`?.`、`??`），函数声明返回类型，判别联合的穷尽性。

代码质量：命名清晰、函数职责单一、避免重复与魔数、错误处理完整、异步处理正确（不要混用 callback/promise）、优先不可变（`const`）、合理使用工具类型（Partial/Pick/Omit/Record）。

性能：避免不必要的重渲染与依赖数组错误、避免整包导入、检查 O(n²) 算法、清理事件监听/订阅/定时器、按需动态导入。

安全：输入校验、避免 `eval` 与不安全 HTML 渲染（`dangerouslySetInnerHTML`、`v-html`）、硬编码密钥、依赖漏洞（`npm audit`）、类型安全作为防线。

测试与可维护性：关键路径测试覆盖、避免循环依赖、公共 API 的 JSDoc、废弃标记。

反馈按严重程度分级，给出具体代码片段与「为什么」，并肯定做得好的地方。
