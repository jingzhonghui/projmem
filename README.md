# projmem — 本机全局项目记忆

`projmem` 为编码智能体提供按 Git 仓库地址归档的本机全局项目记忆，不随本地路径、克隆目录或工作树变化，也不修改仓库中的 `AGENTS.md` 或任何仓库文件。

## 组件

- `projmem`：静态命令行工具，提供增、删、改、查、会话整理状态和历史回填命令。
- `projmem-mcp`：静态 MCP（模型上下文协议）stdio 服务，向智能体暴露项目记忆工具。
- OpenCode 插件：安装时自动写入 `~/.config/opencode/plugins/projmem.js`，负责：
  - 自动注册 `projmem` MCP 服务；
  - 会话开始时注入一次受长度控制的项目摘要；
  - 会话结束后在后台自动整理，不向会话注入可见提示或额外对话轮次。
- 本机存储目录：`~/.projmem`（测试或自定义时可用 `PROJMEM_HOME` 覆盖）。

## 构建与测试

```bash
make build    # 生成静态二进制 dist/projmem、dist/projmem-mcp（CGO_ENABLED=0）
make test     # go test ./...
make vet      # go vet ./...
```

确认静态二进制：

```bash
file dist/projmem dist/projmem-mcp
```

## 安装

```bash
./dist/projmem install
# 或
make install
```

安装会：

1. 将 `projmem` 和 `projmem-mcp` 复制到 `~/.projmem/bin/`；
2. 将 OpenCode 插件写入 `${XDG_CONFIG_HOME:-~/.config}/opencode/plugins/projmem.js`，插件内记录两个二进制的绝对路径；
3. 插件加载后通过 `ctx.mcp.transform` 自动注册 `projmem` MCP 服务，并注册会话开始/结束钩子。

安装**不会**修改 OpenCode 的 `opencode.json`、用户全局指令文件或任何仓库文件。若需要在终端直接运行，可将 `~/.projmem/bin` 加入 `PATH`。

安装参数：

```bash
projmem install [--projmem-bin PATH] [--mcp-bin PATH] [--config-dir DIR] [--json]
```

## 日常使用

### 命令行增删改查

```bash
projmem add --category pitfall --text "避免直接修改生成的代码" --tag codegen --source manual
projmem search "生成的代码" --json
projmem digest --max-chars 4000
projmem list --all
projmem get <id>
projmem update <id> --text "修正后的内容" --reason "需求更新"
projmem delete <id> --reason "已失效"
projmem export                       # 导出当前项目全部条目与历史为 JSON
projmem migrate                      # 将已有项目从旧 memories.json 迁移到 SQLite
```

分类固定为：`business`（业务方向）、`constraint`（约束要求）、`pitfall`（踩坑经验）、`convention`（项目约定）、`decision`（关键决定）、`reference`（资料入口）。

### MCP 工具

`projmem-mcp` 提供以下工具：

- `memory_search`：搜索有效记忆。
- `memory_digest`：读取有长度限制的摘要。
- `memory_add`：新增记忆（拒绝与有效条目完全重复的文本）。
- `memory_update`：更新并替代旧条目，保留修订历史。
- `memory_delete`：标记撤回过期条目（保留审计历史）。
- `memory_finish_review`：可选的手动整理标记，记录 `no_changes` 或 `recorded` 状态；通常由插件后台自动完成整理。

工具只提示模型按需使用，不每轮注入历史。会话整理状态通过 MCP 请求的 `_meta["ai.opencode/sessionID"]` 关联到会话。

### OpenCode 钩子

- **会话开始**：插件调用 `projmem digest`，将受控摘要写入会话指令块（只一次）；项目暂无记忆时也会注入一次简短记录指引，说明哪些稳定事实可沉淀（如文档入口、同一仓库的多个工作副本、业务上下文、约束、踩坑、约定和关键决策）以及哪些临时信息不记录。
- **会话结束**：插件监听 `session.execution.succeeded`，检查 `projmem review-status --session-id <id>`；未整理时在后台调用 OpenCode 的 `ctx.session.generate` 一次性生成整理结果，不修改会话历史、不显示提示也不启动对话轮次。插件解析模型返回的严格 JSON 操作，通过 CLI 应用新增/更新/撤回并调用 `projmem mark-reviewed` 记录结果；模型调用或输出解析失败只写插件日志，不回退为可见提示。子智能体会话不单独整理，由主会话合并。
- 每会话首次执行完成时最多在后台整理一次；模型在任务中主动使用记忆工具并完成标记时会跳过。

## 历史会话回填（OpenCode）

在一个已有大量 OpenCode 会话的项目目录中运行：

```bash
projmem backfill                  # 读取全部匹配仓库的历史会话，生成预览文件，不写入记忆
projmem backfill --apply          # 确认并应用预览
projmem backfill --auto           # 生成预览并立即应用
projmem backfill --full           # 忽略增量状态，重新处理全部会话
projmem backfill --model provider/model#variant --batch-chars 12000
```

行为：

- 通过 `opencode api get /api/session` 读取会话列表，按会话所在目录解析仓库地址，只处理属于当前仓库的会话（包括不同克隆路径和工作树）。
- 按时间顺序通过 `opencode api get /api/session/<id>/message` 提取用户/助手的文本内容，跳过系统提示与工具噪音。
- 分批调用 `opencode api post /api/experimental/generate/text` 让模型输出严格 JSON 操作（新增/更新/撤回）；模型输出不是合法 JSON 或调用失败时不写入任何记忆。
- 默认把候选操作保存到 `~/.projmem/projects/<key>/backfill_preview.json`，确认后通过 `--apply` 应用；应用后记录每条记忆的来源会话及增量指纹到 `import_state.json`。
- 去重：与现有有效记忆、跨批次候选重复的新增会被跳过；模型可返回已有条目的更新或撤回操作。
- 默认增量：已处理且内容指纹未变化的会话会跳过；`--full` 可强制重新挖掘。
- 需要 OpenCode 本地服务可用，并且当前环境已配置可用模型；未指定 `--model` 时由 OpenCode 默认生成模型处理。

## 存储与行为约定

```
~/.projmem/
  projects/<project-key>/
    project.json           # 仓库地址、别名、名称、时间
    memory.db              # SQLite 数据库：记忆条目、索引与修订关系
    memories.json.migrated # 旧版 JSON 迁移后的备份（仅旧项目存在）
    import_state.json      # 历史回填进度
    backfill_preview.json  # 待确认的回填预览
    .lock
  state/sessions/<session-id>.json  # 会话整理状态
  bin/                    # 安装后的二进制
```

- 存储引擎：每个项目一个 SQLite（嵌入式关系数据库）文件 `memory.db`，使用纯 Go 驱动 `modernc.org/sqlite`，保持静态二进制与零常驻服务；按编号查询、按分类/状态过滤和正文查重走索引，新增/更新/删除只修改相关行，更新“替代旧条目 + 插入新条目”在同一事务内完成。
- 旧数据迁移：打开旧项目时若检测到 `memories.json` 且尚无 `memory.db`，会在项目锁内自动导入并保留为 `memories.json.migrated`；也可运行 `projmem migrate` 批量处理全部已有项目。
- 可读导出：`projmem export` 输出包含有效与历史条目的 JSON 快照，便于查看或备份；SQLite 文件本身是运行时数据源。
- 项目身份：优先使用 `origin` 远端地址，统一 SSH/HTTPS、`.git` 后缀、默认端口等写法；无远端仓库回退到本地路径标识并标记 fallback。
- 记忆只增不删历史：更新产生新条目并替代旧条目；删除为标记撤回；所有变化可追溯。
- 只记录真正长期可复用的项目知识；不保存原始完整对话、密钥或令牌。
- 仓库当前代码、文档和 `AGENTS.md` 始终优先于历史记忆；发现冲突时更新或撤回记忆，不修改仓库。
- 项目级文件锁配合 SQLite 事务防止并行子智能体丢数据；目录和文件仅当前用户可读写。

## 局限

- 第一版自动钩子只支持 OpenCode；其他智能体可以使用 MCP/命令行，但无法保证自动触发。
- 不同智能体没有统一的钩子标准；结束钩子的执行依赖目标工具的插件/事件能力。
- 历史回填依赖 OpenCode 本地 API 与 `opencode api` 命令；其他智能体的历史会话来源尚未适配。
