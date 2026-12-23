# Project Memory Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 构建本机全局、按仓库地址归档、跨会话与历史回填的 Go 项目记忆系统，提供静态 CLI/MCP 二进制与 OpenCode 自动钩子安装。

**Architecture:** Go 公共核心负责项目识别、文件锁存储、条目 CRUD/摘要与会话状态；`projmem` 提供命令行，`projmem-mcp` 提供 MCP stdio 服务，`projmem install` 复制二进制并安装 OpenCode 插件（插件自动注册 MCP 与会话开始/结束钩子）。历史回填通过 `opencode api` 读取会话、分批调用生成接口并先写预览文件，确认后应用并记录增量进度。

**Tech Stack:** Go 1.26（运行时仅标准库，`CGO_ENABLED=0` 静态构建）、OpenCode JavaScript 插件、`opencode api`。

**Spec:** `docs/superpowers/specs/2026-12-22-project-memory-design.md`

## Global Constraints

- 全局目录默认 `~/.projmem`，测试必须通过 `PROJMEM_HOME` 隔离。
- 绝不修改仓库文件（包括 `AGENTS.md`）。
- 只保存长期可复用的项目知识；拒绝与有效条目完全重复的新增。
- 删除为标记撤回，不物理删除历史。
- 第一版只自动注册 OpenCode 钩子；不修改 OpenCode 主配置或用户全局指令。
- 构建产物必须是静态二进制。

## Review Focus

- 同一仓库的 SSH/HTTPS 地址、不同克隆目录和工作树解析到同一项目。
- 并发新增/更新不丢失数据。
- 摘要超长时截断且不破坏 Markdown 基本结构。
- MCP `tools/call` 缺少 `_meta` 会话编号时仍能读写，只是不记录会话整理标记。
- 回填预览未确认、模型输出非 JSON、或会话目录不是 Git 仓库时安全处理，不误写。

---

### Task 1: 项目身份解析与全局存储基础

**Files:**
- Create: `go.mod`
- Create: `internal/projmem/types.go`
- Create: `internal/projmem/resolve.go`
- Create: `internal/projmem/store.go`
- Test: `internal/projmem/resolve_test.go`
- Test: `internal/projmem/store_test.go`

**Interfaces:**
- Consumes: 无
- Produces: `Home() string`, `CanonicalizeRemote(string) (string, bool)`, `DetectRepo(cwd string) (RepoIdentity, error)`, `OpenProject(store *Store, cwd string) (*ProjectStore, error)`, `Store.UpdateEntries(key string, fn func(*EntriesFile) error) error`.

- [ ] 写失败测试：URL 归一化（SSH/HTTPS/`.git`）、临时 Git 仓库身份解析、回退路径、存储目录与文件权限。
- [ ] 实现 Go 模块、canonicalize、git 命令解析、Store 锁与原子写。
- [ ] 运行 `go test ./internal/projmem -run 'TestCanonicalize|TestDetectRepo|TestStore'`。

### Task 2: 记忆条目 CRUD、去重与摘要

**Files:**
- Create: `internal/projmem/memory.go`
- Create: `internal/projmem/session.go`
- Test: `internal/projmem/memory_test.go`

**Interfaces:**
- Consumes: Task 1 的 `ProjectStore`, `Store.UpdateEntries`
- Produces: `AddEntry`, `UpdateEntry`, `DeleteEntry`, `GetEntry`, `ListEntries`, `SearchEntries`, `BuildDigest`, `MarkSessionReviewed`, `IsSessionReviewed`。

- [ ] 写失败测试：分类校验、重复新增拒绝、更新产生新编号并标记旧条目、删除为撤回、摘要仅含有效条目且受长度限制、会话整理标记读写。
- [ ] 实现 CRUD、搜索、摘要、会话状态文件。
- [ ] 运行 `go test ./internal/projmem`。

### Task 3: CLI 子命令

**Files:**
- Create: `internal/cli/cli.go`
- Create: `cmd/projmem/main.go`
- Test: `internal/cli/cli_test.go`

**Interfaces:**
- Consumes: Task 2 全部公开函数
- Produces: `Run(args []string, stdout, stderr io.Writer) int`；子命令 `digest/search/list/get/add/update/delete/review-status/mark-reviewed`。

- [ ] 写失败测试：新增/搜索/摘要/更新/删除输出与退出码；无仓库目录回退。
- [ ] 实现参数解析与输出（默认人类可读，`--json` 输出结构化数据）。
- [ ] 运行 `go test ./internal/cli && go run ./cmd/projmem --help`。

### Task 4: MCP stdio 服务

**Files:**
- Create: `internal/mcpserver/server.go`
- Create: `cmd/projmem-mcp/main.go`
- Test: `internal/mcpserver/server_test.go`

**Interfaces:**
- Consumes: Task 2 全部公开函数
- Produces: `Serve(ctx context.Context, in io.Reader, out io.Writer, home string) error`，支持 `initialize`、`tools/list`、`tools/call`、`ping`；工具 `memory_search`、`memory_digest`、`memory_add`、`memory_update`、`memory_delete`、`memory_finish_review`。

- [ ] 写失败测试：初始化、工具列表、增删改查工具调用、从 `_meta["ai.opencode/sessionID"]` 记录整理标记、非法参数返回错误。
- [ ] 实现行分隔 JSON-RPC、工具 schema 与描述、会话标记写入。
- [ ] 运行 `go test ./internal/mcpserver`。

### Task 5: OpenCode 插件与自动安装

**Files:**
- Create: `plugin/opencode/projmem.js`
- Create: `plugin/opencode/embed.go`
- Create: `internal/install/install.go`
- Create: `internal/cli/install.go`
- Test: `internal/install/install_test.go`

**Interfaces:**
- Consumes: 静态二进制路径、OpenCode 配置目录
- Produces: `Install(opts Options) (Result, error)`；插件导出 `{id, setup}`，注册 MCP、会话开始注入摘要、结束校验整理并最多补发一次提示。

- [ ] 写失败测试：临时 HOME 下复制二进制、写入插件并替换绝对路径、幂等安装。
- [ ] 实现插件（`prompt` 钩子注入会话指令块、事件订阅结束校验、`ctx.mcp.transform` 注册 MCP）与安装命令。
- [ ] 运行 `go test ./internal/install` 与 `node --check`（若 Node 可用）。

### Task 6: OpenCode 历史会话回填

**Files:**
- Create: `internal/backfill/backfill.go`
- Create: `internal/backfill/opencode.go`
- Create: `internal/backfill/prompt.go`
- Create: `internal/cli/backfill.go`
- Test: `internal/backfill/backfill_test.go`

**Interfaces:**
- Consumes: Task 2 存储与 CRUD
- Produces: 回填预览文件生成、`ApplyPreview`、`Backfill`；CLI `projmem backfill [--source opencode] [--apply] [--auto] [--full] [--model ...] [--batch-chars N]`。

- [ ] 写失败测试：解析会话与消息文本、按仓库过滤、分批提示与模型 JSON 解析、预览生成不落库、确认应用写库并推进增量指纹、失败/非 JSON 不写入。
- [ ] 实现 `opencode api` 调用抽象（测试注入 fake runner）、增量状态、预览/应用。
- [ ] 运行 `go test ./internal/backfill`。

### Task 7: 静态构建、文档与端到端验证

**Files:**
- Create: `Makefile`
- Create: `README.md`
- Create: `.gitignore`
- Test: 全部 `go test ./...`

- [ ] `Makefile` 提供 `build`（`CGO_ENABLED=0` 构建两个二进制到 `dist/`）、`test`、`install`。
- [ ] README 记录安装、钩子注册、MCP 配置、CLI 示例、回填预览/应用和已知限制。
- [ ] 运行 `go test ./...`、`go vet ./...`、构建后 `file dist/projmem dist/projmem-mcp` 验证静态链接。
- [ ] 在临时 HOME 执行安装与 CLI/MCP 冒烟测试，确认未触碰真实 OpenCode 配置。
