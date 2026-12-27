# Unsloth Studio 参考行为与实现边界

> 历史调研资料。以下记录描述旧版本、参考对象与当时的实验环境。当前构建和运行方式以 [README](../README.md) 和 [Go 训练说明](training.md) 为准。

以本机的 `/Applications/Unsloth.app` 及其已安装的 Studio 包作为行为参考。BQTrain 的 Go/Wails 桌面层和中文 Vue 界面独立实现。本机属主的项目、多媒体、资源库、数据集与数据配方由 Go 提供，训练、合并、模型导出等仍可手动启动 Studio。BQTrain 不迁移原应用的聊天、凭据、账户或数据库。

## 0.1.942-beta 工作区复查

本次取证覆盖 macOS 应用包、安装脚本和配套服务的前端资源与接口定义。E4–E6 为本地 reverse-engineer-anything 记录，S4 为静态接口对照，R3 为 BQTrain 本机实现的运行结果。已关闭二进制会话并在复位前保存证据包 `.tools/unsloth-0942-workspace-rea.json`，该文件不随发行包分发。

| 问题 | 结论与依据 | 置信度与未覆盖部分 |
| --- | --- | --- |
| 这次读取的是哪个样本 | 已回答。应用 ID 为 `ai.unsloth.studio`，版本 `0.1.942-beta`。主程序为 37,791,504 字节的 arm64 Mach-O。E4、E5 | 高，包元数据与文件实测。与下方旧版样本分开记录 |
| 项目与资源从哪里进入和保存 | 已回答。结合页面入口、项目文件、Git、检索与库接口确认数据关系。BQTrain 在工作区 SQLite 和受管目录中维护原件、收藏及复制件。E6、S4、R3 | 高，见[项目与资源库](workspace.md)。未对原程序的目录监听时序作保证。本机按访问同步，记忆由用户手动编辑 |
| 多媒体怎样接入 | 已回答。入口覆盖图片、视频、音频，记录与资源库关联。BQTrain 用 Go 管理队列、媒体文件和引擎调用。E6、S4、R3 | 主要路由与文件流置信度高。真实大型模型、不同引擎的全部参数与生成质量未逐项验证，见[多媒体](chat.md) |
| 数据集和配方能否独立运行 | 已回答。样本查看、种子、列依赖、任务、历史与下载由 Go 处理。E6、S4、R3 | 本机端到端流程置信度高。模型和外部服务使用替身，未验证所有 Python 插件、真实私有仓库与发布，见[数据模块](catalog.md) |
| 是否还会请求 Studio | 已回答。本机属主访问这五个模块时由 Go 路由，包含兼容模式。远程、其他成员以及尚未通过验证的受保护工作区沿用原有身份边界。R3 | 高。验证覆盖五类页面与对应接口，训练、模型导出、Studio 网页窗口均在此次替换范围外 |
| 原应用的全部交互是否等价 | 部分回答。对照范围是桌面工作流和本次读取的接口 | 没有运行原应用逐屏比对。工具执行策略、授权、缓存与引擎选择属于 BQTrain 的实现决策 |

| 标记 | 操作与记录 | 输入 SHA-256 |
| --- | --- | --- |
| E4 | `inspect_plist` · `ev_94ab0095f6433013cad31a789c70a81d55b419f8359bbb4972362b18eb0c93d3` | `Contents/Info.plist` · `73e844be0e0fd829fb29561dc75872e74daa1ac4d5a0e590004d6da4d3b0b72c` |
| E5 | `inspect_rust_binary` · `ev_8bda157f6722c621dcf827cc76228c89dd69ab07bbea39ca233dfab47db10e69` · 摘要 `ev_9e4135676e12d075eab82b5bafb784a7eb64dcddf91ab1e0fc0bc402b5ca33cc` | `Contents/MacOS/unsloth-studio` · `1a0a8c62c073d97f230551fed84486ea2f54edfe00d3ce28619d1cae451f56e1` |
| E6 | `analyze_javascript_application` · `ev_20b6d6dd8b2a8f7c2247f6124987c5054e4849e50af92b6b3a35796b2afc4b32` · 摘要 `ev_57d725015d9e59e22440ad51313ac6b881ec53a83b82b1e1ed392b35f7c346fe` | Studio `frontend/dist` 目录，工具计算 · `07c5813f60c64c43a58f916287d33a1e9d9bcdf4118618b4491b73a8f90eae5a` |

- E6 仅对 `assets/` 的九个文件做结构分析，另有 1,119 项未纳入。选取了 `projects-page-epOahBqr.js`、`project-files-panel-BeJMEhSB.js`、`library-page-DLHs-EGo.js`、`images-QTt7BlXW.js`、`video-CKr3xS6H.js`、`audio-CmH8nXNt.js`、`hub-page-BMxHkOzj.js`、`data-recipes-BHCE_E9J.js`、`recipes-db-wuxk5cyB.js`。
- S4 对照本机已安装包的 `backend/routes`、`backend/hub/routes/datasets.py`、`backend/models/data_recipe.py`、`backend/storage/data_recipes_db.py` 及数据设计器的配置定义。各模块文档列出具体接口。既有的数据库和目录命名只用来兼容工作区数据。
- R3 包括 `TestNativeOwnedWorkspace`、`TestNativeRecipePipeline`、`TestNativeWorkspaceBrowser`、`TestProviderMemberBoundary` 和 `internal/native` 下的 Workspace、Media、Dataset、Recipe 模块测试。隔离浏览器以构建后的 Vue 页面调用桌面 Go 网关，在临时目录验证文件编辑、收藏与复制、图片导入与预览、数据集上传、配方模板、分页及导出。没有向外部账户发送或发布数据。

## 0.1.941-beta 早期调查清单

| 问题 | 结论和依据 | 置信度与范围 |
| --- | --- | --- |
| 目标应用是哪一个版本 | 已回答。应用 ID 为 `ai.unsloth.studio`，可执行文件为 `unsloth-studio`，版本为 `0.1.941-beta`，声明了 `unsloth` URL 协议。见 E1 | 高，直接读取包元数据 |
| 哪些部分由桌面程序完成 | 部分回答。主程序是 arm64 Mach-O，长 37,775,168 字节，含 Rust 编译路径痕迹。应用资源中的安装器负责准备 Python。见 E2 和 S1 | 文件属性为直接观察，原生职责为推断。未完整反汇编，无法根据这些信息断言所有原生菜单、更新和窗口行为 |
| 界面包含哪些流程 | 已识别主要路由及嵌套编辑页。见 E3 和 S2 | 路由覆盖置信度高。JS 结构分析只选取五个资源，另有 1,122 个清单项未纳入该分析 |
| 如何实际使用模型与数据能力 | 已回答。Studio 包提供本地 HTTP API、SSE 流、文件流和任务状态。见 S3 和 R1 | 高，已进行真实接口和模型测试。API 索引中 767 条路径含别名和兼容路径，不用该数量衡量功能覆盖 |
| 是否必须运行原应用 | 已回答。可以直接使用 Studio Python 包，也可独立安装到 BQTrain 目录。见 R2 | 高，独立安装后验证了加载、推理、训练、导出。外部推理二进制和某些插件仍可能需要单独安装 |
| 是否实现了原应用的全部可观察行为 | 部分回答。主要页面和多条工作流已重建，细节见下表。额外提供隔离的 Studio 网页窗口 | 未做原应用逐屏运行记录、像素比对、所有硬件或第三方服务实测。原生更新通道、签名分发、原品牌 URL 协议及原生系统集成未逐项等价复现 |

## 0.1.941-beta 证据索引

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
- 需要 Studio 专属功能时，本地程序通过公开服务入口启动 Python，用独立的数据、凭据和进程组。服务可发现其他应用使用的缓存及本机已有模型，也可复用已安装的解释器和 llama.cpp。删除共享模型或更新共享组件可能影响其他程序。
- 外部发布、真实 OAuth 授权、局域网共享和公网隧道均需用户按需启用。本次验收未对外发布或授权。功能与后端版本、已安装的扩展及硬件能力有关。

## 发布产物复核

- 目标为 macOS arm64。检查了 Info.plist、应用临时签名、压缩包校验值以及解压后主程序的一致性。在空目录解开源码包，重新安装构建依赖并运行 `make build` 与 `make verify`，可重新生成有效的应用。
- 从应用归档启动，配合独立安装的 Python 环境验证了语言模型后端识别、许可声明、系统监控、独立监控窗口和 ⌘W 的两种关窗行为。结束应用后核对测试服务进程退出。
- 菜单栏进度的状态选择和未完成任务的退出提醒使用模块用例检查。没有对所有 macOS 菜单栏交互、用户自行安装的插件或不同机型逐项录像比对。独立网页窗口中的文件另存逻辑与主窗口不同，本机的原生文件校验针对主窗口。
