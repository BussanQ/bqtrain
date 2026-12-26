# V0.4 本机工具、知识库和任务

本机属主可在 Studio 停止时使用这些功能。先在「运行环境」开启聊天和任务工具总开关，保存配置并按界面提示重启。训练、合并导出、OAuth、部分连接器导入、代码沙盒、电脑控制和深入研究沿用 Studio。数据配方和项目工作目录由 Go 管理，见[数据配方](catalog.md)和[工作区说明](workspace.md)。手动启动 Studio 后，连接器和知识库页面显示 Studio 自己的资源，停止后回到本机资源。两个存储独立，不自动迁移凭据或文档。已有授予本机权限的任务仍使用 Go。远程和成员请求保持原服务身份，受保护工作区仍须登录。

## 从连接到一次调用

1. 在「更多工具 → 连接器」添加服务器。默认使用 Streamable HTTP，可接收 JSON 或 SSE。旧版双通道服务勾选 HTTP + SSE，服务器发布的消息端点必须同源。只接受 HTTPS 或回环 HTTP，禁止重定向、地址内嵌凭据和查询串。自定义请求头使用 JSON 字符串字典。
2. stdio 需要可信程序的绝对路径，每行一个参数。先核对路径、参数与程序来源，测试和刷新都会执行该程序。Go 直接启动程序，不拼接 shell。命令和参数明文保存，密钥只放在专用环境变量栏。子进程使用独立临时工作目录，精简环境，不继承桌面环境中的令牌。**stdio 具有当前系统用户权限**，临时目录不提供系统级隔离。不要配置通用命令解释器或有不必要文件权限的服务。
3. 保存后点击「刷新工具」，查看工具名、说明及参数结构，勾选要使用的工具，保存权限。保存过的勾选范围不包含后来新增的工具。默认和「每次询问」都要求单次审批。「始终允许」只在聊天中同时选「高风险时询问」，或另行授权了后台任务时生效。变更地址会清除旧凭据，替换凭据或工具定义变化会撤回已存执行权限。停用、删除和权限变更会中止使用对应资源的操作。取消无法撤回服务已经完成的副作用。
4. 在「对话 → 工具与检索」允许使用工具并选择 MCP 连接器。选择支持函数调用的 GGUF 或已配置的兼容 Chat Completions 或 Responses 提供商。工具模板只能说明可能支持，最终效果取决于模型。独立 MLX 仅做文本推理。仅供应商远程工具和代码执行等组合不能使用本机工具循环。
5. 在审批卡片核对工具和参数，允许一次或拒绝。拒绝只把拒绝信息返回模型。停止生成会取消等待或当前传输。每个审批标识绑定本次会话，处理后立即失效，恢复事件不会重新执行操作。历史保留工具卡片、结果和引用，重启后未完成的授权失效。外部模型使用工具或文档前，界面按轮确认共享范围。

### 联网搜索

展开连接器页的「联网搜索 · SearXNG」，填写自己信任且支持 JSON 的搜索端点，例如本机已部署的 `http://127.0.0.1:8080/search`，可选 Bearer 密钥。勾选启用并保存。在对话里勾选联网搜索。模型请求搜索时先核对查询词，可能包含聊天或文档信息。Go 请求 `GET /search?q=…&format=json`，最多取五条带 HTTP(S) 地址的结果。展开工具卡片查看标题、摘要和链接。不会自动打开结果网页。

### 执行约束

- 按操作建立 MCP 会话，初始化并分页发现工具，调用前再次比对定义。HTTP 会话结束时尝试 DELETE，旧版 SSE 关闭流，stdio 退出时回收进程及临时目录。测试与刷新限时 30 秒。单次工具限时包括审批，未配置时为 90 秒，最高 600 秒。每轮默认 8 次，最多 64 次。
- 模型仅能选择当前请求和服务配置共同允许的工具。参数只接受声明过的字段。支持 JSON Schema 的对象、必填、数组、基本类型、枚举、常量、数值与长度范围和正则匹配。未知约束、复杂联合、引用、越界或未知函数会阻止执行。MCP 返回文本或结构化 JSON，不执行服务端要求的采样、任意宿主命令或文件操作。
- 本机密钥复用工作区凭据库，加密保存 MCP 请求头、环境变量及搜索密钥。配置读取仅显示掩码或已设置状态。备份时保护整个工作区，包括凭据库及本地加密密钥。不要将密钥放在工具说明、查询、命令参数或文档中。
- 桌面会话通过 `/api/inference/chat-runs` 接收增量、审批和结果事件。专用的 [OpenAI 兼容监听器](native-inference.md) 只能推理，拒绝本机工具控制参数。即使调用方提交自己的函数定义，执行仍由该客户端自行负责。

## 知识库与引用

在「更多工具 → 知识库」新建库，上传 UTF-8 文本、Markdown、CSV、JSON 或 DOCX。文件上限 8 MiB，解析文本上限 1 MiB。单库最多 2048 个片段和 5 万个不同词项。同一范围内同名上传会原子替换索引，导入失败回滚。只保存正文和索引，不保留上传原件。OCR、图片描述、服务器目录和自动同步使用手动启动的 Studio。

在「检索测试」中试用向量或混合模式。点击「开始对话」使用当前库，也可以在聊天设置选取本对话和项目文档。关闭工具时会自动取相关片段，附上来源编号并提示模型把片段当作参考资料。允许工具时，支持函数调用的模型可按需请求检索，先由用户审批。上下文按历史、输出预留与可用窗口保守估算字节预算，已知窗口时单次最多约三分之一，另有约 12 KiB 上限。窗口未知时使用固定上限。无法精确替代各模型分词器，长对话仍可能需要缩短历史。历史中的摘录和模型回答会随聊天保存，删除文档索引不会改写已有聊天。

Go 在本机按最多 560 个字符切块，保留 64 个字符重叠。使用随机索引法学习库内共现，每个词项整合其出现过的片段上下文，把词项与上下文的稀疏随机投影合成 512 维归一化向量。SQLite 的 `bq_terms` 保存上下文，`bq_chunks.embedding` 保存 float32 向量。向量检索通过查询向量与片段向量计算余弦相似度，混合模式叠加词项命中，关键词模式供对照。增删和替换会在事务中重建受影响范围。无需 Python、嵌入模型下载或文档外发。小语料的同义改写、跨语言召回和大规模重建耗时是主要限制。原文片段、向量及聊天记录使用本机工作区文件权限保护，未做整库加密。

## 无人值守执行

在「定时任务 → 新建任务」指定模型，在「工具、权限与执行限制」选严格沙盒并勾选「使用本机工具」。选搜索、知识库或 MCP 连接器。只有选定连接器中已显式设为「始终允许」且启用的工具可以参与后台调用。确认所选服务可接收任务上下文、参数、文档片段和结果后，再勾选无人值守授权并保存。可以先取消「启用任务」，保存后点「立即运行」，在运行记录查看结果和对应聊天。

未授权时显示阻塞原因，手动运行被拒绝，已经到期的本机工具任务会记录失败。聊天审批不能转为任务授权。任务保存的授权摘要绑定任务、时间计划、模型、提示词、资源范围和连接版本。配置变化后需要重新授权，编辑任务时不勾选授权即可撤回。运行中的本机工具任务可点击「取消运行」，记录为已取消的失败项，保留既有状态兼容性。已有普通任务继续使用原调度和认领逻辑，旧 Studio 工具任务不会自动取得新权限。定时任务没有获得交互式对话的单轮目录技能授权。完全访问、电脑控制与自动学习记忆等工具仍需 Studio。

## 独立转换和量化评估

仓库的 [GGUF 隔离脚本](../scripts/smoke_gguf.py) 和 [既有转换验收](native-gguf.md) 记录了小型 Llama 检查点转换到 F16，再量化为 Q8_0 并加载的路径。本轮仅评估复用方案，未运行转换，也未改动训练与导出流程。

| 环节 | 可行路径与依赖 | 限制和建议 |
|---|---|---|
| 已有高精度 GGUF 量化 | Go 单独管理配套的 `llama-quantize` 可执行文件，常规量化可不依赖 Studio 或 Python | 建议先开放少量经过加载验证的量化类型。检查输入类型、架构、分片和可用磁盘，避免重复有损量化。需要重要性矩阵的配置另行校验 |
| Hugging Face 权重转 GGUF | 隔离 Python 环境运行与目标 llama.cpp 版本匹配的 `convert_hf_to_gguf.py`。按该版本依赖提供 gguf、NumPy、PyTorch、Transformers、Safetensors 及所需的分词器库 | 要有完整权重、配置和分词器。模型结构、视觉投影、特殊量化和自定义代码需要逐族验证。默认禁用远程代码，缺件时停止，避免自动下载 |
| 适配器与训练检查点 | 继续用 Studio 校验基础模型并完成合并和导出 | 建议保留原文件，在单独临时目录写入并校验产物，预留中间高精度文件和最终文件空间。支持取消及失败清理，通过头部检查、模板比对和短推理后再交给模型库 |

## 定向复验

在仓库根目录运行。使用已安装的前端依赖、Playwright 和 Chromium，把下面两个浏览器路径换成对应的本机位置。浏览器用临时构建和桌面桥替身，测试只创建临时工作区。回环 Web UI 端口为 34115。不要与其他占用该端口的测试并行运行。

```sh
D=$(mktemp -d)
export GOCACHE=$(go env GOCACHE) GOPATH=$(go env GOPATH)
export HOME="$D" HF_HUB_CACHE="$D/hf/hub" OLLAMA_MODELS="$D/ollama"
export BQ_SERVICE_UI="$D/dist"
export BQ_NATIVE_PLAYWRIGHT=/absolute/path/to/node_modules/playwright
export BQ_NATIVE_CHROMIUM=/absolute/path/to/chromium
(cd frontend && npm run check && node --test src/chat/protocol.test.mjs &&
 node_modules/.bin/vite build --outDir "$BQ_SERVICE_UI" --emptyOutDir)
go test -race ./internal/native . -run '^Test(Agent(Responses|Knowledge|Approval|Stdio|LegacySSE|Task|TaskMCP|TaskSearchCancel|Policy|OwnerIsolation)|DesktopAgent(Browser|Remote)|Runtime(Boundaries|Lease)|Provider(MemberBoundary|StudioTransition)|Native(Cold|Remote)|External(Protocols|RunRecovery|TimerOwnership)|Task(StudioBrowser|Requirements|Lifecycle|LegacyAndConcurrency|StudioExitIsolation|StudioClaimDuringExit|TimerRestart)|Tool(Boundary|History)|CancelStream|CrashRecovery)$' -count=1 -timeout 120s -v
```

| 验收项 | 证据与边界 |
|---|---|
| MCP | `TestAgentStdio` 真实启动受控 Go 测试子进程，`TestAgentApproval` 和 `TestAgentLegacySSE` 使用回环服务器验证会话、发现、调用、清理、拒绝、重放、超时及撤权 |
| 文档 | `TestAgentKnowledge` 实际解析文本和合成 DOCX，重开数据库后验证无同词片段通过共享上下文召回、预算、同名更新、删除及无残留 |
| 桌面 | `TestDesktopAgentBrowser` 使用 Chromium、实际 Vue 和 Go 网关，运行连接器、检索、同一轮两次审批、拒绝、停止、历史及来源恢复、定时任务和记录。模型、搜索与 HTTP MCP 使用回环替身 |
| 身份与兼容 | `TestAgentOwnerIsolation`、`TestProviderMemberBoundary`、`TestDesktopAgentRemote`、`TestRuntimeBoundaries` 分别验证跨用户、登录前和成员、远程、独立 API 隔离。工具模型使用 Chat Completions 和 Responses 的 JSON 与 SSE 替身，未测试实际大模型的自主选工具质量 |
| 调度 | `TestAgentTask`、`TestAgentTaskMCP`、`TestAgentTaskSearchCancel` 验证缺授权阻止、检索引用落库、权限变更、防重、取消传播。定向旧任务、租约、流式取消和崩溃恢复测试覆盖兼容路径 |

未连接公网搜索、真实第三方 MCP 或计费模型，未执行模型生成的宿主命令。未验证全部 MCP 扩展、恶意原生程序隔离、Windows 和 Linux 实机、原生窗口或大型知识库负载。
