# V0.3 本机推理与客户端接入

> V0.4 的本机 MCP、搜索、文档检索与任务授权见[本机工具说明](native-tools.md)。下文中需 Studio 的工具流程描述原有桥接路径。

适用于本机属主工作区。网关不会因为浏览模型、查询状态或收到客户端请求启动 Studio。训练、导出、账号与权限、工具审批和 Studio 专用推理仍通过手动启动的 Studio 使用。成员和远端沿用原服务权限。启用「Studio 运行时使用其推理与模型库」后，已启动的 Studio 可接管推理，已驻留的原生进程仍由 Go 管理。

## 选择模型和引擎

本机属主在「模型库 → 推理引擎」或「运行环境 → 推理引擎」操作同一套设置。选择默认引擎后立即保存，重启仍生效。更改默认不会卸载或替换驻留模型。两处均可[配置 llama.cpp 目录、安装与更新](workspace.md#本地和远程环境)、指定 MLX Python、检测 Splash 或打开官方安装引导。Studio 需主动启动，登录后按账户权限管理专属引擎。浏览页面不会安装组件、下载权重或启动推理服务。

1. 在「加载设置」为本次加载指定的引擎优先。未点「保存偏好」时不更改单模型记录。
2. 对话选模、快捷加载、重新生成和允许加载的本机任务先用已保存的单模型引擎。旧版明确指定的引擎继续有效。选择「跟随全局」并保存，可保留其他参数。若返回 Studio 提示页，点「保存跟随全局」即可，无需启动 Studio。
3. 没有单模型指定时使用本机默认。初始为「自动选择」，沿用下表的格式路由。可选 llama.cpp、MLX 或 Splash。仅对匹配的本机模型使用首选项，不匹配时界面说明原因和按格式选出的引擎。Splash 家族由本地元数据匹配，加载前仍会校验主模型、模板和草稿。选中的环境缺失、禁用或损坏时请先配置或手动改选。应用不会代为启动 Studio。外部提供商、远程工作区及成员账户不读取此默认。

Go 通过 `/api/settings/default-engine` 读写当前工作区的 `bq_default_engine`，通过 `/api/inference/engine-route` 解析本次引擎。推导结果与单模型记录分开。加载时再核对预检选择，若已改变请重新打开加载设置。定时任务只允许已有权重与草稿，缺失时先从模型库主动加载一次。

| 本地内容 | 默认路径 | 需要注意 |
|---|---|---|
| GGUF | llama-server，无需 Python | 保留分片、量化、投影、草稿、Engram、LoRA 参数与自定义目录。GGUF 附件不作为普通聊天模型列出 |
| MLX 文本权重 | 独立 mlx-lm | 从配置量化字段、来源、仓库名和精度目录推断。名称和目录只是线索，最终以实际加载结果为准 |
| 普通 Safetensors | Studio | 本机 Studio 关闭时，打开「加载设置」可明确尝试独立 mlx-lm。请保存偏好，以便从选模窗口再次加载。仅适用于 mlx-lm 支持的文本结构 |
| 适配器、视觉配置的 MLX、其他专用权重 | Studio 或相应基础模型 | 适配器不单独交给 mlx-lm。GGUF LoRA 可在基础模型的高级设置中添加 |

在「模型库」添加目录或已有的缓存，选择「加载设置 → 检查模型与内存」。估算包括文件大小、可定位的 GGUF 附件、根据层数、KV 头、头维度、上下文、并行度和数据类型估计的 KV 缓存，以及计算缓冲。缺元数据时显示下限。量化开销、分配器、草稿 KV、共享内存回收和其他进程都会影响实际用量。

GGUF 读取文件头并尽量用运行中 /props 返回的实际窗口和视觉状态更新。视觉预检检查投影头，工具提示依赖模板中的工具定义和调用字段及属主开关，不能保证生成质量。目录模型读取 config.json 的文本配置、tokenizer_config.json 和 chat_template.jinja。忽略超大分词器占位值，窗口未知时标记为约 4096。独立 MLX 仅支持文本，不声明视觉或工具能力。自定义模型代码交给 Studio 审查。

## 独立 Splash

在 macOS 26.4+ 的 M3 或更新机型上，可明确选择 Splash 运行部分本地 GGUF、MLX 和 Safetensors 模型。BQTrain 自动检测已安装的官方 CLI，主动加载时会先匹配本地 DFlash2 草稿，缺失时经确认从当前模型源下载。详见[安装、模型兼容性和复验](splash.md)。

## 独立 MLX

在 Apple Silicon Mac 的可信 Python 虚拟环境中安装依赖。以下命令仅供需要创建新环境时使用。测试使用 Python 3.13 和 mlx-lm 0.32.2。

```sh
python3 -m venv "$HOME/.bqtrain/mlx"
"$HOME/.bqtrain/mlx/bin/python" -m pip install 'mlx-lm==0.32.2'
```

在「推理引擎 → MLX → 配置 Python」保存解释器绝对路径，点击「检测 MLX」。也可在「设置 → 推理与资源」中配置同一环境。查找顺序为已保存路径、环境变量 `BQTRAIN_MLX_PYTHON`、BQTrain 数据目录下的 `mlx/bin/python`。不安装也不修改 Studio 依赖。缺环境或平台不支持时，GGUF 和普通外部连接仍可使用。

Go 在检查或加载时检测模块，加载时用隔离模式启动内嵌 Python 工作程序。工作程序通过 mlx-lm 的 load 和 stream_generate 运行单个本地模型，禁用联网下载和自定义模型代码，以进程专用令牌保护随机回环端口。网关验证健康状态和模型别名。每个进程串行生成，支持默认或自定义模板、上下文上限、采样、停止序列、种子、计数和用量。取消会断开上游，在生成迭代间检查连接，长预填充可能延迟停止。MLX 特定的 Studio 卸载策略、ANE、推测解码和结构化输出不在独立路径中。

## 驻留和卸载

选择「设置 → 推理与资源 → 同时加载多个模型」。关闭时默认换模，内存足够时根据可用内存及 2 GiB 余量判断，总是允许时仍检查物理内存及新增模型的可用内存。启动设置可单次要求并存。一次只接受一个加载作业，重复请求已驻留模型复用进程。加载取消要匹配模型和请求 ID。替换或卸载正处理对话、定时任务或外部请求的进程会被拒绝。

在「本机推理进程」查看进程号、有效窗口、预估内存、请求数和空闲时间，可逐个卸载。空闲秒数默认 0，表示不自动卸载。策略适用于全部原生驻留模型，按最后一次请求结束计时，每秒检查。模型退出后会从列表移除，完全退出应用会回收进程和监听器。关窗留在菜单栏时服务仍在运行。

## 连接 bqAgent 或其他 OpenAI 兼容客户端

1. 先加载需要共享的模型。在「设置 → 推理与资源 → 本机 OpenAI 兼容 API」指定端口或保留 0，然后点击「开启本机 API」并确认授权。默认关闭，仅绑定 127.0.0.1。
2. 在客户端选择 OpenAI Chat Completions，填入界面给出的 Base URL（已含 /v1）和一次性显示的 API Key。使用进程行的模型 ID 或从模型列表读取。切勿使用桌面网关地址、Studio 密钥或子进程端口。
3. 持有本次密钥的本机进程可以访问所有当前及之后驻留的本机模型。密钥不写入配置、历史或日志。复制会进入系统剪贴板，请妥善保管。离开设置页后不能再次查看。关闭接口会中断请求并撤销密钥，再次开启生成新密钥。重启不会自动开启。

以下示例使用 zsh，输入令牌时不回显。请替换端口和模型 ID。

```zsh
BASE=http://127.0.0.1:18080/v1
read -rs 'KEY?API Key '
echo
bq_request() {
  printf 'Authorization: Bearer %s\n' "$KEY" | curl -sS -H @- "$@"
}
bq_request "$BASE/models"
MODEL='从列表复制的模型 ID'
bq_request -N -H 'Content-Type: application/json' "$BASE/chat/completions" \
  -d "{\"model\":\"$MODEL\",\"messages\":[{\"role\":\"user\",\"content\":\"你好\"}],\"max_tokens\":64,\"stream\":true}"
unset KEY
```

模型条目包含 context_length、max_context_length、context_estimated 和 capabilities。省略 stream 或设为 false 返回 JSON，流式为 SSE，正常以 [DONE] 结束。关闭请求即可取消，例如在 curl 中按 Ctrl-C。支持单个候选、文本消息、max_tokens 或 max_completion_tokens 及常用采样参数。具备工具模板的 GGUF 可接收客户端传入的工具定义，客户端负责工具执行。接口不会调用桌面工具、打开本地文件、读取个人对话、访问提供商、下载或加载模型。无浏览器跨域访问。请求体上限 8 MiB。错误包含 error.message、type、param 和 code，常见状态为 400 参数错误、401 未授权、404 路径或模型不存在、429 繁忙、502 引擎失败。流已开始后的异常通过 error 事件报告。本机 API 不包含 Responses、嵌入、图片和 Studio 管理接口。

## 独立 Transformers 评估

技术上可行。可复用现有进程、鉴权、模型占用和取消机制，以独立环境安装 torch、transformers、tokenizers 和 safetensors，按架构补充 sentencepiece、accelerate 等。加载本地 tokenizer 和 AutoModelForCausalLM，禁用远程代码，强制本地文件和 Safetensors。生成需配合迭代式文本输出、停止条件和独立线程，并按 CPU、MPS 或 CUDA 分别检查算子与精度。普通 Safetensors 只是容器，不能据此保证架构、量化、模板或适配器兼容。多模态需要单独处理器，部分量化依赖特定设备。权重转换、KV、缓存和后端临时缓冲可能同时占用内存。建议先验证小型纯文本模型的 CPU/MPS 一致性、取消、资源上限和回收，再开放独立选项。本版保留 Studio 路径，未实现独立 Transformers 推理。

## 离线定向验收

在仓库根目录、已有前端依赖和 Go 缓存的环境运行。先将 PY 指向含 mlx-lm、torch、transformers、tokenizers、gguf 和 numpy 的解释器。浏览器测试需要已安装的 Playwright 模块和 Chromium 可执行文件绝对路径。以下使用临时目录，不需要真实模型、商业服务或 Studio 进程。

```sh
D=$(mktemp -d)
export BQTRAIN_MLX_PYTHON="$PY" BQ_NATIVE_MLX="$D/MLX-Test"
export BQ_NATIVE_FIXTURE="$D/BQ-Tiny-F16.gguf" BQ_NATIVE_ENGINE="$(dirname "$(command -v llama-server)")"
export BQ_SERVICE_UI="$D/dist" HF_HUB_OFFLINE=1 HF_HOME="$D/hf" HF_HUB_CACHE="$D/hf/hub"
export BQ_NATIVE_PLAYWRIGHT="$PLAYWRIGHT_MODULE" BQ_NATIVE_CHROMIUM="$CHROMIUM_BINARY"
export GOCACHE="$(go env GOCACHE)" GOPATH="$(go env GOPATH)"
export HOME="$D" OLLAMA_MODELS="$D/ollama"
"$PY" -IB scripts/tiny_model.py "$BQ_NATIVE_MLX"
"$PY" -IB scripts/tiny_gguf.py "$BQ_NATIVE_FIXTURE"
(cd frontend && npm run check && node --test src/chat/protocol.test.mjs src/models/catalog.test.mjs && node_modules/.bin/vite build --outDir "$BQ_SERVICE_UI")
go test -race -count=1 -timeout 120s ./internal/native . -run '^Test(CheckpointMetadata|RuntimeBoundaries|RuntimeLease|MLXLifecycle|NativeAbnormalExit|CancelStream|TaskLifecycle|TaskLegacyAndConcurrency|NativeBrowser|ModelStudioBrowser|ModelStudioRequirement|LocalSnapshotMatrix|NativeRemote|NativeCold|NativeEngine|ScheduledNativeEngine|NativeDualEngine|RuntimeBrowser|ProviderMemberBoundary|ProviderStudioTransition|ProviderBrowser|Arguments|NumericArguments|InvalidMetadata|CrashRecovery)$' -v
```

双引擎、模型加载与进程回收使用随机小权重和实际运行时。浏览器使用生产前端、真实 Go 网关及桌面桥替身。模型源、远端、身份切换和外部提供商使用回环替身。此验证不覆盖大权重、长时压力、真实多模态、原生签名窗口、真实 bqAgent 应用、真实 Studio 训练和跨平台部署。

## 本轮记录

在 `dev/arch_20261224` 的 `a7c6e7d` 上实施，初始工作区干净。变更涉及 internal/native、local.go、Vue 模型库与选模、推理设置与运行环境、版本信息、定向测试和说明。未改动 .openidea。

- macOS arm64 上，25 个顶层 Go 定向用例带竞态检查通过，无跳过。实际 mlx-lm 0.32.2 和 llama-server 同时驻留，分别通过兼容 API 流式与非流式回答。实测空闲回收后由隔离的普通任务重新载入 MLX，未启动 Studio。验证了用户取消、异常退出、重新加载和父进程上下文取消后的回收。
- Chromium 通过 Vue、Go 和 SQLite 跑通 MLX 设置、检查模型与内存、加载、选模与对话、进程监控、空闲策略、密钥授权与撤销、手动卸载。另测 GGUF 下载与对话、Studio 按需确认和外部提供商流程。22 个模型库与聊天协议用例、Vue 类型检查、Vite 临时目录构建、Go vet 和 git diff --check 通过。
- 保留限制包括每次仅一个加载作业、外部接口只访问已驻留模型、独立 MLX 单进程单路文本、长预填充取消延迟和估算误差。若加载新模型前为释放资源已卸载旧模型，新模型随后启动失败时需要手动重新加载旧模型。


## 引擎管理定向复验

在 Apple Silicon 上使用临时工作区、合成权重和回环进程替身。浏览器用例另需已有的 Chromium 和 Playwright，设置 `BQ_NATIVE_CHROMIUM` 与 `BQ_NATIVE_PLAYWRIGHT` 指向可执行文件和模块。测试使用安装响应替身，实际的 Metal 性能和官方网络下载不在此范围。

```sh
D=$(mktemp -d)
export BQ_SERVICE_UI="$D/dist" BQ_ENGINE_SHOTS="$D"
(cd frontend && npm run check && node_modules/.bin/vite build --outDir "$BQ_SERVICE_UI")
go test -race ./internal/native -run '^Test(EnginePreference.*|ReleaseRefresh|SplashPreflight|SplashDraftTransfers|SplashDraftDedupAndCancellation)$' -count=1
go test -race . -run '^Test(EngineRoutes|EngineOwnerIsolation|EngineManagerBrowser)$' -count=1 -v
```
