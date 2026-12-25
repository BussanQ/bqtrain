# 在 BQTrain 中独立运行 Splash

本机属主可按模型选用 Splash，也可将它设为兼容模型的默认引擎。原有 GGUF、独立 mlx-lm 和 Studio 的默认选择保持不变。浏览和设置不会启动推理服务，也无需运行 oMLX。检测只在本机检查设备并执行可信 CLI 的 `--version`。需要切回 Studio 时沿用原有兼容模式、成员和远程服务设置。

## 使用步骤

1. 使用 Apple M3 或更新芯片、macOS 26.4+ 和 arm64 版 BQTrain。安装官方发行版，检查版本和绝对路径。
   ```sh
   brew install incoai/tap/splash
   splash --version
   command -v splash
   ```
   适配器按 1.9.1 版接口开发，接受 1.9.1 及更新的 1.x。官方包自带所需运行时。无需配置独立 MLX Python 或 Studio Python。不要填写模型仓库提供的启动脚本或包内的原生引擎二进制。只选择可信的 `splash` CLI。
2. 在「模型库 → 推理引擎」或「运行环境 → 推理引擎」打开 Splash 的「安装引导」。复制命令到终端自行安装后，点「重新检测」。应用不代为执行安装命令。可在「配置路径」或「设置 → 推理与资源」管理同一 CLI。仅在 `/opt/homebrew/bin`、`/usr/local/bin`、`~/.local/bin` 和 `~/bin` 内查找 `splash`，按 PATH 中的顺序优先，再补查标准目录。不会遍历 PATH、工作目录或模型目录查找脚本，也不会自动安装或升级。其他位置可手动指定绝对路径并保存。手动路径无效时不会改用别处的程序。取消自动发现且清空路径后保存可禁用后续启动，原有空路径设置仍代表禁用。重新勾选并保存可恢复自动发现。
3. 准备完整的主模型，如 `mlx-community/Qwen3.8-27B-4bit` 的完整目录或 `unsloth/Qwen3.8-27B-GGUF` 的一个完整 GGUF 版本。分片须齐全，目录模型还需对应的分词器与模板。遵守主模型与草稿各自的许可。
4. 在「模型库 → 加载设置」选择 Splash，草稿路径留空。出现 Studio 提示时可点「使用独立 Splash 加载文本模型」。界面显示本地匹配结果或待下载仓库、来源与预计大小。确认加载后，缺失的草稿会自动下载、校验并继续加载。可先试上下文 4096、并行请求数 1。Metal 预算 0 或留空为自动，多模型并存建议分别指定预算。更改已驻留模型参数时勾选「强制重新加载」。
5. 选择「保存偏好」后，对话加载、历史重试和允许加载模型的本机定时任务都能使用该引擎。对话发现缺少草稿时会在加载前询问。浏览、保存、检查内存、定时任务均不会下载草稿。手动填写的草稿绝对路径优先，路径错误或不兼容会明确报错，清空后可恢复自动匹配。设置页可查看窗口、空闲卸载或主动卸载，正在生成时先停止。
6. 若要供其他本机客户端使用，按[本机 API 说明](native-inference.md#连接-bqagent-或其他-openai-兼容客户端)单独授权。只共享驻留模型列表和文本 Chat Completions。客户端使用网关分配的模型 ID 和本次临时密钥。关闭请求可停止生成。

## 草稿匹配与下载

映射依据 [Splash 1.9.1 家族表](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/install/families.py#L175)、[主模型尺寸校验](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/runtime/model/ModelDescriptor.mm#L310)、[GGUF 转换](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/install/gguf.py#L438)和[草稿组件](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/install/upstream.py#L2090)。以下为公开 Hugging Face 清单的近似十进制体积，实际以当前模型源清单为准。

| 主模型家族 | 自动获取的草稿 | 预计下载 |
|---|---|---:|
| Qwen3.8-27B | incoai/Qwen3.8-27B-DFlash2 | 3.85 GB |
| Qwen3.6-35B-A3B | incoai/Qwen3.6-35B-A3B-DFlash2 | 1.05 GB |
| Qwen3.5-122B-A10B、Ornith-1.5-122B | incoai/Ornith-1.5-122B-DFlash2 | 1.86 GB |
| Qwen3.8-Flash-Next | incoai/Qwen3.8-Flash-Next-DFlash2 | 1.21 GB |
| Qwen4-35B-A3B | incoai/Qwen4-35B-A3B-DFlash2 | 0.79 GB |
| Flint | incoai/Flint-DFlash2 | 0.81 GB |
| Inkling-2-Mini | incoai/Inkling-2-Mini-DFlash2 | 0.99 GB |
| Muse-Glimmer-1.5-30B | meta-models/Muse-Glimmer-1.5-30B-assistant | 5.54 GB |

- GGUF 和目录模型都要匹配架构、宽度、层数、词表、原生上下文、注意力头数及维度。GGUF 扣除 MTP，Inkling 2 两种布局归一到 24 层权重、48 次应用。Qwen4 与 Qwen3.6 的尺寸相近，按架构和上下文区分，并检查草稿的因果注意力配置。
- 优先检查已有缓存快照、下载目录及已登记的本地目录，Qwen4 也能复用已缓存的 `RadixArk/Qwen4-35B-A3B-Dflash2`。自动匹配会核对草稿的掩码令牌、目标层序列及关键张量。离线使用时先准备完整目录。已有文件若与清单冲突会保留并报错，可手动指定另一份完整目录。
- 自动下载沿用当前 Hugging Face 端点或 ModelScope 同名仓库，安装器仅取 `config.json`、`model.safetensors` 和 Ornith 的 `mask_embedding.safetensors`。清单不符、来源无该仓库、需要权限或离线时请检查网络、权限、手动目录或自行切换模型源。不会自动切源、使用备用镜像或向 ModelScope 发送 HF 令牌。其他格式或自定义分片请手动准备完整目录和索引。
- 下载使用 BQTrain 模型缓存和下载历史。下载前校验配置，文件按固定提交版本取回并校验长度、摘要和 Safetensors 头。取消加载或在下载队列取消后，可再次加载续传。历史中的「重新下载」只补齐草稿，不主动启动模型。缓存命中时无需联网，只读取配置与张量头，最终模型检查由 Splash 完成。

## 适用范围

- 1.9.1 的目标系列包括 Qwen3.8-27B、Qwen3.6-35B-A3B、Qwen3.5-122B-A10B（含 Ornith）、Qwen3.8-Flash-Next、Qwen4-35B-A3B、Flint、Inkling-2-Mini 和 Muse-Glimmer-1.5-30B。见[目标格式与草稿配对](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/README.md#models)。支持其中兼容的 GGUF、MLX 或 Safetensors 权重。文件后缀、仓库名和量化位数均不足以确定能否加载。预检读取配置、GGUF 元数据、分片及草稿，最终由 Splash 校验张量、分词器和模板。
- 本接入使用 Metal、DFlash2 和文本模式，关闭 ANE 预填充、Web UI、磁盘 KV 缓存及 Splash 自身空闲计时。这样可省去每个临时实例的 ANE 首次校准，由 BQTrain 统一回收模型。暂不开放视觉、音视频、PDF、LoRA、Engram、自定义模板、远程模型代码及 Studio 代码工具。允许本机工具时沿用 Go 的权限和审批，兼容 API 中的工具由客户端执行。模型是否遵循工具、思考开关和结构化输出指令取决于具体系列。
- 每次加载使用独立进程组、临时 HOME、私有目录中的 Unix 套接字和随机环境变量密钥。按 `--model-dir`、`--draft-model`、`--offline` 启动，不转发用户令牌或代理配置。进程不监听 TCP。网关检查 `/ready`、带鉴权的 `/v1/models` 中的精确别名和上下文，随后检查 `/health`。主动卸载、启动取消、异常退出或持续健康失败会回收进程与临时目录。操作系统强杀整个桌面应用时无法保证清理。
- 上下文 0 表示交给 Splash 自动选择。实际值可能因内存而缩短。预检显示目标与草稿文件体积，调度先用显式预算或文件体积估计，加载后尝试读取 `/status` 的 Metal 硬预算。预算不等于进程实际占用。大于物理内存的稀疏专家模型若可由 Splash 部分流式加载，需显式指定可容纳的预算。并存时还受 BQTrain 的内存检查约束。
- 使用 `/v1/chat/completions/count_tokens` 和 `/v1/chat/completions`，支持 JSON 和 SSE。保存回答、推理片段、首字耗时和用量。Splash 的 `prompt_n` 已含缓存；`predicted_per_second` 排除首批推测 token。直接采用引擎速率，缺失时不按 llama.cpp 或 mlx-lm 的公式推算。取消会关闭上游连接，尚未收到统计时只有部分信息。

## 上游与许可

- [Splash 1.9.1](https://github.com/incoai/splash/tree/4250b8664936b2cfb21d556bea517c9dfe1961a8) 的 [CLI](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/install/launcher.py)、[GGUF 层数](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/install/gguf.py#L472)、[模型校验](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/docs/models.md)、[套接字和鉴权](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/docs/server.md#network-and-authentication)、[API 与统计](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/docs/api.md)。
- [oMLX 接入说明](https://github.com/jundot/omlx/blob/dca25f1d6b5a893ea03c25af6f0dd971508b0a38/docs/Splash.md)和[引擎实现](https://github.com/jundot/omlx/blob/dca25f1d6b5a893ea03c25af6f0dd971508b0a38/omlx/engine/splash.py)提供了按模型启动、匹配草稿和读取预算的参考。BQTrain 直接使用官方本地文件接口和已有 Go 网关，无需 oMLX 主服务、Python 包或 Hub 缓存映射。
- [Splash](https://github.com/incoai/splash/blob/4250b8664936b2cfb21d556bea517c9dfe1961a8/LICENSE) 与 [oMLX](https://github.com/jundot/omlx/blob/dca25f1d6b5a893ea03c25af6f0dd971508b0a38/LICENSE) 均为 Apache-2.0。本次未打包两者源码、二进制、模型或分词器。单独分发时应核对相应 LICENSE、NOTICE、第三方依赖和模型条款。

## 定向复验

在 APFS 临时目录运行。合成脚本联网读取固定版本的公开配置、分词器和张量头并校验 SHA-256，使用稀疏文件将全部张量置零。含可选 GGUF 的逻辑文件大小约 36 GB，实际下载约 24 MB。运行时仍要容纳真实规模的网络，建议 32 GB 以上。请勿将稀疏文件复制、同步或打包。以下命令在已有 Go、前端依赖和可信 Splash CLI 的环境执行。

```sh
D=$(mktemp -d)
python3 -IB scripts/splash_fixture.py "$D/weights" --gguf
export BQ_SPLASH_CLI="$(command -v splash)"
export BQ_SPLASH_TARGET="$D/weights/Qwen3.8-27B-MLX-test"
export BQ_SPLASH_DRAFT="$D/weights/draft"
export BQ_SPLASH_GGUF="$D/weights/Qwen3.8-27B-UD-Q4_K_M.gguf"
export BQ_SERVICE_UI="$D/dist"
(cd frontend && npm run check && node_modules/.bin/vite build --outDir "$BQ_SERVICE_UI")
go test -race ./internal/native -run '^TestSplash' -count=1
go test . -run '^TestSplashInference$' -v -count=1
```

浏览器复验另设 `BQ_NATIVE_PLAYWRIGHT`（模块路径）和 `BQ_NATIVE_CHROMIUM`（可执行文件），执行 `go test . -run '^TestSplashBrowser$' -v -count=1`。多引擎复验按[本机推理定向验收](native-inference.md#离线定向验收)准备 `BQ_NATIVE_ENGINE` 和 `BQ_NATIVE_FIXTURE`，执行 `go test . -run '^TestSplashAlongsideGGUF$' -v -count=1`。浏览器使用临时工作区及桌面桥替身，在临时 HOME 安放启动器，用回环 HTTP 服务传输合成草稿，首次中断后续传。需约 4 GB 额外临时磁盘空间。Vue、Go、Splash 和 Metal 均实际运行。零权重可验证请求链路、调度与资源回收，无法验证真实回答质量或作为性能基准。
