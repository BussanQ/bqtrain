# 本地 GGUF 契约与验证

> V0.4 的本机 MCP、搜索、文档检索与任务授权见[本机工具说明](native-tools.md)。下文中需 Studio 的工具流程描述原有桥接路径。

改造前基线为 main 的 efdb003989ecca64690d1fca03518b5c73a38e5f，git status 干净。开发机为 macOS arm64，已有 Go 1.26、Node、Studio 虚拟环境、共享 Unsloth llama.cpp b13559 和 PATH 上的 llama-server。大模型与共享目录仅盘点。隔离样本使用 scripts/smoke_gguf.py 生成随机四层 Llama。

| 入口 | 基线调用和返回 | 必须保留的行为 |
|---|---|---|
| App、preferences、Activity | State、system、train/status、train/diffusion/status、scheduled-tasks/runs | 启动、轮询、退出检查均不应触发本地 Studio |
| Runtime、Engines | Install、llama/update-status、backend、update、update-changelog | 保留已指定目录、专用目录、共享目录，更新失败原版本仍可用 |
| HubSearch、ModelDialog | health、HF api/models、blobs=true、Link、gguf-variants | 源、分页、文件、量化、分片和视觉附件 |
| DownloadDialog、transfers | download、active-downloads、download-status、gguf-download-progress、download/cancel | repo_id、gguf_variant、generation、state、downloaded_bytes、expected_bytes，离开页面继续 |
| Models、ScanFolders | hub/local、cached-gguf、cached-models、unsloth-models、scan-folders、delete-impact、delete-cached、local/delete | 区分物理副本与加载标识，移除扫描范围不删除文件 |
| ModelLauncher、chat/models | settings/openai-auto-switch/overrides、validate、estimate-memory、load、load-progress、status、models、loaded-models、unload | load_request_id、cancel_load_request_id、expected_resident、alongside、量化、上下文、KV、批量、GPU、模板与附加参数见 launch.ts |
| useChat、generation、events | chat/threads、messages、settings、inference/chat-runs、events?after、cancel、chat/completions | 可重放的 seq/chunk/payload 与终态 run，实时 OpenAI delta、usage、[DONE]，消息 parentId、附件和 metadata |
| Monitor | system、system/live、system/hardware | CPU、统一内存、进程 PID/RSS、磁盘与吞吐 |
| Train、Export、Studio | 既有网关和 Studio 身份验证、REST、SSE、上传 | 保留 Python 训练、合并、转换和导出，远程始终使用原连接 |
| 项目、多媒体、资源库、数据集、数据配方 | 本机属主请求由 Go 处理 | 兼容模式不改变这五个页面的数据来源，见[调查记录](investigation.md) |

核对依据包括当前 Vue 源码、internal/gateway、scripts/smoke_gguf.py 及本机 Studio 的 storage/studio_db.py、storage/credential_secrets.py、utils/paths/storage_roots.py、routes/settings.py、hub 和推理路由。此表记录基线，不代表所有项目均已实测。

## 实施与复核记录

在原 main 工作区直接修改，起始未提交文件为零。未建分支、提交、推送或发起 PR。测试均使用隔离目录或进程，不读取现有聊天内容、不写用户模型文件、不停止已有服务。浏览器测试的外部网络和桌面窗口方法由测试控制。未执行全量测试。

### 数据与执行边界

- 本地启动创建带随机会话路径的回环 Go 网关。默认模式下，状态、聊天列表、模型库、GGUF 操作和监控由 Go 响应。未识别的请求、无匹配的取消请求和被动状态探测不会启动 Studio。训练等页面等待用户明确点击启动，Studio 就绪后才挂载。内部请求头只对已连接的服务起路由提示作用。进程属于当前应用时由应用回收。
- 现有本机工作区使用 `studio/studio.db`、`studio/auth/auth.db` 和已有设置键。Go 读写聊天记录、扫描目录、加载偏好和 HF 凭据。只创建过令牌的新工作区仍能初始化 Studio。已有账户缺少托管密钥时需要手工登录，成员会话由 Studio 处理。远程连接沿用原身份验证与流式转发，不初始化本机聊天库。
- 本机模型下载由 Go 处理，遵循工作区模型源和缓存设置。请只配置可信的 Hugging Face 镜像。保存的令牌绑定主端点，自动切换的备用镜像不接收令牌。跨主机重定向去掉授权头。ModelScope 采用独立的公开清单和下载地址，不使用 HF 令牌。
- 模型删除重新扫描并校对物理副本。删除前检查加载、下载和依赖，不递归删目录。HF 符号链接只移除快照入口，共用 blob 保留，因此实际释放空间可能比权重大小小。Ollama 只读。移除扫描目录不删除原始文件。
- 安装优先采用 GitHub 官方 release 的平台文件与摘要。匿名 API 限流时读取同一仓库的发布页及官方附件摘要。临时解包后验证可执行文件，升级在独立版本目录发布，最后切换 `llama-active`。旧版本保留，需重新加载模型才更换在用进程。明确选定的外部目录不自动覆盖。
- Studio 专属能力需手动启动。兼容模式仅在 Studio 运行时生效，已有原生模型继续由 Go 管理。外部客户端使用的固定端口、API 密钥、模型别名和自动切换仍由 Studio 提供。桌面 GGUF 工具调用经用户确认启动 Studio，无需启用该模式。原生子进程使用临时端口和独立密钥。

### 逐项证据

| 项目 | 复核结果 | 验证性质与边界 |
|---|---|---|
| 1. 引擎 | `TestGGUFWorkflow` 从官方源安装并启动 macOS arm64 包。`TestLlamaSelection` 核对指定、专用和共享目录。`TestLlamaArchiveSafety` 拒绝越界与不安全链接。`TestLlamaUpgrade` 先升级再注入错误摘要，旧目录与活动选择均保留。 | 真实下载和运行。升级用本地 HTTP 提供真实官方归档并模拟版本号。没有覆盖共享安装。 |
| 2. Hugging Face | `TestNativePublicHub` 通过本地网关搜索 unsloth/Qwen3-0.6B-GGUF，取得文件列表和 Q4_K_M 选项。`TestNativeDownload` 验证自定义镜像和合成的 Bearer 令牌。 | 公共目录真实联网。私有仓库和授权由模拟服务验证。未下载该公共模型。 |
| 3. 下载 | `TestNativeDownload` 传输两分片和 mmproj，中途暂停后取消，重启应用从 65,536 字节恢复，拒绝过时代数的取消，错误 SHA-256 不发布。`TestLegacyCache` 验证旧部分文件的 Range 和忽略 Range 两条路径，原文件不变。 | 本地模拟 Hub，真实文件系统、应用、Go 网关和 HTTP。未覆盖大型仓库、所有特殊草稿和 Engram 组合。 |
| 4. 本地管理 | `TestNativeEngine` 注册本地文件并加载。`TestFolderScope` 验证递归开关、重复导入及伪造路径拒绝。`TestOllamaReadOnly` 验证清单发现和禁止删除。`TestNativeDownload` 删除所选分片后 mmproj 仍在。 | 隔离目录与合成缓存，未在用户缓存执行删除。 |
| 5. 子进程 | `TestNativeEngine` 清空 PATH、HOME 和 Python 发现入口，使用指定官方二进制，完成加载、检查状态、切换、拒绝过期驻留条件和卸载。`TestNativeAbnormalExit` 只终止测试创建的进程，确认移除驻留记录。 | 实际 llama-server 和微型模型。启动时核验健康与随机模型别名，未做持续端口冲突压力测试。 |
| 6. 参数 | `TestArguments` 核对上下文、并发、KV、batch、ubatch、GPU、MoE、推测解码、模板、附加参数并拒绝改写服务边界。`TestNativeEngine` 经 API 保存并应用 512 上下文，切换 CPU 后重新加载。 | 部分参数通过命令行断言验证。内存估算为近似值，模板预检为基础语法检查，实际支持以加载结果为准。 |
| 7. 对话 | `TestNativeEngine` 验证流式和非流式、计数、用量、历史及真实异步取消。`TestCancelStream` 验证上游收到中断。`TestNativeLazyStudio` 验证 after 重放、跨后端历史和令牌共用。`TestCrashRecovery` 只把未结束的原生回复标记为中断，保留最近落盘内容。 | 真实推理和 SQLite，连接中断另有模拟上游。事件缓存在进程内保留 15 分钟，重启恢复已存文本，不能继续原进程的采样。 |
| 8. 监控 | `TestNativeBrowser` 在监控页找到真实 llama-server。`TestNativeEngine` 核验 system/live 的进程数据。 | CPU、系统内存、交换区、磁盘、网络、PID、RSS 等由 Go 采样。Apple 统一内存按系统数据展示，无独立 GPU 占用和温度传感器实测。 |
| 9. 训练与远端 | `TestNativeLazyStudio` 并发显式启动，只启动一个真实 Studio，随后请求 train/status、export/status、hub/datasets/local，读取 idle、空导出与数据集列表。第二个 App 通过远程连接登录该隔离服务，读取历史、训练、导出状态和日志，断开后原服务仍可访问。`TestNativeRemote` 验证授权转发和本地零写入。 | 真实本机 Studio、真实回环远程连接及模拟远端。无真实 LoRA、QLoRA 训练或第三方上传，未实测公网 TLS 部署。 |
| 10. 转换与导出 | 继续使用原 Studio 合并和导出请求及其 Python 工具链，向自管 Studio 提供 llama.cpp 目录。`TestGGUFWorkflow` 使用现有 Python 转换器生成四层 F16，再用安装包的 llama-quantize 生成 Q8_0，两次实际推理各收到 11 个 SSE 数据帧及结束标记。 | 实测 Python 转换、原生量化与加载。导出接口只读状态和日志、前端请求契约通过，未跑完整训练检查点合并或发布。 |
| 桌面全链路 | `TestNativeBrowser` 打开 Vite 生产构建，在 Chromium 选择在线模型、下载、从本地库开始对话、发送消息，显示 8 tokens 并进入进程监控。请求错误与页面错误均为空。 | 真 Vue、Go 应用和网关、SQLite、官方 b13683 子进程和合成模型。Wails 窗口调用与 Hub 服务模拟。未实点签名版 WebKit 窗口。 |

### 首轮评审后的四项 P1 复核

本轮从 main 的 `efdb003` 和上次实施留下的 46 个已修改或未跟踪文件继续。仅处理四项 P1。下方第二组 Go 竞态命令通过 19 个顶层测试，无跳过。另通过对话协议与模型库 21 个前端用例、Vue 类型检查、Vite 生产构建、定向 go vet 及 git diff --check。首轮实施的历史结果另见下方记录。

本轮改动集中于 `app.go`、`local.go`、`internal/studio/client.go`、`internal/native/{engine,service,arguments,server,chat,tools}.go`、`frontend/src/{api,preferences}.ts`、`frontend/src/models/{Engines,ModelLauncher}.vue`、`frontend/src/workspace/{Activity,InferenceSettings,Runtime}.vue`。回归与说明涉及 `local_login_test.go`、`native_test.go`、`native_tools_test.go`、`internal/native/regression_test.go`、`frontend/src/chat/protocol.test.mjs`、`scripts/smoke_native.cjs`、`README.md` 和本文件。

| 修复 | 回归与观察 | 实测边界 |
|---|---|---|
| 首次检查更新 | `TestReleaseRefresh` 让首个普通 GET 卡在版本查询中，后端请求仍能返回。相同查询共用请求，取消单个等待者不会取消查询。强刷返回 b200 后首个等待者立即得到 b200，迟到的 b100 不覆盖缓存。 | Go 版本查询使用可控替身。`TestNativeBrowser` 另在 Chromium 延迟版本响应，确认首次不带强刷标志、仍能选择 CPU，点击检查会带 `force_refresh=true`。后端选项来自真实网关。本轮未重新下载发行包。 |
| Studio 登录隔离 | `TestStudioLoginIsolation` 覆盖自动登录 504、重试 401、手工登录失败、强制重设密码和恢复。只对需要 Studio 的请求分别返回暂不可用或要求登录。全程保持原网关地址与 running 状态，验证原生 Busy、下载和生成取消、模型列表和监控。 | 认证服务、下载端点及启动器模拟。待重设密码时 Chromium 通过 Go 网关与官方 llama-server 实测 8 个 token 和进程监控。`TestNativeLazyStudio` 另用真实 Studio 验证训练与导出状态、远程登录和缺少托管密钥时的原账户数据保护。 |
| 数值参数 | `TestNumericArguments` 从 JSON 构造参数，断言 1234567、1048576、2147483647 保持十进制，支持 `--seed -1`、负线程默认值、负优先级和有符号 LoRA 比例。拒绝类型错误、越界、小数种子、非有限值、错误 GPU 列表、换行和越权标志。 | 命令行断言与 b13683 帮助核对，`--seed -1` 另有真实加载与推理。未加载真实 LoRA 或多 GPU。 |
| GGUF 工具 | `TestToolBrowser` 从 Vue 发消息，真实网关与 Studio 完成逐次确认、允许一次、回传、最终回答、取消等待审批、再次发起并拒绝，以及刷新后重开历史。`TestNativeTools` 核对 tool_start、tool_end、配对 ID、回传内容、非流式搜索的最终 JSON、SQLite 历史、上游 HTTP 500 失败后重试。`TestToolBoundary` 与 `TestToolHistory` 检查越权拒绝、精确参数文本及引用。 | 工具选择和多轮回复由隔离 OpenAI 模型替身驱动，只有收到匹配的 tool_call_id 和模拟工具结果才给出最终答案。Studio 使用真实认证、策略、审批及工具循环，仅在测试子进程中替换最终执行器。`TestToolTransport` 另用真实 Studio 回调真实官方 llama-server，验证携带工具请求后返回 SSE 且驻留 PID 不变。随机小模型未验证自主选工具的能力。 |

桌面协议按 `chat/protocol.ts`、`chat/events.ts`、`chat/Timeline.vue` 以及本机 Studio 的 `routes/inference.py`、`core/inference/studio_tool_loop.py` 核对。仅开启工具的本机 GGUF 请求使用已启动的 Studio 桥接。Go 让 Studio 的自定义 OpenAI 传输回调已加载的本机子进程，只使用内部生成的地址、别名和加密传送的子进程密钥，不注册提供商，不切换推理设置，不重载模型。Go 保存可重放事件、工具参数和结果，取消只针对该次请求。普通聊天、下载和监控不需要 Python。已有账户缺失托管密钥时，仍需先验证身份才能打开受保护数据。

工具范围为 `web_search`、`python`、`terminal`、`edit_file`、`search_knowledge_base` 和选定的 MCP 服务。沿用运行环境总开关、逐次询问或高风险询问、high 沙箱、线程与项目范围、附件、调用上限及超时。审批通过 Studio 解析本次许可，不允许升级为无限制访问。需要审批时使用 SSE，非流式自动模式仅支持网页和知识库检索，仍经工具循环再汇总为 JSON。Studio 不可用时报告失败，普通 GGUF 聊天仍可用。测试未执行模型生成的代码、宿主命令、真实联网检索、文件编辑或外部 MCP 调用，未验证所有工具沙箱与实际知识库组合。

### 定向复现

本机 Go 1.26.6、Node 24。下列命令按需单独执行。真实测试通过环境变量显式启用，不要把测试存储指向用户目录。

```sh
# T 包含隔离的微型 GGUF、已解包的官方运行目录和官方归档
export BQ_NATIVE_ENGINE="$T/official" BQ_NATIVE_FIXTURE="$T/BQ-Tiny-F16.gguf"
export BQ_NATIVE_ARCHIVE="$T/engine.tar.gz" BQ_NATIVE_STUDIO=1 BQ_NATIVE_PUBLIC_HUB=1
go test -race -count=1 . ./internal/native ./internal/studio ./internal/gateway \
  -run '^Test(Native(Cold|Download|Engine|AbnormalExit|LazyStudio|Remote|PublicHub)|Arguments|CancelStream|InvalidMetadata|Llama(ArchiveSafety|Upgrade|Selection)|SessionRotation|StudioPaths|GatewayStream|GatewayBoundaries|ShutdownWarning|ConfigPreflight|LegacyCache|OllamaReadOnly|CrashRecovery|FolderScope)$' -timeout 150s
go vet . ./internal/native ./internal/studio ./internal/gateway
# 本机已有转换器时自动发现，也可将 BQTRAIN_TEST_CONVERTER 指向 convert_hf_to_gguf.py
BQTRAIN_GGUF_TEST=1 go test -count=1 -run '^TestGGUFWorkflow$' . -timeout 3m
npm run build --prefix frontend
(cd frontend && node --experimental-strip-types --test src/models/catalog.test.mjs src/chat/protocol.test.mjs src/training/training.test.mts)
# BQ_NATIVE_PLAYWRIGHT 指向 Playwright 模块，BQ_NATIVE_CHROMIUM 可指定 Chromium 可执行文件
go test -count=1 -run '^TestNativeBrowser$' . -timeout 100s
# 首轮评审的四项 P1 定向回归。填写前述组件路径后运行
go test -race -count=1 -v . ./internal/native ./internal/studio ./internal/gateway \
  -run '^Test(Native(Cold|Engine|Download|Browser|Tools|LazyStudio|Remote)|ToolBrowser|ToolTransport|StudioLoginIsolation|Arguments|NumericArguments|ToolBoundary|ToolHistory|ReleaseRefresh|CancelStream|SessionRotation|GatewayBoundaries|ShutdownWarning)$' -timeout 190s
```

首次实施时 23 个定向 Go 测试带竞态检测通过，另行运行真实安装和浏览器测试通过。补充真实远端回环验证后复跑 LazyStudio 与 Remote 通过。33 个前端用例、Vue 类型检查、Vite 生产构建、上述 go vet 及 git diff --check 通过。带 desktop,production 标签的 macOS 本地构建写入临时目录成功，链接器提示重复的 libobjc。未替换原应用或生成发布包。

### 文件范围

- 生命周期及网关涉及 `app.go`、`local.go`、`files.go`、`internal/gateway/gateway.go` 和 `internal/studio/{client,config,llama}.go`。
- 新增 `internal/native/{service,store,cache,inventory,download,partial_unix,partial_windows,engine,metadata,server,arguments,chat,tools,history,hardware}.go`。
- 界面涉及 `frontend/src/{App.vue,api.ts,preferences.ts,chat/ModelChooser.vue}`、`frontend/src/models/{Engines.vue,ModelLauncher.vue,Models.vue,catalog.ts,hub.ts}` 和 `frontend/src/workspace/{Activity.vue,InferenceSettings.vue,Runtime.vue,settings.ts}`。
- 验证与发行涉及 `gguf_test.go`、`native_test.go`、`native_tools_test.go`、`local_login_test.go`、`frontend/src/chat/protocol.test.mjs`、`internal/native/{native,regression}_test.go`、`internal/studio/llama_test.go`、`scripts/{smoke_gguf.py,smoke_native.cjs,distribution.py}`、`go.mod`、`go.sum`、`frontend/public/third-party.txt`、`README.md`、`docs/catalog.md`、本文件。

### 本机模型下载

在模型库选定来源后打开下载窗口，核对来源、文件数、大小和保存位置。普通模型按仓库清单下载配置、分词器、索引和权重，跳过有对应权重的冗余导出。MLX 可选精度目录，GGUF 可选量化版本及配套文件。下载不需要 Python 和 Studio。非 GGUF 模型的加载、训练、转写以及图像兼容性检查仍使用原运行环境。远程连接及本机成员会话沿用 Studio 的权限和下载接口。

- 本机的自动和 HTTP 均用 HTTP 传输，可获取供应商通过 HTTP 提供的 Xet 托管文件。没有原生 Xet 加速。显式请求 Xet 会提示改选 HTTP 或自动。
- 模型源和提交版本在预检时确认，版本或来源发生变化时重新打开下载窗口。校验相对路径、分片集合、长度、GGUF 文件头、索引引用以及 SHA-256 或 Git blob ID。摘要缺失或校验失败不会发布。已有不同内容的文件会保留。
- 复用旧 `blobs/*.incomplete` 时先复制到独立临时文件。取消后保留 `.bq-part`，同来源、版本和目录可重试续传。服务端忽略 Range 时只重建临时文件。所有文件通过校验后才写快照和 `refs/main`。自定义保存目录使用其下的 `hub`，并加入本机缓存扫描。
- 工作区保留每个仓库和规格最近一次的结果。下载记录最多显示最近 100 条历史，清除记录不会删除模型。退出时未完成的下载需手动重试。

验证使用临时工作区。两种来源各自通过 `TestLocalSnapshotMatrix` 完整下载合成的普通模型、两片 Safetensors 与索引、MLX 4-bit、GGUF Q4_K_M 与 mmproj、适配器和 Diffusers，逐文件检查内容、版本指针和本地识别。另测取消后重启续传。`TestSnapshotBrowser` 使用真实 Vue、Chromium 和 Go 网关，桌面桥和两种模型源模拟，覆盖下载弹窗、取消、重试、续传和本地列表。`TestSnapshotRouting` 使用模拟认证服务检查托管、本机成员和远程分流。

公网测试仅在设置 `BQ_PUBLIC_SNAPSHOT=1` 后运行 `TestPublicSnapshotConfig`。分别从 Hugging Face 和 ModelScope 读取 `Qwen/Qwen3.5-0.8B` 的实际清单并下载 config.json，加设 `BQ_PUBLIC_VOCAB=1` 会下载 vocab.json。两侧词表各 6,722,759 字节，摘要相同。未下载公网模型权重，未实测真实私有仓库或用这些合成文件运行训练。

### 未证明的相同行为

当前证据覆盖上述桌面主流程，无法保证所有旧版场景完全一致。部分工具、管理 API 与特殊模型引擎依赖 Studio。本机多媒体由 Go 对接独立引擎或兼容端点，支持范围见[多媒体说明](chat.md)。原生附加参数使用允许列表，缺少一部分 Studio 支持的参数。多 GPU、真实大模型、特殊量化与多模态组合、Windows 和 Linux 包未实机验证。混用两个推理后端时各自持有进程与内存，跨后端切换和极端资源压力尚未完整验证。升级保留原文件，未提供自动清理旧版本的入口。

### 9a04186 之后的本机服务与定时任务

基线为 Studio 2026.12.15 的 `routes/scheduled_tasks.py`、`storage/{scheduled_tasks_db,studio_db}.py`、`core/scheduled_tasks/{schedule,scheduler}.py` 与 `main.py`。使用边界、时区与逾期规则见[本机定时任务](workspace.md#本机定时任务)。

| 接口或行为 | 本机受管工作区 |
|---|---|
| `/api/scheduled-tasks` | GET 列表和操作电脑策略，POST 新建返回 201。列表增加 `requiresStudio` 和适用时的 `blockedReason`。最多 100 项。 |
| `/{id}`、`/{id}/run` | GET 详情、PATCH 更新或启停、DELETE 返回 204。手动 POST 返回 202，同一任务已有未完成执行则 409。 |
| `/runs?since=` | 保留毫秒游标、运行数、下次调度、每页至多 200 项、通知设置及结果对话。 |
| 数据和抢占 | 在当前所有者的 `studio/studio.db` 就地补列，保留旧任务 ID、运行记录和会话。SQLite 写事务同时认领并推进计划，忙时等待。应用自管的 Python 子进程只接收 Go 指定给它的所有者任务，其他用户仍走原调度。未修改已安装的 Python 包和远端服务。不要用独立 Studio 进程同时打开同一数据目录。 |
| 执行边界 | 普通任务由 Go 调用本地 llama-server 或已配置的兼容外部模型，传入用户参数和文字上下文，将结果、用量和归档状态写入聊天库。复杂上下文和工具交回原 Studio 执行器。工具禁用、权限验证和依赖未就绪有单独提示，调度器不启动 Python。 |

`TestLocalAlwaysOn` 和 `TestScheduledNativeEngine` 隔离 Python 发现路径，使用临时工作区与合成 GGUF。`TestTaskCalendar`、`TestTaskLifecycle`、`TestTaskLegacyAndConcurrency`、`TestTaskTimerRestart` 检查时区、运行记录、旧表升级、并发认领与重启。`TestScheduledStudioHandoff` 在隔离的真实 Studio 中替换生成步骤，验证移交及落库，不调用外部工具。`TestServiceBrowser` 通过 Chromium 操作生产构建，使用真实网关和进程，桌面桥与原生确认框为替身。未触发用户任务或真实系统通知，未实测公网服务、所有模型模板、实际睡眠唤醒或不同版本的 Studio 内部接口。

## V0.2 本机属主验证

本轮基线为 `dev/arch_20261224` 的 `bb852f5b403b6b748425921f3344556122812480`。起始工作区干净。版本信息更新为 0.2.0。变更集中在 `app.go`、`local.go`、`internal/native`、`internal/studio/provider.go`、Vue 对话、模型库与设置页，以及相关测试、浏览器脚本和说明。目录 `.openidea` 未修改。

| 检查 | 本轮结果及边界 |
|---|---|
| 提供商与密钥 | `TestNativeProviderLifecycle`、`TestProviderLegacy` 在临时 SQLite 库检查增删改查、停用、加密保存、重启、旧表补列和旧格式密文、清除、地址变更、拒绝重定向和上游错误脱敏。合成密钥未出现在返回配置或工作区文件明文中。 |
| 对话与身份 | `TestProviderStudioTransition`、`TestProviderMemberBoundary` 经真实网关和模拟启动器验证托管 Studio 启停、兼容模式、非托管成员与登录前拒绝访问、历史改名、稍后和唤醒、归档恢复、旧平铺消息分叉、删除和重开。研究与工具路由交回模拟 Studio。远端转发另由 `TestNativeRemote` 验证。 |
| 协议与恢复 | `TestExternalProtocols` 将五种预设分别指向回环端点，检查 Chat Completions 和 Responses 的流式与非流式结果、图片与文本、参数及用量。协议组合测试不代表各家公网产品均支持两种协议。`TestExternalRunRecovery` 检查 429、重放、部分输出与取消。`TestCrashRecovery` 检查原生未完成消息的重启结算。 |
| 实际引擎与任务 | 用本地 gguf 库预先生成约 250 KiB 合成随机权重。应用测试清空 Python 发现路径。`TestNativeEngine`、`TestScheduledNativeEngine` 运行真实 llama-server。`TestExternalTimerOwnership` 验证失去属主权限时不认领、Studio 可用时 Go 仍认领普通外部任务、错过多次只执行一次，结果保留外部模型标识。 |
| 下载 | `TestLocalSnapshotMatrix` 在两个模拟源逐文件核对整仓、分片与索引、MLX、GGUF、mmproj、MTP、独立附件范围、取消重开续传与无效清单拒绝发布。`TestTransferPool` 检查文件并发和合计限速。`TestTransferRetryMirror` 检查短读续传、退避、备用地址、摘要冲突、令牌隔离及 403 停止重试。 |
| 浏览器 | Chromium 运行 Vite 生产构建。实际 Vue 与 Go 网关、SQLite 配合桌面桥替身。`TestProviderBrowser` 从连接服务进入设置，完成读取、手工补充、测试、保存、选模同步、发送、重生成、重开历史、失败重试、停止及双模型比较。`TestNativeBrowser` 使用真实 llama-server 生成 8 个 token。两源下载与 Studio 按需提示另由 `TestSnapshotBrowser`、`TestNativeModelScopeBrowser`、`TestModelStudioBrowser`、`TestTaskStudioBrowser` 覆盖。 |

定向运行 Go 竞态检测的 40 个顶层用例和前端对话、模型库协议的 22 个用例，均通过且无跳过。Vue 类型检查、Vite 临时目录构建、相关 Go 包的 vet 和差异空白检查通过。本轮未跑全量测试，未启动真实 Python Studio，未调用商业服务、使用用户密钥或任务、下载大型权重、实测公网镜像或验证签名版原生窗口。单文件内仍为顺序续传，多线程并发以文件为单位。
