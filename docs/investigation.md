# Unsloth Studio 参考行为与实现边界

本次使用本机安装的 `/Applications/Unsloth.app` 及其已安装的 Studio 包作为参考。BQTrain 独立编写了 Go/Wails 桌面层与中文 Vue 界面。推理、训练、数据处理和持久化依赖 Studio 的 Python 服务。已有模型文件可按需选择，BQTrain 不迁移原应用的聊天、凭据、账户或数据库。

## 调查清单

| 问题 | 结论和依据 | 置信度与范围 |
| --- | --- | --- |
| 目标应用是哪一个版本 | 已回答。应用 ID 为 `ai.unsloth.studio`，可执行文件为 `unsloth-studio`，版本为 `0.1.941-beta`，声明了 `unsloth` URL 协议。见 E1 | 高，直接读取包元数据 |
| 哪些部分由桌面程序完成 | 部分回答。主程序是 arm64 Mach-O，长 37,775,168 字节，含 Rust 编译路径痕迹。应用资源中的安装器负责准备 Python。见 E2 和 S1 | 文件属性为直接观察，原生职责为推断。未完整反汇编，无法根据这些信息断言所有原生菜单、更新和窗口行为 |
| 界面包含哪些流程 | 已识别主要路由及嵌套编辑页。见 E3 和 S2 | 路由覆盖置信度高。JS 结构分析只选取五个资源，另有 1,122 个清单项未纳入该分析 |
| 如何实际使用模型与数据能力 | 已回答。Studio 包提供本地 HTTP API、SSE 流、文件流和任务状态。见 S3 和 R1 | 高，已进行真实接口和模型测试。API 索引中 767 条路径含别名和兼容路径，不用该数量衡量功能覆盖 |
| 是否必须运行原应用 | 已回答。可以直接使用 Studio Python 包，也可独立安装到 BQTrain 目录。见 R2 | 高，独立安装后验证了加载、推理、训练、导出。外部推理二进制和某些插件仍可能需要单独安装 |
| 是否实现了原应用的全部可观察行为 | 部分回答。主要页面和多条工作流已重建，细节见下表。额外提供隔离的 Studio 网页窗口 | 未做原应用逐屏运行记录、像素比对、所有硬件或第三方服务实测。原生更新通道、签名分发、原品牌 URL 协议及原生系统集成未逐项等价复现 |

## 证据索引

以下标识来自本次 reverse-engineer-anything 调查。原生会话已关闭，调查结束时已保存本机证据包并复位。完整证据位于开发目录 `.tools/unsloth-rea.json`，未随应用分发。

| 标记 | 操作与记录 |
| --- | --- |
| E1 | `inspect_plist` · `ev_dca81fe77227c88eed8e47cf0e07f275eb077b640edad0ddca8bbdf808d9d9e3` |
| E2 | `inspect_rust_binary` · `ev_a868c3bd365ac18ae39d24bde1312c5d76775a403a5e66384dca7d6998509274` · 摘要 `ev_d6acc27af7ef57f0c9ceb3a67b0cfc5b9ffec8b011c61b6d0f7c5851cf0f1946` |
| E3 | `analyze_javascript_application` · `ev_16f318e1bae70a6c3dd9230308832954e95d147a5cd693feb206b1b0051b8d65` · 摘要 `ev_a2920621b0ecd725f62a329c5ae581e4f0e5720fd54356d287e82f6239a2a66a` |

| 输入 | SHA-256 |
| --- | --- |
| `Contents/Info.plist` | `2a96f56dfd83a9dbfe77cb8e0185c286b66fe5fe72eb320d5bcd1c3ea1583193` |
| `Contents/MacOS/unsloth-studio` | `6ace663a842c117d7d258757b030e4827d7e75fe1e69fe39a4210efc196a0eb7` |
| Studio `frontend/dist` 目录，工具计算 | `63be0a09529d539a86672b5b20f9165f61d993fb4cee67a0a3c0173a5e52a4db` |

E2 未找到可直接使用的 cargo-auditable 依赖清单。该检查不能确定精确的 Rust 依赖版本。未使用 Ghidra 或 Hopper。E3 检查了 `assets` 下的 `index-D58hTGIA.js`、`router-BWS-EZL-.js`、`app-readiness-rfIJvGY9.js`、`export-page-DVSDUnht.js` 和 `training-DyYYl_U7.js`。

### 其余本机依据

- S1 为 `Contents/Resources/install.sh` 第 657–708、1061 行附近的工作区与环境选择逻辑。本机可读的 Python 包位于 `~/.unsloth/studio/unsloth_studio/lib/python3.13/site-packages/studio/`。以下包内路径相对于该目录。
- S2 为 `frontend/dist/assets/router-BWS-EZL-.js` 第 30 行附近的路由信息，以及安装包内的页面入口清单。文件哈希及构建后的资源名只对本次样本有效。
- S3 为 `backend/run.py` 的 `run_server`、`backend/main.py` 的路由挂接、`backend/routes/`、`backend/models/`、`backend/utils/paths/storage_roots.py` 以及独立测试服务的 OpenAPI。调研只需要接口约定。程序不加载原桌面程序，也不会从它的会话提取任何登录信息。
- R1 为 BQTrain 管理的独立服务及新界面的黑盒运行记录。样本机器是 Apple Silicon。用隔离的本地账户验证了登录、目录授权、项目、流式回复、数据处理、训练与导出。浏览器交互测试使用测试用的桌面边界和真正的 Go 网关。macOS 原生程序另外验证了冷启动跳转、原生文件对话框、GGUF 载入、重新生成、快捷键、独立工作台与退出后进程回收。合成模型与临时数据均独立于原工作区。
- R2 为从空目录安装 `unsloth[studio]==2026.12.15` 的验证。使用同一个 wheel 的依赖约束以兼容 Apple Silicon 的 MLX、Transformers 和 tokenizers。独立环境通过 `TestMLXWorkflow`，3 步损失 5.794384，16 个导出张量均为有限值。同一个解释器配合应用的安装入口，在另一空目录下载并校验 llama.cpp，转换合成 F16 GGUF，经 Go 网关完成载入、流式回复、卸载与正常退出。检查命令为 `make check-mlx` 及 `make check-gguf`。合成模型用于验证流程，不评估模型质量。

## 界面对照

| 原入口或能力 | BQTrain 位置 | 主要依据 |
| --- | --- | --- |
| 根入口、登录、初次改密 | 运行环境、设置 → 账户与权限 | `routes/auth.py`、`routes/accounts.py` |
| 对话、分支、并排比较、检索、工具、提示词 | 对话、更多工具 → 提示词库 | [对话模块](chat.md) |
| 项目、工作目录、文件、版本管理 | 项目 → 对话、文件、资料与检索、版本控制 | `routes/chat_history.py`、`routes/project_git.py`、`core/project_git.py` |
| images、video、audio、translate | 多媒体、更多工具 → 翻译 | [对话模块](chat.md)、`routes/settings.py` 中的 translate-history |
| library、RAG | 资源库、更多工具 → 知识库 | `routes/library.py` 与 `/api/rag/` 路由 |
| hub、data-recipes、单个配方 | 模型库、数据集、数据配方 | [模型与数据模块](catalog.md) |
| studio、export | 训练、训练记录、导出 | [训练与导出模块](training.md) |
| monitor、api-monitor、tasks | 系统监控、更多工具 → API 监控、定时任务 | `/api/system`、`/api/inference/monitor`、`routes/scheduled_tasks.py` |
| assistants、characters 及角色编辑和设置 | 更多工具 → 助手、角色 | [对话模块](chat.md) |
| settings | 设置、运行环境、诊断与日志、更多工具 → 技能和连接器 | `routes/settings.py`、`routes/providers.py`、`routes/skills.py`、`routes/mcp_servers.py` |

## 独立设计决定

- 使用 BQTrain 名称、图标、中文交互和 `bqtrain://` 协议，避免覆盖已安装应用的身份和链接。菜单栏、关窗后台保留、训练进度、Dock 角标和任务通知按 BQTrain 的方式实现，见[工作区说明](workspace.md)。
- Go 负责运行环境、会话、文件选择、下载与流式转发。Vue 直接实现上述工作区。macOS 的独立 WKWebView 可按需打开已安装 Studio 的网页前端，作为专门工作流的补充。网页窗口没有 Wails 绑定。
- 本地程序通过公开服务入口启动 Python，用独立的数据、凭据和进程组。服务可发现其他应用使用的缓存及本机已有模型，也可复用已安装的解释器和 llama.cpp。删除共享模型或更新共享组件可能影响其他程序。
- 外部发布、真实 OAuth 授权、局域网共享和公网隧道均需用户按需启用。本次验收未对外发布或授权。功能与后端版本、已安装的扩展及硬件能力有关。

## 发布产物复核

- 目标为 macOS arm64。检查了 Info.plist、应用临时签名、压缩包校验值以及解压后主程序的一致性。在空目录解开源码包，重新安装构建依赖并运行 `make build` 与 `make verify`，可重新生成有效的应用。
- 从应用归档启动，配合独立安装的 Python 环境验证了语言模型后端识别、许可声明、系统监控、独立监控窗口和 ⌘W 的两种关窗行为。结束应用后核对测试服务进程退出。
- 菜单栏进度的状态选择和未完成任务的退出提醒使用模块用例检查。没有对所有 macOS 菜单栏交互、用户自行安装的插件或不同机型逐项录像比对。独立网页窗口中的文件另存逻辑与主窗口不同，本机的原生文件校验针对主窗口。
