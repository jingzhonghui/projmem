# 项目记忆系统设计

## 目标

为本机所有编码智能体提供一份跨会话、跨路径共享的项目历史记忆：

- 同一个 Git 仓库无论克隆到哪个目录、使用哪个工作树，都对应同一份项目档案。
- 存储在本机全局目录 `~/.projmem/`，不修改仓库里的 `AGENTS.md` 或任何文件。
- 通过 OpenCode 的生命周期钩子在会话开始注入摘要、会话结束强制整理；第一版只支持 OpenCode。
- 通过 MCP 与命令行提供增、删、改、查接口。
- 支持从 OpenCode 全部历史会话中分批挖掘项目记忆，默认先预览再写入。
- 提供静态 Go 二进制：`projmem`（CLI）与 `projmem-mcp`（MCP stdio 服务）。

## 非目标

- 不做团队共享、跨机器同步、图形界面。
- 不每轮对话注入历史，不保存原始完整对话。
- 不修改仓库文件或 OpenCode 用户全局指令文件。
- 不做语义向量检索。

## 项目身份

- 通过当前目录所在 Git 仓库的远端地址识别项目。
- 归一化 SSH/HTTPS 地址写法、末尾 `.git`、末尾斜杠与用户信息。
- 优先使用 `origin`；保留所有远端别名。
- 无远端的仓库按本地路径识别并标记为回退标识。

## 存储

默认根目录 `~/.projmem/`，可用 `PROJMEM_HOME` 覆盖（用于测试）。

```
~/.projmem/
  projects/<project-key>/
    project.json           # 仓库地址、别名、名称、时间
    memory.db              # SQLite 数据库：记忆条目、索引与修订关系
    memories.json.migrated # 旧版 JSON 迁移后的备份（仅旧项目存在）
    import_state.json      # 历史回填进度
    backfill_preview.json  # 待确认的回填预览
    .lock
  state/sessions/<session-id>.json # 会话整理完成标记
  bin/                  # 安装后的二进制
```

文件与目录仅当前用户可读写；写入使用项目级文件锁与 SQLite 事务。每个项目的记忆条目存放在 `memory.db`（SQLite，使用纯 Go 驱动 `modernc.org/sqlite`，保持静态二进制），按编号、分类、状态与有效正文归一化值建立索引，避免每次操作整体读写单个 JSON 文件。更新“替代旧条目 + 新增修订”在同一事务内完成，查询与查重通过 SQL 条件执行。

旧版 `memories.json` 在项目首次打开或执行 `projmem migrate` 时自动导入，成功后重命名为 `memories.json.migrated` 保留备份；`projmem export` 提供包含全部有效与历史条目的 JSON 可读导出。

## 记忆条目

固定分类：`business`（业务方向）、`constraint`（约束要求）、`pitfall`（踩坑经验）、`convention`（项目约定）、`decision`（关键决定）、`reference`（资料入口）。

条目包含：编号、分类、正文、标签、来源、产生方式（manual/live/backfill）、状态（active/superseded/retired）、创建/更新时间、替代关系、撤回原因、来源会话记录。

持续演进规则：

- 只增不删除历史：新增、更新产生新条目并替代旧条目、删除为标记撤回。
- 只保存真正长期可复用的知识，拒绝与有效条目正文完全重复的新增。
- 摘要只包含有效条目，按分类分组并限制长度。
- 不记录密钥、令牌等敏感信息。

## 触发与接口

### 会话开始

OpenCode 插件在会话首次用户提示前识别仓库并运行摘要；有记忆时把长度受控摘要写入会话指令块（只注入一次，之后每轮作为会话上下文保留），不反复调用。

### 会话中

MCP 工具描述告知模型存在项目记忆库，模型按需调用：

- `memory_search`：搜索有效条目。
- `memory_digest`：读取摘要。
- `memory_add`：新增。
- `memory_update`：更新并替代旧条目。
- `memory_delete`：标记撤回。
- `memory_finish_review`：可选的手动结束整理标记，记录“无变化”或“已整理”；通常由插件后台自动整理。

### 会话结束

插件监听会话执行完成事件；顶层会话未完成整理时，在后台调用 `ctx.session.generate` 基于当前会话上下文一次性生成整理结果，不向会话历史注入消息、不显示提示，也不启动额外对话轮次。插件解析模型返回的严格 JSON 操作（新增/更新/撤回），通过 CLI 应用并调用 `mark-reviewed` 写入会话整理状态；失败或输出无效时只记录插件日志，不回退为可见提示。整理标记由 CLI 或 MCP 写入会话状态文件，插件通过 `review-status` 查询校验。每个会话首次执行完成时最多后台整理一次；子智能体会话不单独整理，由主会话合并。

### 与仓库规则关系

仓库当前代码、文档和 `AGENTS.md` 始终优先；冲突时修改或撤回记忆，不改仓库。

## OpenCode 历史回填

- 通过 `opencode api` 读取会话列表与消息；按会话所在目录解析仓库地址，归集目标项目全部历史会话（含归档）。
- 按时间顺序分批读取用户与助手文本，跳过系统提示、工具噪音和敏感信息。
- 调用 `opencode api post /api/experimental/generate/text` 让模型输出结构化候选操作（新增/更新/撤回）。
- 合并去重后生成预览文件，默认等待 `projmem backfill --apply` 确认；`--auto` 可直接应用。
- 应用后记录每条记忆的来源会话，以及已处理会话的内容指纹；默认增量，`--full` 全量重跑。
- 模型调用失败、分批处理或中断时不写入；支持会话级进度记录。

## 安装

`projmem install`：

1. 将 `projmem` 与 `projmem-mcp` 复制到 `~/.projmem/bin/`。
2. 写入 OpenCode 全局插件文件 `~/.config/opencode/plugins/projmem.js`（可通过 `XDG_CONFIG_HOME` 覆盖）。
3. 插件加载时通过 `ctx.mcp.transform` 自动注册 `projmem` MCP 服务，并注册会话开始/结束钩子；不修改 OpenCode 主配置或用户全局指令。

## 方案取舍

- 全局指令/技能包依赖模型自觉，不作为触发方式；改用智能体钩子。
- 纯本地文件 + CLI + MCP 而非常驻数据库服务，便于跨工具、可检查、低依赖；单个 JSON 文件改为嵌入式 SQLite，以消除条目增长后的整体读写与全量解码，同时保持单文件、无服务进程的部署形态。
- Python 改为 Go，以满足最终提供静态二进制的要求；OpenCode 插件按其插件机制使用 JavaScript。
