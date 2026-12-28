# BQTrain 功能对照与验收

以 Unsloth 桌面 0.1.942-beta、应用包 2026.12.16 的可见页面和动作作为对照。BQTrain 在 Go 中实现工作区、权限、进程调度和存储，数值计算交给独立库进程。参考资料包括 [Studio 功能概览](https://unsloth.ai/docs/new/studio) 和 [Unsloth 核心库](https://github.com/unslothai/unsloth)。参考包仅用于离线列举页面与功能，部署和运行不需要安装它。

下表按用户能执行的操作验收。能显示控件不算通过。标记为「模块」的项已用本地数据或替身验证代码路径，「实机」表示在本机完成了对应操作。外部账号、模型、驱动或其他操作系统需要另行标出验证范围。没有明确验收记录的项目均视作待核对。路径是界面定位依据，不承诺复用上游的私有接口。

## 页面索引

| 参考页面 | BQTrain 入口 | 核对项 |
| --- | --- | --- |
| / | 导航和启动页 | 最近工作区、搜索、快捷键、后台操作 |
| /login、/change-password | 网页登录、设置 → 账户与权限 | 激活、退出、登录名、密码、撤销会话 |
| /chat | 对话 | 历史、附件、记忆、分支、工具、上下文、浏览器、作品预览、任务 |
| /projects | 项目 | 工作目录、指令、资料、权限、Git、工作树 |
| /library | 资源库 | 位置、目录、上传、预览、下载、移动、收藏、删除 |
| /hub | 模型库、数据集 | 多源、扫描、下载、版本、引擎、加载、显存 |
| /images、/video、/audio | 多媒体 | 生成、编辑、队列、图库、模型、语音、转写、字幕、部署 |
| /studio | 训练、训练记录 | 数据准备、并行、训练参数、生命周期、监控、复用、公开试用 |
| /data-recipes、/data-recipes/:id | 数据集 → 数据配方 | 画布、导入、种子、验证、任务、分析、下载、发布 |
| /export | 训练 → 导出 | 适配器、合并、GGUF、压缩、媒体、决策、推送 |
| /api-monitor | 更多工具 → API 监控 | 状态、用量、耗时、取消、清除 |
| /tasks | 定时任务 | 日程、资源、授权、执行、通知、记录 |
| /translate | 更多工具 → 翻译 | 文本、图片、字幕、历史、导入 |
| /monitor | 系统监控 | CPU、内存、显卡、训练、推理、独立窗口 |
| /characters、/characters/:id、/characters/:id/edit、/characters/:id/settings | 更多工具 → 角色 | 角色卡、头像、编辑、人格、场景和会话 |
| /assistants | 更多工具 → 助手 | 模板、指令、模型、工具、复制和导入导出 |
| /settings | 设置 | 见下表 |

## 设置入口

| 参考分区 | 对照操作 |
| --- | --- |
| accounts | 成员、模型访问、设置码、登入状态、登出、密码 |
| remoteLan | 端口、地址、启动和停止、自动启动、临时链接、工具许可 |
| general | 启动、后台、通知、文件夹、更新、分享和撤销 |
| profile | 个人资料、头像、用量统计与导出 |
| appearance | 主题、字体、聊天背景、导航布局 |
| resources | 监控、浮窗、引擎、预算、缓存、卸载、环境 |
| chat | 上下文、显示、采样、附件和代码 |
| personalization | 指令、日期和个人记忆 |
| characters | 角色与人格偏好 |
| connections | 提供商、认证、模型、价格和能力 |
| connectors | 连接器、工具、授权、导入、原生应用 |
| apiKeys | 客户端密钥、作用域、模型限制、MCP 发布 |
| assistants | 默认助手、模板和快捷入口 |
| voice | 朗读、听写、设备、语言和词汇 |
| data | 存储、上传限制、归档、清理 |
| knowledge | 向量、检索、来源、同步与重建 |
| agents | 工具、授权、子任务、电脑控制 |
| sandbox | 能力检测、环境准备、访问边界 |
| debugging | 日志、导出与诊断 |
| keyboardShortcuts | 查看和配置快捷键 |
| importExport | 外部来源、项目、选择、同步与备份 |
| about | 版本、许可和组件 |

## 工作区、远程和预览

| 用户动作 | 实现位置 | 验收 |
| --- | --- | --- |
| 桌面与独立进程打开同一旧工作区、检查归属、拒绝并发写 | internal/hostenv/lock*.go、internal/workbench/workbench.go、local.go、cmd/bqtraind | 模块 TestWebAccountBoundary、TestLockedWorkspaceUnchanged |
| 首次设置、一次性码、密码与登录别名、改密、撤销其他会话、退出 | internal/native/access.go、internal/workbench/session.go、Login.vue | 实机 scripts/smoke_web.cjs，模块 TestWebAccountBoundary |
| 新增、重命名、停用、密钥和模型授权、成员隔离 | AccountSettings.vue、api_accounts.go、member.go | 两个账号相同 ID 的对话与项目互相隔离，停用后会话失效。成员工作区独立，不能操作宿主工具 |
| 选择监听地址、端口、TLS、明文确认、反向代理、自动启动、查看和注销在线会话 | web.go、AccessSettings.vue | 回环实机，Host 与来源限制已测，外部 TLS 代理待实机验证 |
| 连接其他服务、临时公网入口、工具开关、停用链接 | RemoteSettings.vue、tunnel.go | TestTemporaryLink 用本地程序模拟 [Cloudflare Quick Tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/do-more-with-tunnels/trycloudflare/)，未建立公网连接。TestRemoteChatNoTools 验证限制 |
| 训练指标、单张样张、训练结果和检查点对话试用、设置有效期、单独撤销、全部撤销 | SharePreview.vue、share.go、share_chat.go | TestTrainingShare、TestSharedModelPreview。模型试用使用本地替身，未公开权重或开启公网服务 |

## 训练与计算资源

| 用户动作 | BQTrain 入口及实现 | 验收 |
| --- | --- | --- |
| 资源预检、查看模型占用、按选择释放空闲模型、排队与取消 | 训练和导出的 ComputePlan、系统监控，compute.go | TestComputeReservation、TestComputeEviction、TestGoTrainingLifecycle 和竞态检测。共享任务只在独占任务未排队时准入，过期 PID 不能用于卸载 |
| 单机、分层与 DDP | 训练 → 运行设置，train_device.go、train_group.go | 真实双进程 CPU Gloo 优化与恢复，TestTorchTrainingObjectives/ddp |
| FSDP2、TP、PP、CP、EP、组合和分片嵌入 | train_parallel.go、train_worker.go、worker/finetune.py | TestGoTrainingParallelLayouts 在模拟设备上核对分组、掩码及冲突，TestUnslothParallelEnvironment 用独立库解析布局。CUDA、ROCm 和 XPU 多卡待实机验证 |
| 保存、载入 JSON 或 YAML 预设、凭据清除 | Presets.vue、train_preset.go | TestTrainingYAML，拒绝文档串联、标签、别名与无效类型 |
| 检查自定义代码、按版本允许、重新核验和撤销 | RemoteCode.vue、model_code.go、worker/review.py | TestReviewedModelCode 和 scripts/check_worker.py。默认关闭，执行获准代码将具有当前系统用户的文件和网络权限 |
| Laya、Clef、d1 决策训练、选择题、等级评分、真假判断和混合问题 | 模型步骤、训练记录、结构化决策，train_decision.go、worker/decision.py、systemone.go | 在不含 Studio 的独立 Python 环境测试。随机 ModernBERT 训练两步后导出 Laya 并重新加载，三类问题均有结果。Clef 训练、恢复、评分和适配器导出通过，d1 和多模态素材待实测 |
| 发布决策模型、连接外部 SystemOne | 设置 → 结构化决策 | 注册本机检查点后可单独开放 /v1/systemone。外部连接需要本次分享确认，不向其他 API 客户端转发 |
| 下载方式、断点和完整性 | 模型库与数据集下载、模型源设置，xet.go、download.go | TestXetPublicFixture 通过 [Hugging Face 下载库](https://huggingface.co/docs/huggingface_hub/guides/download) 实际传输 449599 字节并校验摘要，TestLocalSnapshotMatrix 检查 HTTP 和 ModelScope |
| 按模型授权、客户端别名、按需加载、空闲卸载、浏览器来源和本机免密 | 账户、API 密钥、网络与工具，api_policy.go | TestMLXAutoSwitch 本机实测，拒绝无权密钥和变更后的登记。TestLocalAPIOrigin 验证浏览器来源和免密范围 |

## MCP 工具清单

管理类调用需要同时满足独立完整权限密钥与属主明确发布。成员密钥和当前运行期临时密钥只有推理权限。工具名称与本机实现的对应关系见 api_mcp.go、api_actions.go。TestMCPControlScopes 验证完整客户端发现 23 项、推理客户端发现 4 项、收回权限即时生效。查询类工具已走实际路由，具体计算和外部连接还要按对应模块验收。

| 功能 | 工具名 | 最小权限 |
| --- | --- | --- |
| 工作台状态 | workbench_status | 完整 |
| 已授权模型 | list_models | 推理 |
| 加载、卸载与估算 | load_model、unload_model、plan_load | 完整 |
| 下载 | download_model | 完整 |
| 对话与向量 | generate_text、embed_text | 推理 |
| 决策 | system_one | 推理 |
| 图像与视频生成 | generate_image、generate_video | 完整 |
| 音频生成、转写、分析 | generate_audio、transcribe、analyze_audio | 完整 |
| 运行配方、查看数据集 | run_recipe、datasets | 完整 |
| 任务状态与取消 | get_job、cancel | 完整 |
| 训练与历史 | start_training、list_training_runs | 完整 |
| 导出 | export_model | 完整 |
| 媒体与音色 | list_media、voices | 完整 |

## 图像与视频训练

训练 → 生成模型和多媒体 → 模型加载选项共用 Go 的系列目录。单文件仍可用 sd-cli，完整目录和经过确认的仓库可选择 Diffusers 按任务运行。数值计算使用独立 Python 库，下载、授权、队列、资源占用、取消和结果归档由 Go 控制。视频训练只更新画面相关的目标，未提供音轨损失。

| 模型 | 验证范围 |
| --- | --- |
| SD 1.5、SDXL | 离线小模型测试入口 TestTorchDiffusionTraining |
| FLUX.1、SD3、Wan 2.1 | TestTorchFlowTraining 在独立计算环境中完成两步离线优化和恢复，FLUX.1 另以两进程 CPU Gloo 覆盖空批次 |
| FLUX.2 Klein、Z-Image、Wan 2.2 TI2V | TestTorchFlowTraining 使用随机小权重执行训练、检查点恢复、预览读取和适配器重载，再由本地媒体队列生成 PNG 或 MP4。Wan 使用开启时间步展开的微型模型 |
| FLUX.2 Dev、FLUX.3 Klein、Qwen Image、Qwen Image 2.1、Krea 2、MiniMax H3 Image、MiniMax H3、LTX 2 / 2.3、LTX 2.5 | scripts/check_flow_models.py 使用独立 Diffusers 的小型 Transformer 及构造的文本条件、布局验证前向、损失与 LoRA 梯度。完整编码器、官方权重和部署仍待实测 |
| MOSS Image | 仅在用户授权后执行 [模型作者提供的管线](https://huggingface.co/OpenMOSS-Team/MOSS-Image-SFT)。使用内容指纹与隔离的临时模型目录，未启动第三方仓库脚本，真实权重待实测 |

TestDiffusionFamilies、TestDiffusionPlanDevices 检查模型选择、部署基座、帧数、分辨率与 GPU 数量。CUDA 量化加载、层交换和编译有独立运行条件，未在本机加速卡验证。

## 对话、项目与账户补充验收

| 用户操作 | 实现位置 | 已验证的路径与限制 |
| --- | --- | --- |
| 成员工作区、仓库与组织授权、自有 API 密钥、借用宿主模型 | member.go、member_workspace.go、MemberHub.vue | TestMemberModelBoundary、TestMemberTrainingWorkflow。两个浏览器账号隔离，小型本机模型训练、导出、重新加载和撤权。成员不能访问宿主目录、终端或凭据。删除成员后工作目录移到归档 |
| 发送队列、重排、暂停、打断、切换分支 | PromptQueue.vue、chat_queue.go、chat_compose.go | TestPromptQueueTransactions、TestProviderBrowser。取出排队项和保存提问使用同一事务。仅打开该对话时自动继续，切换模型或工具后暂停 |
| 临时对话、记忆、上下文估算、分支摘要、撤销摘要 | ContextPanel、chat_context.go | TestChatContextMemory、TestProviderBrowser。临时消息未写入聊天表。不支持精确分词的模型显示估计值，学习记忆默认关闭 |
| 文件和书签、回退、文件冲突检查、撤销回退 | ChatCollection、chat_rewind.go | TestChatRewind、TestLocalScratchTools。仅覆盖本次工具执行前后可追踪的工作区文件，单文件快照 4 MiB，总计 32 MiB。跳过项会显示原因 |
| 浏览标签、书签、访问历史、Cookie、工具审批、HTML 与 React 作品 | internal/browse、BrowserPanel.vue | TestPrivateChromium、TestBrowserPreferencesAndScope、TestProviderBrowser。使用独立临时 Chromium 测试点击、预览、网络限制。需要 Chromium 系浏览器，默认不读取日常用户配置。作品预览禁用外网 |
| 改写预览、撤销、起草助手、编辑与续写、保存分支 | PromptEnhance、ReplyEditor、chat_compose.go | TestComposeReviewAndBranch、TestProviderBrowser。使用回环测试提供商，工具和引用不复制给新分支，原始回复可回看 |
| 卡片、头像、世界书、备用开场白、身份与群组、模板和首选项 | People、Lorebook、PersonSettings、person_cards.go、person_settings.go | TestPersonPortableCards 和 TestDesktopWorkspace。支持 [V2 角色卡](https://github.com/malfoyslastname/character-card-spec-v2/blob/main/spec_v2.md) 的 PNG 和 JSON 导出，导入 [V3 卡片](https://github.com/kwaroran/character-card-spec-v3/blob/main/SPEC_V3.md) 与 CHARX 的卡片正文和内嵌头像。忽略外部脚本和未支持资源，不自动授予导入助手工具权限 |
| 工作区技能、项目范围、可选个人技能、同名覆盖、定时任务授权 | Skills、SkillPicker、skill_catalog.go、task_tools.go | TestSkillSourceScope、TestSkillScheduledGrant、TestAgentTask 与浏览器测试。目录和外部发送确认绑定文件版本，任务改动后需重新授权。只读取 SKILL.md，不安装附加脚本 |
| 项目文件夹、子文件夹、移动、置顶、未读、按项目导出 | ProjectIndex、ProjectExport、project_groups.go、chat_archive.go | TestProjectGroupingAndArchive、TestNativeWorkspaceBrowser。移动分组不移动磁盘目录。合并 JSON 和分对话 ZIP 包含内嵌附件及分支，不含外部原件 |
| 查看历史、工作树、恢复、差异、起草中文提交说明、打开合并请求表单 | SourceControl、DiffViewer、project_git_review.go | TestWorkspaceProjectGit、TestProjectReviewAndDraft 用临时仓库验证，起草默认仅含名称和状态，敏感和大型文件被排除。可打开 [GitHub 创建表单](https://docs.github.com/en/pull-requests/reference/using-query-parameters-to-create-a-pull-request) 或 GitLab.com 表单，没有向外部仓库提交、推送或创建合并请求 |
| 独立知识库与项目链接目录、索引、同步、重建和取消 | Knowledge、project_sources.go | TestBookSources、TestWorkspaceProjectSources。服务端来源可在 BQTRAIN_RAG_SOURCE_FOLDERS 中填绝对路径的 JSON 数组。自动同步每分钟检查，检索和进入页面时也会检查。撤回来源停止读取原件，移除关联会删除该目录的索引 |
| 图片、扫描版 PDF、配方文档切片、视觉模型描述 | internal/recognize、document_ocr.go、DocumentOptions | TestLocalOCR、TestOCRIngestion。macOS 在本机用 [Vision](https://developer.apple.com/documentation/vision/recognizing-text-in-images) 识别真实生成的 JPEG、PNG 和纯图片 PDF。其他平台使用 [Tesseract](https://tesseract-ocr.github.io/tessdoc/Command-Line-Usage.html)，扫描 PDF 还需 Poppler，已测 TSV 行解析。图片描述另需支持图片的已加载模型 |
| 检测语言、双向翻译、长文分段、字幕、图片叠加、历史、朗读和听写 | Translate、ImageTranslation、translate.go | TestTranslationSegments、TestTranslationDispatch、TestProviderBrowser 使用测试模型验证流式返回、原始时间轴与图片文本行归位，未评价实际翻译质量。图片以原有识别框叠字，听写需要本地转写模型 |
| 对话目录、列出和编辑文件、逐项授权项目文件、向用户提问 | ChatDirectory、agent_files.go、chat_directory.go | TestChatDirectoryEdits、TestApprovedProjectFiles、TestInteractiveQuestion。审批校验项目版本和会话，后台任务不能伪造回答 |
| 沙盒探测、运行时安装、限制设置、文件差异 | SandboxSettings、internal/isolate、sandbox.go | TestSandboxOptions 与隔离进程测试。macOS 实测时间、文件和内存控制，Linux 使用 bubblewrap，Windows 使用 [Microsoft MXC](https://github.com/microsoft/mxc/blob/v1.3.0/schemas/stable/mxc-config.schema.1.0.0.json) 与作业对象，后两者仅交叉编译或验证配置及归档 |
| 电脑操作、单窗口选择、信任和禁止列表、坐标、紧急停止 | ComputerSettings、internal/desktopctl、computer.go | TestComputerWindow、TestComputerAgentFrames、TestProviderBrowser 用模拟窗口验证单轮授权、只读、版本锁定、审批、坐标转换、撤销和防重放。仅桌面本机可操作。macOS 14+ 使用 [ScreenCaptureKit](https://developer.apple.com/documentation/screencapturekit/scscreenshotmanager)，Windows 仅支持响应窗口消息的应用，Linux 需要 X11、xdotool、ImageMagick。没有读取实际桌面或发送实际按键 |

## 运行环境与模型加载

| 用户操作 | 实现 | 验收范围 |
| --- | --- | --- |
| 训练库自动检测、指定平台、切换解释器 | 运行环境、hostenv/training.go、training_environment.go | TestTrainingEnvironment 在 Apple 芯片临时目录安装完成，导入 PyTorch 2.14.1、MLX、MLX-VLM、Transformers 5.18.0、Laya 与 Unsloth 核心后验证没有 studio 模块。TestTrainingWheelResolution 解析 Linux x64 上的 CPU、CUDA 12.8 / 13.0、ROCm 7.2、XPU 及 Windows x64 上的 CPU、CUDA 12.8 / 13.0、XPU。Windows 使用普通 TorchAO wheel。未实测独显硬件 |
| 可选引擎安装、进度、取消、修复、更新、回退、移除 | 模型库 → 推理引擎、internal/engines、managed.go | TestEngineLifecycle、TestEnginePublishedArchives、TestManagedEngineBoundary、TestStrataLifecycle。核对和解包 8 组上游文件，在 Mac 临时工作区两次安装 Strata 控制程序、确认版本、回退并移除。没有安装模型引擎包、修改 WSL 或在其他系统执行二进制文件 |
| 指定设备、并行方式、精度、上下文、KV、种子、草稿层 | ModelLauncher、managed_args.go、managed_launch.go | TestManagedEngineSession 在测试进程验证请求、令牌、取消和资源租用。用 uv 解析 Linux [vLLM](https://docs.vllm.ai/en/latest/cli/serve/) 0.35 CUDA、0.30 ROCm 7.2、0.34 ROCm 10、[SGLang](https://github.com/sgl-project/sglang/tree/v1.0.0/python/sglang/srt/arg_groups/fields) 1.0.0 和 [TabbyAPI](https://github.com/theroyallab/tabbyAPI/tree/263a74089a418e02405573278d215287511dbe5d) 的 GPU 依赖。SGLang 独立使用 Python 3.12，不支持加载时 INT8 转换。Windows vLLM 和 SGLang 需要专用 WSL2。各引擎的实际 GPU 加载待验证 |
| NPU 目录、ONNX Hybrid、Q4NX 本地路径、功耗和图像分块 | NPUModels、npu.go | TestManagedEngineOfficialNPU 检查 [FastFlowLM 1.0.17](https://github.com/ROCm/FastFlowLM/releases/tag/v1.0.17) 的 61 项和 [Lemonade 2026.52.0](https://github.com/lemonade-sdk/lemonade/releases/tag/v2026.52.0) 的 42 项聊天配置。仅检查公开发布包所列条目，未在 XDNA 2 上测试。FastFlowLM 的本机回环端口不具备其他引擎的启动密钥隔离 |
| 视觉模型、内嵌图片、对话模板、图片词元、流式返回、兼容 API | inference_worker.py、openai.go | TestLocalVisionInference 在 PyTorch CPU 和 Apple MLX-VLM 跑小型随机 LLaVA 模型。纯文字 8 词元、附图 26 词元，服务端和 API 均生成 3 个词元。拒绝外部图片路径。仅验证计算和传输 |
| 工具回复解析、结构化输出和自定义代码快照 | worker_tools.go、managed_model.go | TestWorkerToolApproval、TestWorkerFunctionFrames、TestManagedEngineModelPin。工具必须产出完整的 JSON 或 XML 函数标记，未识别的模型格式无法保证可调用。JSON 模式为提示加结果校验，不能强制每次解码都成功 |
| MLX 缓存、草稿推测、加载时量化 | mlx_features.go、inference_worker.py | TestMLXDraftAndKV 用独立 Python 和小模型实测 4 位权重、TurboQuant 3.5 位 KV、草稿和重复请求。仅普通全注意力缓存转换，滑动窗口与循环层按模型保留 |
| GGUF 多适配器、移除、设置缩放、驻留时更新 | lora.go、ResidentAdapters、ModelLauncher | TestLiveGGUFAdapters 使用 llama-server 10488 和随机模型加载两份适配器，进程内更新强度后继续生成；旧版本请求和错误基座被拒绝。支持 [llama-server 适配器接口](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md#get-lora-adapters-get-list-of-all-lora-adapters) 的版本可用 |
| 命名参数、固定使用、历史加载、单模型空闲卸载 | model_profiles.go、LaunchProfiles | TestModelProfiles、TestPerModelExpiry、TestEngineManagerBrowser。配置和固定项同一事务保存。临时授权不写入偏好。0 禁用单模型计时，留空采用全局计时 |

### 多媒体的图像与视频操作

| 可见操作 | 实现 | 核对记录 |
| --- | --- | --- |
| 文字选区、排除、反选、画笔、蒙版撤销与手工修补 | media_assist.go、mask_worker.go、VisualAssistant、MaskEditor | [CLIPSeg](https://huggingface.co/CIDAS/clipseg-rd64-refined) 与 [SAM 3.1](https://huggingface.co/unsloth/sam3.1) 实机。TestPublicMaskSegmenter、TestPublicSAM31 用合成红圆检查正反选区与原图逐像素交并比，分别为 0.953 和 0.999。仅代表该测试图片。[SAM 3](https://huggingface.co/facebook/sam3) 需自行申请模型权限 |
| 提示词增强、布局框、预热、释放与预览应用 | media_assist.go、VisualAssistant | TestLocalPromptEnhancer 在 llama.cpp 载入 [Klein PUP Q4_K_M](https://huggingface.co/unsloth/flux-3-image-klein-pup-GGUF) 和 FP16 投影，分别传文字与附图提示。TestBorrowedPromptEnhancer 验证借用的对话进程不会随辅助模型释放。TestMediaProviderBrowser 检查外部兼容服务预览、应用、恢复与蒙版编辑 |
| 原图放大、二次重绘、自动定位修复 | media_upscale.go、media_detail.go | TestPublicUpscale 用 [Swin2SR 轻量](https://huggingface.co/caidas/swin2SR-lightweight-x2-64) 和 [经典](https://huggingface.co/caidas/swin2SR-classical-sr-x4-64) 权重检查尺寸与颜色。TestDetailPass 将 CLIPSeg 选区送进小型随机 SD 模型，改变 4989 个像素，选区外 0 处改动。TestMediaGridEdit 检查涂抹与蒙版顺序 |
| 采样、CFG、变体、预览、ControlNet 和精度 | media_condition.go、worker/render_options.py、worker/render_accelerate.py | TestVisualPipelineOptions 在小型随机 SD 1.5 管线生成 7 次，验证去噪预览、控制图、蒙版局部重绘和 CPU INT8 量化。多 GPU 可见性与显存预算由 TestMediaGridDevices 验证。实际多卡、GPU 专用精度、编译器和可选内核需要对应设备 |
| 单图、合批、视频双路引导、性能比较 | media_benchmark.go、worker/render_compare.py | TestRenderingBenchmarks 跑 CPU 小型 SD 与 Wan 2.2。预热后按同一组种子比较两种执行方式，输出用缩略图均值绝对误差检查。测试不将测速生成的素材写入图库，实测的单次比值不代表其他模型的性能 |
| 自定义预设、参数网格、逐张停止 | media_presets.go、media_grid.go、media_queue.go | TestMediaGridPresets、TestMediaGridStop、TestMediaLocalCLIs。逐张停止保留已有图片，取消会清理本任务输出。网格支持两个轴，最多 64 个组合。预设仅保存生成参数和用户选择保留的提示词 |
| SD 和 SDXL 提示词权重、长提示词与 SafeTensors 文本嵌入 | media_prompt.go、worker/render_prompt.py、VisualTokens | TestPromptEncoding 使用两种小模型和自制嵌入，测试多窗口、正负提示词和权重。TestMediaGridWeights 验证括号、转义、嵌套、分段与边界 |
| 关键帧、片段续写、参考图、参考视频与音轨、GIF 和 WebM | media_condition.go、worker/video_io.py、media_codec_worker.go | TestTorchFlowTraining 的 Wan 2.2 子用例实测图生视频。TestPyAVGallery 以带音轨的 24 帧合成片检查开头与结尾五帧、音频截取、时间点取帧与转码。检查过 [H3](https://huggingface.co/MiniMaxAI/MiniMax-H3) 三种工作流的组件索引和分区，未运行全量 H3、LTX 或 Cosmos 权重 |
| 视频风格迁移、预览、取消、清理和依赖 | media_restyle.go、media_transfer.go、media_cosmos.go、Restyle | TestPyAVRestyle 用 Go 线稿滤镜实测输入、边缘、结果 MP4 和重新导入。另支持本机 sd-server 和 [Cosmos 3 控制视频](https://huggingface.co/docs/diffusers/main/api/pipelines/cosmos3)。TestCosmosAddon 实测 [cosmos-guardrail](https://pypi.org/project/cosmos-guardrail/) 隔离安装、导入和下载清单。生成前需要自行获得 [NVIDIA 权重](https://huggingface.co/nvidia/Cosmos-1.0-Guardrail) 访问权并准备 Qwen3Guard。未代用户接受许可，未做全模型迁移实测 |

## 音频与语音设置

| 可见操作 | 本机实现 | 核对记录 |
| --- | --- | --- |
| 引擎安装、修复、回退、移除 | internal/engines/audio.go、phonemes.go、ManagedEngines | TestMediaEngineInstall 在 Mac 上安装并自检 [audio.cpp 0.9.9](https://github.com/0xShug0/audio.cpp/releases/tag/v0.9.9) 和 [whisper.cpp](https://github.com/ggml-org/whisper.cpp)，随后移除。TestMediaEngineArchives 校验 7 组桌面发行包与 [eSpeak NG 二进制和数据](https://pypi.org/project/espeakng-loader/0.2.4/)。其他系统只验证下载包。音频引擎的子进程单独设置库搜索目录 |
| 选用、下载、精度、设备、上下文和取消 | media_stt.go、speech_download.go、media_audio_catalog.go、AudioWorkspace | 按当前仓库清单和文件选择确认下载。[audio.cpp 模型库](https://huggingface.co/audio-cpp/audio.cpp-gguf) 用指定权重和配套音色文件，启动时重新核对。Go 负责引擎租用、资源排队和取消，音频工作区与对话驻留模型分开 |
| 转写、说话人、英语翻译、时间轴和字幕 | media_recognition.go、media_speakers.go、worker/voice.py、Transcripts | TestSpeechPackages 分别用 Transformers Whisper、whisper.cpp、llama-mtmd-cli 和 audio.cpp Moonshine 实测离线转写。TestSpeechDiarization 使用两个系统合成声音和 Sortformer 识别三次交替发言。没有原生时间轴时标记为估算，可重命名说话人并导出 SRT 和 WebVTT。英译需 Whisper 或兼容服务 |
| 朗读、已保存音色、样本、克隆、转换与编辑 | media_audio_cli.go、LocalVoice、AudioInput | TestAudioCatalogAssets 用本地 CPU 实跑 Kokoro 中文、Piper 和 Pocket TTS 英文、MOSS Nano 克隆、Chatterbox 换声及 DotTTS 编辑。测试输入为合成朗读。编辑后用 Whisper 复核指定单词由 local 改为 new。模型、语言和音色的其他组合未逐一测试 |
| 生成音效、音轨分离、使用原录音与下载整组 | media_audio_group.go、Gallery | 实测 Stable Audio 3 Small SFX 生成 4 秒雨声音效，HTDemucs 生成 4 轨。TestAudioGroupLifecycle 检查来源删除、整组 ZIP、删除时资源库事务失败后恢复全部文件及标记。TestAudioCLIMatrix 覆盖 ACE-Step、FireRedAudio、Vevo2、Seed-VC 等调用参数，未运行这些完整模型 |
| 分析、静音边界、裁剪、采样率、响度与声道 | media_levels.go、media_resample.go、AudioInput | TestAudioLevelTools 通过 997 Hz 测试信号检查峰值、静音边界、声道转换、标准化和原文件保护。单双声道响度计算参考 [ITU-R BS.1770-5](https://www.itu.int/rec/R-REC-BS.1770)，显示的真峰值为四倍插值估算。静音边界由信号能量估算，不能判断语音内容 |
| 听写、词表、记录、试听、系统和外部语音 | media_dictation.go、VoiceSettings、DictationHistory、PersonEditor | TestVoiceSettings、TestVoiceSettingsProvider、TestMediaProviderBrowser。用浏览器模拟麦克风验证拒绝、取消、临时对话、词表替换、保存和清除。实测在浏览器选用 Kokoro 并读回生成音频，未访问真实麦克风。外部听写和朗读在发送前提示，并检查提供商版本 |

## 数据配方

| 可见操作 | 本机实现 | 核对记录 |
| --- | --- | --- |
| 选择校验器、语法、静态检查与代码形式 | internal/recipe/format_validation.go、script_validation.go、RecipeColumn | TestRecipeFormatChecks、TestRecipeValidationBrowser 使用 JSON、Markdown、JS、TS、JSX、TSX。代码由 esbuild 和 Tree-sitter 本地解析，不运行用户代码。静态规则检查未使用变量、不可达语句、自赋值等，与 Oxlint 的完整规则集和提示文字有差异。导入的 local_callable 只识别指定内置检查器 |
| 过滤无效行、丢弃种子列、结构转换、实时预览、隐藏列 | RecipeSeed、RecipeJob、recipe_job.go | TestRecipeFilterValidation、TestRecipeValidationBrowser。失败行可保留报告或跳过后续生成。显示列不改变导出的数据。正式任务预览最多 500 行及 8 MiB，完整结果分片保存 |
| 质量统计、逐列输入输出、纠错和模型调用 | recipe_metrics.go、recipe_runtime.go | TestRecipeModelColumns 用模拟端点验证多轮纠错累计、计量缺失、工具审批和校验。无计量信息时显示空缺 |
| GitHub 采集、限流提示、恢复与取消 | recipe_github.go、RecipeJob | TestRecipeGithubProgress、TestRecipeGithubCancel 用模拟 GitHub 响应验证分页、评论、权限失败、按 [GitHub 额度限制](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) 等待和中止。地址限制在 GitHub API，不沿用返回的外部链接 |
| 本机模型选择、按需加载、向量列和 Hub 发布 | recipeLaunch.ts、RecipeModels、recipe_runtime.go、recipe_publish.go | TestRecipeWorkspaceEmbedding 使用隔离环境内的随机小模型，检查两条记录各有 64 维单位向量。TestRecipeResident 验证驻留请求。TestRecipePublishProtocol 和 TestRecipePrivatePublishBoundary 只使用本地模拟端点，未向外部发布数据集 |
### 应用连接、MCP 与编辑器

| 用户操作 | Go 与界面 | 验收和边界 |
| --- | --- | --- |
| 自定义连接、应用目录、测试、批量检查、权限、清除和迁移 | Connectors、ConnectorForm、mcp_catalog.go、mcp_import.go | TestConnectorBrowser 用临时账户完成导入、启停和清除。TestMCPImportLifecycle、TestMCPImportLocal、TestMCPImportTokenChange 验证 JSON / JSONC、TOML、YAML、命令与 URL。扫描只在手动确认后读取支持的本机配置。导入项初始停用。 |
| [OAuth 授权](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization)、动态注册、授权码、刷新、切换账户、共享客户端配置 | mcp_discovery.go、mcp_oauth.go、mcp_accounts.go | TestConnectorLogin 使用本机模拟发行方检查回调、PKCE、重复提交、并发刷新和撤销。TestConnectorGoogleClients 验证整组更新与冲突回滚。客户端配置可以复用，登录和授权相互独立。 |
| 26 项应用目录，HTTP、旧版 SSE、stdio 和直接 API | mcp_direct.go、mcp_operations.go、mcp_metadata.go | TestConnectorCatalog 和 TestConnectorDirectCatalog 检查目录以及九个应用的 38 项操作，包括 [Discord](https://docs.discord.com/developers/resources/message)、[Telegram](https://core.telegram.org/bots/api)、[Dropbox](https://developers.dropbox.com/dbx-file-access-guide) 与六个 Google 服务。HTTP 使用替身测试，未登录真实第三方账号。11 项写操作必须逐次批准。其余应用依赖提供方公布的 MCP 端点和授权条件。 |
| [MCP 应用](https://github.com/modelcontextprotocol/ext-apps/blob/main/specification/2026-01-26/apps.mdx)、图片映射和项目限制 | ConnectorApp、mcp_app.go、internal/browse/app.go | TestConnectorBrowser 在本机私有 Chromium 进程中实测初始化、拒绝、允许一次和外链拒绝。仅执行自包含的应用资源，禁止直接联网。TestConnectorImage 验证仅可传本条消息附带的单张图片，不能读取任意路径。 |
| 编辑器、场景扩展、视口同步和手势 | EditorPreview、mcp_editors.go、mcp_scene.go、editor_adapters | 支持 [Figma](https://developers.figma.com/docs/figma-mcp-server/local-server-installation/)、[Roblox](https://create.roblox.com/docs/studio/mcp)、[Unity](https://github.com/CoplayDev/unity-mcp)、Unreal、Godot 和 Blender。除 Figma 外，提供可选场景适配器。Go 端管理一次性配对、对话范围、命令和断线清理。TestConnectorEditorBlender 通过真实 bpy 5.3.1 配对增改并读回场景。TestConnectorEditorGodot 在 Godot 4.8 无头编辑器加载插件并实测网格修改。TestConnectorEditorPairing / Unreal 使用本机协议替身。Unity、Roblox、Unreal、Figma 和实际图形视口仍需对应桌面软件验证。 |

只有安装扩展的编辑器会载入它所需的宿主脚本。服务不会在启动时运行编辑器、扫描个人配置或安装插件。模型工具不能发送任意代码给场景扩展。选择第三方 MCP 服务时，其实际能力由用户启用的服务和工具决定。
### 编程助手、账户提供商和协议

| 操作 | 本机实现 | 验收 |
| --- | --- | --- |
| 选择编程助手、查看 PATH、生成命令和客户端配置、转发参数、预览、保留独立目录 | 设置 → 编程助手、cmd/bqtraind、internal/agentcli | TestAgentProfiles、TestAgentRelay、TestAgentPreview、TestAgentProcess。覆盖 Claude Code、Codex、VS Code、DeepSeek Harness、OpenCode、Hermes、OpenClaw、Pi、Vibe、Antigravity。进程测试使用独立替身，未调用个人开发工具。 |
| 使用已加载模型、按需加载本地模型、连接其他服务、委派问题 | agent_clients.go、internal/agentcli/delegate.go、gateway.go | TestClientModelLocal 在 Apple 芯片启动 MLX 模型并调用两种协议，验证退出清理。Claude Code 和 Codex 以仅限文本的 MCP 工具处理委派。OpenCode 提供独立子助手配置。按需启动通过 Go 加载模型，真实第三方 CLI 的版本兼容性需分别验证。 |
| [Responses](https://developers.openai.com/api/docs/guides/function-calling)、[Messages](https://platform.claude.com/docs/en/build-with-claude/streaming)、Chat Completions、Gemini 格式适配 | api_protocol.go、api_protocol_output.go、openai.go、gemini.go | TestClientProtocolSDK 使用 OpenAI Python 3.76.1 和 Anthropic Python 2.25.0 连接本机服务，实测普通、流式、工具返回和计数。Responses 不保存对话，调用方须传入历史。Gemini 是客户端启动器的兼容接口，计数使用估算。 |
| Claude Desktop 检测、选择、断开、恢复 | DesktopGateway、claude_desktop.go、internal/desktopprofile | TestProfileLifecycle、TestProfileConcurrency、TestProfileRefusals、TestClientDesktopGateway 通过临时目录和模拟桌面进程验证。仅用于支持第三方推理网关的客户端，未修改真实用户配置，未验证实际安装的桌面客户端。 |
| 模型提供商、价格、能力和订阅 | Providers、ProviderInfo、provider_*.go | 32 项目录。29 个兼容预设均使用本机模拟接口测试，实际协议支持取决于服务。另有 [ChatGPT 登录](https://developers.openai.com/siwc/token-sharing-open-source/sign-in)、[GitHub Copilot](https://docs.github.com/en/copilot/how-tos/copilot-sdk/auth/authenticate) 和本机 Claude Code 文本模式。TestSubscriptionChatGPT、TestSubscriptionGitHub、TestProviderAccountsBrowser 验证模拟授权、模型范围、配额入口和取消。未使用第三方真实账户。 |

## 应用迁移、同步和备份

| 用户动作 | 实现位置 | 验收 |
| --- | --- | --- |
| 选择本机来源或离线副本、扫描项目与最近对话、查看指令和 MCP 配置 | 设置 → 导入与导出、internal/transfer、history_transfer.go | TestLocalTextSources、TestLocalSQLiteSources、TestInertImports 覆盖 Claude Code、Codex、Cursor、DeepSeek Harness、Gemini CLI、Hermes、Jan、LM Studio、Ollama、OpenCode、Pi 和旧工作区备份。用临时 JSONL、Zstandard、SQLite 和活动 WAL 数据验证，未扫描用户安装数据 |
| 选定会话和项目、追加全局记忆、导入停用的连接器、启动和定期同步、暂停和移除来源 | history_sync.go、ImportSettings | TestHistoryImportSync、TestHistoryImportGuards、TestHistoryTransferBrowser 验证重复同步、改写分支、保留本地编辑与删除、单独确认恢复、回滚、凭据脱敏及目录更换。仅本机所有者可配置，项目使用独立目录，关联外部文件夹仍需从项目页授权 |
| 批量读取文件或文件夹、检查解析异常、设置过滤项、合并下载或分文件 ZIP、重新导入 | ImportHistory、ArchiveSelection、chat_archive.go、documents.go | TestTransferDocs、TestHistoryFilesRoundTrip、TestHistoryFilesBatchAtomic 和临时 Chrome 的 TestHistoryTransferBrowser。覆盖 JSON / JSONL / NDJSON、CSV、Markdown、ZIP，识别部分损坏文件和无效父消息。JSON 备份用于恢复分支和项目，Markdown 只用于阅读，单个文件解压后最多 64 MiB |

## 个人资料和对话侧栏

| 用户动作 | 实现位置 | 验收 |
| --- | --- | --- |
| 显示名称、称呼、内置头像和上传照片、头像形状、自定义问候图文和隐藏 | ProfileSettings、profile.go、ProfileImage、Chat | TestOwnerProfilePreferences 和 TestHistoryTransferBrowser 验证登录身份不变、拒绝旧版本写入、上传与删除、刷新后恢复。图片转为静态 PNG，称呼默认不发送到外部 |
| 每日、每周、累计活跃度，连续天数、缓存、模型排名、训练指标、CSV | UsageStats、profile_usage.go、chat_stats.go | TestProfileUsageTotals、TestProfileUsagePublicBoundary、TestClientProtocolSDK 和 TestHistoryTransferBrowser 覆盖跨夏令时、成员隔离、训练指标去重和图表切换。API 仅汇总成功调用的计数，排除预览和单独分词，旧版缺失用量不会按字符数补算 |
| 分支旁聊、历史、撤销删除、待办、工具活动、文件、变更、研究、参数、固定与调整宽度 | ChatWorkPanel、SideDiscussion、ChatPlan、chat_side.go、chat_panel.go | TestSideChatBoundary、TestSideChatPlanApproval 和 TestProviderBrowser 使用临时本地提供商验证外发前预览、审批、清单冲突、重开与独立保存。旁聊引用选中分支最近的可见文字，排除其他分支、内部角色消息、系统提示、工具、附件与思考内容 |

## 训练流程补充验收

本节和后续表格记录无 GPU 的模块验收。浏览器测试使用临时账号和工作区、合成事件或本机模拟服务。设备、供应商、系统设置和第三方账号未因这些测试发生实际切换。前文的实机记录属于不同阶段。

| 操作 | 实现位置 | 验收与边界 |
| --- | --- | --- |
| 独立启动与工作区兼容 | cmd/bqtraind、service.go、check_independence.py | `make check-independence` 检查 Go 依赖、Python 导入、外部启动和前端依赖。TestFreshOwnerWorkspace、TestLegacyOwnerContent、TestLockedWorkspaceUnchanged 覆盖新建、旧数据和锁冲突 |
| 验证工作区路径、明确选择旧数据备份 | hostenv/config.go、transfer/source.go | TestDedicatedWorkspacePath、TestLegacyBackupNeedsSelection、TestDesktopWorkspaceChoice 包括父目录链接和未创建的目录 |
| 安装、修复和切换训练环境 | TrainingInstall、hostenv/install.go | TestTrainingFlavors、TestTrainingCandidateCommit 使用安装器替身，验证隔离目录、配置写入失败与旧解释器保留 |
| 搜索模型或数据集、显示访问限制、读取推荐配置、选择本地基座 | TrainingHub、TrainingMemory、train_catalog.go | TestTrainingCatalog、TestTrainingLocalChoices、TestMemberTrainingCatalog、TestTrainingHubShorthand 核对模型与数据集短名称、完整 ID、服务地址与凭据 |
| 在线来源权限、脚本检测、固定远程数据集版本、训练目标边界 | SourceSummary、train_access.go、train_validation.go、worker/samples.py | TestTrainingAccessChecks、TestTrainingAccessBeforeWorker、TestTrainingObjectiveBounds、WorkerOptions.test_verified_dataset_revision。使用模拟 Hub 和工作进程 |
| 估算显存、查看缓存和下载状态、确认重新获取 | SourceSummary、train_cache.go、train_device.go | TestTrainingSources、TestTrainCacheAdvisory、TestDatasetPinnedPreview。只读缓存查询不联网，特定快照不会自动换源 |
| 拖入训练与验证文件、指定分隔符、读入 Pandas JSON、预览和选择分片 | FilePaths、datasetUpload.ts、dataset_hub.go | TestDatasetUploadLifecycle、TestDatasetDelimitedAndColumnar、TestTrainingChartBrowser 用合成 JSONL、CSV 和列式 JSON 样本 |
| 有效批次、行数与步数建议、手动应用推荐配置 | StepGuidance、ModelStep、train_guidance.go | TestTrainStepGuidance、TestTrainingChartBrowser 涵盖分片、切片、验证集、数据并行和生成组 |
| 独立服务中的训练与恢复 | scripts/smoke_web.cjs、scripts/smoke_service_training.cjs | `make check-service-training` 从临时账号上传数据，实际运行 Go 调度，刷新浏览器恢复任务，停止保存后从第 2 步恢复至第 4 步。计算事件与权重为模拟数据，导出逐字节核对 |
| 启动确认、取消预检及并发重试 | session.ts、training.go、train_request.go | TestGoTrainingConcurrentStart、TestGoCancelDuringValidation、TestGoTrainingLifecycle 检查申请复用与进程回收 |
| 下载进度、断点续训计时、监控卡片和分层卸载 | ActiveSummary、OffloadPanel、train_meter.go、train_group.go、worker/offload.py | TestTrainingTransferMeter、TestTrainingResumeRate、TestParallelOffloadStatistics、TestOffloadRejectStale。分层统计用模拟进程采样，不代表实机吞吐 |
| 历史和实时曲线、奖励、验证损失、对数轴、平滑、分位数、CSV 与结束通知 | Monitor、Trend、CurveSettings、Activity、train_history.go、training_activity.go | TestTrainingChartSettings、TestSparseTrainingHistory、TestTrainingNotices、TestNotificationContent、TestTrainingChartBrowser |
| 结构化决策的表单、双语示例、原始请求、计数、已发布模型与 cURL | DecisionPreview、DecisionQuestion、SystemOne、decision_preview.go | TestDecisionPreview、TestDefaultDecisionClient、TestTypedDecisionPayload、TestDecisionFormBrowser 检查输入及结果结构、示例切换、接口权限与凭据隐藏 |
| 从对话提取训练问答、预览、去重、保存、下载、进入训练或配方 | TrainingSelection、chat_training.go | TestChatTrainingCorpus、TestHistoryTransferBrowser 核对分支、工具与附件排除、确认后内容变化 |

## 对话与交互补充验收

| 操作 | 实现位置 | 验收与边界 |
| --- | --- | --- |
| 临时聊天、显式保存、按模型保存采样参数、自动标题、项目附件选择 | ChatPreferences、ProjectAttachments、chat_preferences.go | TestChatSampleSettings、TestProjectAttachmentSharing、TestFirstMessageTitle、TestConversationBrowser |
| 分享运行参数、导入预览、多卡顺序与按权重分配 | LaunchTransfer、LaunchDevices、model_transfer.go | TestModelProfileTransfer、TestEngineManagerBrowser、catalog.test.mjs 验证仅传递允许的字段、导入前不写偏好、模拟双卡换序 |
| 预估模型占用、整理输入区菜单、粘贴转附件、引用旁聊、资料库选取与轮次导航 | ModelCapacity、picker_memory.go、ComposerMenu、QuoteList、TurnNavigation | TestPickerMemory、TestPickerBrowser、TestProviderBrowser、TestConversationBrowser |
| 拖入本机 GGUF 或上传网页文件 | ModelDrop、model_drop.go | TestDroppedGGUFDesktop、TestDroppedGGUFUpload、TestConversationBrowser 使用合成文件头，未启动真实模型 |
| 编辑、续写、导出和保存为项目资料，返回分支起点、浏览子对话 | ReplyEditor、Timeline、chat_compose.go、history_fork.go | TestComposeReviewAndBranch、TestChatForkNavigation、TestChatForkFlatImport、TestConversationBrowser。双模型只复制所选栏，分支前缀不含同级回复 |
| 中断、停止、输出或上下文上限、空回复、首字与解码统计 | chat_finish.go、chat_stats.go、events.ts、metrics.ts | TestChatFinishReason、TestChatFinishStored、TestChatStatsReopen、TestChatStatsPromptAndDraft、protocol.test.mjs 验证持久事件和临时流 |
| 个人与项目记忆范围、系统指令、上下文占用、按模型压缩偏好 | ContextPanel、MemorySettings、chat_memory.go、chat_context.go | TestChatMemoryScopes、TestGlobalChatPrompt、TestContextPreferenceScope、TestConversationBrowser |
| 单个或批量移动、归档、已读、沙盒清理与原目录保护 | ThreadEditor、History、ChatData、chat_bulk.go、chat_cleanup.go | TestMoveConversationPair、TestReopenWorkingFolder、TestChatCleanupTransaction、TestChatCleanupLinkedPaths、TestHistoryTransferBrowser |
| 图片缩放、定位、保存、复制，链接和会话文件菜单 | ImageViewer、ResourceMenu、workspace_file.go、browser_link.go | TestCanvasPNGValidation、TestWorkspaceFileDesktopScope、TestWorkspaceFileCommands、TestPublicLinkDownload、TestConversationBrowser。剪贴板和系统打开动作使用替身 |
| 作品预览、控制台、外部静态资源、搜索图片与网页正文 | BrowserPanel、internal/browse、tool_fetch.go | TestPreviewBroker、TestPreviewResourcePolicy、TestSearchCitationImages、TestPublicText、TestConversationBrowser。离线预览和允许外部资源的预览分开运行 |

## 工具和客户端补充验收

| 操作 | 实现位置 | 验收与边界 |
| --- | --- | --- |
| 调用次数、结构化参数修复、纠错提醒、去重和输出限制 | ChatSettings、tool_calls.go、tool_limits.go | TestToolArgumentRepair、TestAgentAutomaticRetryAndDedup、TestToolBoundary。修复和重试后仍受审批与权限检查 |
| MCP 工具延迟发现、分页和选择 | tool_catalog.go、agent.go | TestToolCatalogPaging、TestToolCatalogDiscovery、TestDesktopAgentBrowser |
| Python 与终端在沙盒中后台执行、查询输出和停止 | CodeActivity、code_runs.go、internal/isolate | TestBackgroundCodeLifecycle、TestBackgroundCodeCancellation、TestProviderBrowser。按任务时限与会话范围回收 |
| 受信任的目录、独立脚本、按次写入、撤权 | TrustedFolders、trusted_folders.go | TestTrustedFolderScope、TestWorkspaceFolderGrants、TestApprovedProjectFiles。脚本在隔离目录执行 |
| 本轮授权、属主再认证、取消、到期和恢复默认 | TurnAccess、turn_access.go、internal/workbench | TestPersonalTurnScope、TestPersonalTurnApproval、TestPersonalTurnLogout、TestTurnReauthentication、TestTurnPermissionBrowser。没有在主机上执行未隔离命令 |
| 客户端来源、按需加载、空闲释放和 KV 保留 | ClientAccess、api_policy.go、slot_cache.go | TestLocalAPIOrigin、TestAPILocalRegistration、TestSlotCacheLifecycle、TestSlotCacheBudget，使用本机协议替身 |
| 图像生成、编辑、异步视频、结果回收和释放空闲模型 | api_visual.go、api_visual_models.go、api_video.go | TestVisualClientPolicy、TestVisualPayloadRestrictions、TestVisualVideoScope、TestVisualReleaseOnlyIdle。媒体进程由替身提供 |
| 编程助手状态、CPU 视频选项与本地开发设置 | developer.go、Developer.vue | TestDeveloperOptions、TestDeveloperClaude。系统命令使用临时可执行文件，不操作已有账号 |
| 任务归属、时区、恢复与并发认领 | tasks.go、task_tools.go、scheduler.go | TestTaskLegacyAndConcurrency、TestTaskCalendar、TestTaskTimerRestart。仅恢复当前工作区已确认归属的任务 |

## 桌面、网页与设置补充验收

| 操作 | 实现位置 | 验收与边界 |
| --- | --- | --- |
| 登录、初始引导、离线帮助、版本与退出服务 | FirstRun、WorkspaceTour、About、internal/workbench | TestFirstSetupBrowser、TestIndependentVersionReport、TestWebAccountBoundary、TestStandaloneStopBoundary |
| 中文、英文、跟随系统、拼写、菜单与弹窗 | language.ts、words.ts、locales/en.json、desktop_language.go | TestDesktopTwoLanguages、TestLocaleBrowser、frontend/tests/locales.mjs。只提供两种界面语言，翻译任务的目标语言独立于界面 |
| 快捷键、主题、导航、壁纸、节日效果和重置 | shortcuts.ts、appearance.ts、seasons.ts、ResetPreferences | TestShortcutClients、TestShortcutBrowser、TestAppearanceThemes、TestAppearanceBrowser、TestDesktopWorkspaceBrowser |
| 窗口与后台、登录项、渲染、桌面端口、保持唤醒 | DesktopStartup、desktop_preferences.go、internal/gateway、power.go | TestDesktopPreferences、TestLoginItemFiles、TestDesktopPort、TestKeepAwakeLifecycle。系统设置用临时文件及替身验证 |
| 工作区位置、网页目录选择、Windows 长路径 | WorkspaceLocation、desktop_workspace.go、FolderBrowser、WindowsPaths | TestDesktopWorkspaceChoice、TestGoFolderBrowser、TestFolderScope、TestDesktopWorkspaceBrowser。Windows 清单由打包脚本检查，未修改注册表 |
| 监控浮窗、驻留模型、图表范围、时区和温度单位 | FloatingMonitor、DisplayOptions、display.ts、monitorMath.ts | TestMonitorDisplay、TestMonitorDeviceFixture、TestMonitorAccountPrivacy、TestUnloadInstance、TestDesktopWorkspaceBrowser、frontend/tests/display.mjs |
| 运行日志、分类和诊断包 | diagnostics.go、internal/workbench/diagnostics.go | TestDiagnosticJournal、TestDiagnosticRestrictedFiles、TestEngineDiagnosticLines。日志涉及本机信息，分享前仍需检查 |
| 计算库预热和列映射辅助模型 | ComputeStartup、startup.go、helper_model.go | TestStartupCompute、TestHelperModelBoundary、TestDatasetFormatsAndAssist。使用临时程序和模拟模型服务 |
| llama.cpp 构建选择、受管版本切换与回退、引擎更新提醒 | Engines、UpdateSettings、llama_builds.go、engine_reminders.go、engine_updates.go | TestLlamaBuildCatalog、TestLlamaPairAndRollback、TestReportedUpdateBundle、TestEngineManagerBrowser。未下载真实引擎 |
| 应用更新计划、跳过与恢复提醒、验证下载及版本交接 | ApplicationUpdates、hostenv/app_update.go、workbench/application_update.go、desktop_update.go、cmd/bqtraind | TestApplicationUpdateBoundaries、TestPackagedApplicationUpdate、TestApplicationUpdateGate、TestServiceUpdateFlags。安装包在临时目录验证，未替换当前程序或发布发行版 |

## 覆盖范围说明

- 对照基线是文首所列参考版本的可见操作。界面采用 BQTrain 的导航和权限模型。功能入口及测试名称用于定位行为，不能据此推断所有驱动、模型和第三方服务均已实测。
- 本机服务处理身份、目录和进程。网页端访问的是服务主机的文件系统。原生窗口、系统托盘、登录启动、剪贴板、系统权限请求等能力取决于使用的平台和访问方式。
- 数值计算由独立库完成。可用的训练方法、硬件布局和导出格式见[训练说明](training.md)。外部模型、授权服务、操作系统集成及大模型性能需在相应环境验证。
