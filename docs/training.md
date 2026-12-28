# 训练、记录与导出

桌面应用与独立网页服务共用[训练调度器](../internal/native/training.go)。Go 先验证输入和权限，登记启动请求并预留资源，再启动一次性计算进程。启动、停止、恢复、记录、分享和导出都由当前工作区处理。对照实现位置、模块测试与硬件验证范围可查[功能对照](studio-parity.md#训练与计算资源)。

## 配置环境

「运行环境」可安装独立 Python 3.13 环境，也可选择用户自行维护的解释器。uv 在 `envs/training-*` 创建新环境并检查库导入，成功后才切换。已保存路径优先，其次为 `BQTRAIN_PYTHON`，最后为安装器记录的环境。点击「检查训练库」可查看当前解释器报告的已安装版本。打开工作区、查阅记录和复制同格式适配器不需要启动 Python。

在「运行环境」可以查看当前解释器、托管环境状态、安装目标和可用磁盘空间。修复时会另建目录，检查通过且配置写入成功后切换，保留原有环境。独立服务首次安装也可使用 `bqtraind -install-training auto`。安装选项有 `mlx`、`cuda`、`cuda128`、`rocm`、`xpu` 与 `cpu`，可用性受主机平台限制。

在 Apple Silicon 和 NVIDIA 环境中，安装器使用 Unsloth 核心库。部分官方发行包内附带独立应用代码，安装器会从**本次新建的专用环境**中排除 `studio` 包，再检查导入。不会改动用户指定的 Python 或既有环境。只做普通 MLX 文本微调时也可以使用仅装有 MLX、mlx-lm、Transformers、Datasets 及其依赖的自备环境。结构化决策和草稿模型需要匹配的 `unsloth`、`unsloth_zoo`。

| 路径 | 实现和输入 |
| --- | --- |
| Apple Silicon 文本训练 | MLX 与 mlx-lm。支持 LoRA、4 位基座、rsLoRA、DoRA、未量化全量微调和继续预训练。全量训练使用 FP32 参数与优化器状态，内存开销较大 |
| NVIDIA 文本与视觉 | 直接调用 [Unsloth 模型加载接口](https://github.com/unslothai/unsloth/blob/main/unsloth/models/loader.py) 和适配器接口。需要可用的驱动、PyTorch、Unsloth 与匹配的训练库 |
| PyTorch 文本 | Transformers Trainer 与 PEFT。CPU 路径用于小模型，以未量化的 FP32 训练，避免半精度优化器状态下溢 |
| DPO、ORPO、KTO、GRPO | TRL 训练器。Apple Silicon 走 CPU。GRPO 每组生成数须整除有效批次，vLLM 需要 CUDA |
| 嵌入、分类、语音、视觉 | Sentence Transformers 对比学习、序列分类、语音转文本、图文或视频问答微调。按模型结构选择目标模块 |
| 结构化决策 | 使用 [FastDecisionModel](https://github.com/unslothai/unsloth/blob/main/unsloth/models/decision.py) 和 DecisionTrainer。支持 Clef、Laya，以及 Apple Silicon 上的兼容 d1 模型 |
| 推测解码 | Go 在主模型保存并释放进程后，调用 [Unsloth Zoo](https://github.com/unslothai/unsloth-zoo/tree/main/unsloth_zoo/speculative) 的 EAGLE-3、DSpark 或 MTP 训练器 |
| 图片 LoRA | Diffusers 的 SD 1.5 与 SDXL UNet。支持同名文本说明、梯度累积、SNR 加权、样图、保存与恢复。非 CUDA 环境走 CPU |
| 图像和视频 DiT | 按系列选择 FLUX、Wan、LTX、SD3、Qwen Image 等模型。流匹配、EMA、采样及恢复能力取决于系列。参见[媒体训练矩阵](studio-parity.md#图像与视频训练)。视频解码需要 PyAV |

模型仓库自带 Python 代码默认关闭。确需运行时，先检查文件、版本与内容指纹，再对本次来源进行授权。源端点、版本、文件内容或授权发生变化时需重新核对。自定义代码具有当前系统用户的文件和网络权限，指纹校验只确认内容一致。成员和受限会话不能发放此类授权。

GGUF 训练限支持该格式的 CUDA 文本后端，需要单文件权重。请指定文件名，或选定只匹配一个文件的量化版本。调度限于一台主机。

## 操作流程

1. 在「数据集」导入本地文件，选用 Hub 仓库和已有缓存，或将数据配方产物送入训练。S3 可指定单个对象或路径前缀。前缀需要列出对象和读取文件的权限，同一前缀的分片按名称排序，支持 JSON/JSONL、CSV、TSV、TXT 或 Parquet。请为原始文件和数据缓存预留空间。
2. 在「新建训练」选择模型目录、Hub 标识或已有权重。检查模型类型、序列长度和目标层。训练使用选定的本地模型路径或缓存快照，恢复时应保留原位置。
3. 在「训练数据」核对列映射、子集、训练分片、切片和评估数据。文本支持原文、指令与回答、多轮消息等格式。「预览 Token」与训练共用分词和回复掩码逻辑。仅训练回复时，应确认截断后仍有可训练的回答。
4. 指定步数或轮次、批次、梯度累积、学习率、检查点周期和保留数量。流式训练必须指定步数。默认本机一次只执行一项训练或导出，避免多个大任务抢占设备。
5. 查看「训练监控」中的阶段、进度、损失与学习率。关闭页面不影响任务。「停止并保存」等待安全步骤，立即停止会取消计算进程组。菜单栏显示当前任务和步数。
6. 从「训练记录」查看曲线、比较运行、下载指标 CSV、复用参数或恢复。恢复使用同一基座和完整检查点，目标总步数包含已完成的步数。新运行写入独立目录。异常退出后，未结任务标记为中断，可用的检查点保留。删除记录与删除产物分开处理。删除产物会核验工作区和目录归属，并检查模型、嵌入与媒体进程的占用情况。权重仍在而优化器缺失时，可以导出或试用权重。

### 输入与提交

- 模型和数据集可通过内置目录搜索。Hugging Face 支持[短名称与完整仓库标识](https://huggingface.co/docs/huggingface_hub/package_reference/utilities)，也可粘贴仓库首页。读取推荐配置或读取分片时，短名称会解析成 Hub 返回的完整标识。仅检查本地状态时不联网。固定的缓存快照失效后，先重新选择来源。明确接受从 Hub 重取才会解除可切换的缓存选择。
- 「检查在线仓库访问权限」会读取所选仓库的元数据，并对受限仓库核对[读取权限](https://huggingface.co/docs/huggingface_hub/main/en/package_reference/hf_api)。新提交的训练在启动工作进程前复核未缓存的 Hub 输入。通过预检的远程数据集使用同一提交版本读取训练与验证分片。只含旧版加载脚本的仓库请先转换为通用数据文件，再导入。
- 将多个文件拖入训练或验证区域，可分别指定 CSV 分隔符或使用 Pandas 列式 JSON。上传时可取消，需等两组上传结束才能提交。也可从对话导出已核对的纯文本训练样本。模型输入中含私人信息时，先检查预览和最终产物。
- 数据量明确时，Go 根据切片、验证留出、批量大小、梯度累积和实际数据并行度折算每轮步数。GRPO 额外考虑每组生成数。建议区间为 30 至 3,000 步，只有点击采用才更改表单。参数数量折算的显存仅供比较，未包含全部激活和引擎工作区。
- LoRA+ 的学习率倍率应大于 0 且不超过 1024。继续预训练至少选择一个投影模块。偏好训练需要为回答保留上下文，KTO 的批次要求随损失函数而定。GRPO 至少保留一个非零权重的奖励项。
- 启动申请有独立 ID。网络中断后界面按 ID 查询接收状态，重复提交同一申请可以找回同一任务。预检阶段也能取消。运行中的「停止并保存」依赖计算库到达可保存的步骤，强制停止可能只保留此前的完整检查点。

已有工作区中的旧训练记录和指标会在首次打开时导入。可以复用参数或从原位置导出权重。旧记录不能直接恢复优化器，删除记录不会删除旧文件。

### 调度与并行

- **单设备**。默认使用第一张可见显卡。界面编号遵循进程继承的 `CUDA_VISIBLE_DEVICES`，不会扩大可见范围。在 Apple Silicon 上遇到 MLX 未适配的文本模型结构时，可以在基础模型页改选 PyTorch CPU。
- **分层切分**。在多张 CUDA 显卡间分布单个模型。单进程按指定设备顺序加载，支持从界面给每张卡设置显存预算。自动模式显式勾选多张卡时也走这条路径。
- **单机 DDP**。每个进程加载完整模型。全局每步样本数等于每批样本数乘以梯度累积步数和进程数。Go 为各进程分配编号和独立工作目录，使用临时文件协调同步。CPU 用 Gloo，CUDA 用 NCCL。第一个进程发布指标，任一进程失败会取消其他进程。恢复时保持原进程数。支持文本监督学习、全量微调、继续预训练和视觉语言任务。参考 [Unsloth DDP 说明](https://unsloth.ai/docs/basics/multi-gpu-training-with-unsloth/ddp)。
- **高级布局**。在支持 Unsloth 的多卡环境中，可选 FSDP2、张量并行 TP、流水线并行 PP、上下文并行 CP、专家并行 EP 或自定义布局。Go 在启动前检查 DP × TP × PP × CP 与设备数是否一致。EP 要求兼容的专家数量，不能与 TP、PP 或 FSDP2 同用。按行分片嵌入要求 FSDP2。并行、层卸载、量化和具体训练目标存在互斥项，请以规划结果为准。只有 DP 维度放大全局批次。
- **媒体训练**。按模型系列和可用设备选择单设备或 DDP。多进程时 Go 为各进程指定可见设备并协调停止、检查点与状态汇总。

### 监控、通知和记录

- 可查看模型下载字节、速率、剩余时间、训练阶段、损失、学习率、梯度、验证结果、奖励及训练进程峰值。部分驱动不提供温度或功耗。
- 支持层卸载的工作进程上报采样后，「层卸载状态」可按进程和层组查看每层位置、传输时间和等待占比。只保留活动任务最新样本，不根据显存曲线推算层位置。
- 历史曲线按各指标实际采样步数绘制。可调整平滑、均值线、对数坐标、显示窗口和分位数裁剪。显示设置按账号保存，导出 CSV 保留原始指标。长任务按需加载较早的指标。
- 设置中可开启训练结束通知。通知只含任务状态等摘要，点击后可回到任务。记录页还可生成有期限的预览链接，分别授权指标、单张样图或检查点对话试用。用完后在原工作区撤销。

### 最小样本

每个示例是一条独立的 JSONL 记录。请为同一任务提供多条结构一致的样本。

```jsonl
{"instruction":"把颜色翻译为中文","input":"blue","output":"蓝色"}
{"messages":[{"role":"user","content":"2 加 3 等于几？"},{"role":"assistant","content":"5"}]}
{"text":"继续预训练使用领域文本。"}
```

偏好数据常用 `prompt`、`chosen`、`rejected`。KTO 可使用 `prompt`、`completion`、布尔值 `label`。GRPO 按所选奖励规则提供 `prompt` 和参考 `answer`。嵌入使用成对的文本列，分类使用 `text` 和整数 `label`，语音使用 `audio` 和 `text`，视觉使用 `image`、`question` 和 `answer`。本地素材应位于所选数据文件的目录内，建议用「选择路径」保留文件之间的相对关系。远程样本应嵌入素材。视觉语言模型可使用 `video`、`question` 和 `answer`，视频输入取开头最多 8 帧，需要兼容的视频处理器。仅计算回答损失时，按处理器实际展开的视觉词元确定掩码。

### 标签分类与结构化决策

「决策与分类」默认用整数标签训练序列分类器。要针对一条状态回答多个结构化问题，可选择「新增 Clef 决策头」或已保存的本机 Clef 模型。以选择题为例，`questions` 和 `gold` 的问题名一一对应，答案是候选项的名称。

```jsonl
{"state":{"object":"晴朗的天空"},"questions":{"color":{"type":"choice","instructions":"物体是什么颜色？","criteria":{"blue":"蓝色","red":"红色"}}},"gold":{"color":"blue"}}
```

已训练的 Clef、Laya 或 d1 产物可在记录页试用。选择兼容的检查点和决策头，输入状态与问题，可在表单和 JSON 间切换。支持选择题、等级评分、真假判断和混合问题。Laya 只接收文本状态。可先查看请求和可用的输入词元数。模型返回的原始分数与选项概率未经校准。

「设置 → 结构化决策」可以发布本机模型，开放 `/v1/systemone`，复制不含真实凭据的 cURL 示例。向外部连接发送内容需要单独确认。导出时保留决策头，选择兼容的适配器或合并权重，不能直接使用语言模型的 GGUF 转换器。

### 微调后训练草稿模型

单设备、非 GGUF 的文本 LoRA 或全量微调可在「运行设置」开启「微调后训练」。先检查模型结构，自动策略优先选择适配的 MTP 头，其他兼容模型选择 EAGLE-3。DSpark 适合 Qwen3。使用已有目标模型回复或重新生成样本，按配置限制样本数量、训练轮次和草稿步数。MTP 优先使用本地原始权重中的头，没有可用头时由计算库初始化。

主模型先保存到本次训练目录，再单独训练草稿并保存到 `drafter/`。Apple Silicon 上的草稿阶段用 PyTorch CPU，必要时会临时合并 MLX 权重。预留完整目标模型的内存和临时磁盘空间。记录页可以复制草稿目录。第二阶段失败仍可导出主模型。部署草稿需要与主模型匹配并支持相应格式的推理引擎。

### 图片与视频数据

选择包含图片或视频的文件夹，也可通过页面上传并编辑说明。图片支持 PNG、JPEG、BMP 和 WebP。视频支持 MP4、MOV、M4V、MKV、WebM 和 AVI 容器，实际解码取决于 PyAV。说明可用同名 `.txt`、`.caption`，或 `metadata.jsonl` 中的 `file_name` 和 `text` 列。视频训练的最小帧数和间隔由模型系列决定，最多 129 帧。图像和视频模型分别筛选自身可用的文件。开启宽高比分桶后，相近宽高比的素材会分在同一批次。每轮对各组素材打乱后遍历，最后不足一批也会参加计算。

## 导出

- 默认仅写入本机。选择新的保存目录。相对路径解析到工作区的 `exports` 目录。Go 先在目标旁的临时目录生成和检查产物，再重命名发布，已存在的目标不会被覆盖。
- 适配器导出可保持训练格式。标准线性层 MLX LoRA 可以转 PEFT。合并需要能读取训练时的基础模型。仅导出适配器时不会合并基座。
- MLX 4 位训练的适配器按训练时的精度合并，写成 FP16 也会保留量化造成的差异。PEFT 只携带适配器，搭配原始高精度基座时，生成内容可能不同。建议用相同的提示、模板和采样参数比较结果。
- 语音、视觉、视频和分类适配器使用对应模型类合并。处理器、模型头和分词器随权重保存。嵌入模型导出会保留训练目录的内置池化、归一化和投影层。可用「检查模型」确认本地基座信息。填写 Hub ID 后检查会读取模型仓库配置。
- Apple Silicon 内置部分 Llama 架构的 F16 GGUF 转换。其他架构可在启动应用前设置 `BQTRAIN_LLAMA_CONVERTER_DIR`，指向可信的 [llama.cpp 源码目录](https://github.com/ggml-org/llama.cpp)。解释器需要安装相应转换脚本的依赖。GGUF LoRA 需要 `convert_lora_to_gguf.py`，量化需要选定引擎目录内的 `llama-quantize`。预留临时高精度权重和最终模型的磁盘空间。
- 仅显式开启发布后才向官方 Hub 发起上传，需核对目标仓库和可见性。适配器指向本机基座时，请填写可公开的基座仓库 ID。训练记录和预设会移除专用凭据字段，但用户填写的文本、路径、模型卡和日志可能含敏感信息。

### MoE 专家裁剪

在完整模型、16 位合并或 GGUF 导出中选择 REAP。指定裁剪比例、校准样本数和数据集，支持用文件选择器授权的本地数据或 Hub 仓库。样本应含 `text`、`messages` 或 `input_ids`。请保证保留的专家数足以完成路由。Go 校验配置，计算进程调用 Unsloth 核心库的 `reap_prune`。在 Apple Silicon 上此步骤走 PyTorch CPU。先合并适配器，再按层校准和裁剪，原始模型保持不变。输出包括 `unsloth_reap.json`，记录各层保留的专家。继续转换 GGUF 需要独立 llama.cpp 转换脚本。

### 合并后压缩

在「导出 → 合并模型」点击「检查压缩格式」。Go 会按需检查所选解释器，不在导出时安装或升级软件。Apple Silicon 的独立训练环境包含 [torchao](https://huggingface.co/docs/transformers/quantization/torchao)，可用于 FP8 和 INT8 权重量化。[LLM Compressor](https://github.com/vllm-project/llm-compressor) 的动态 FP8、静态 FP8、W8A8、W4A16、MXFP4、MXFP8 和 NVFP4 按已安装版本的可用方案列出。静态 FP8 和 NVFP4 请用文件选择器指定本地文本或对话样本。

当前压缩路径针对因果语言模型。一次批量转换只为压缩准备一份临时 16 位模型。Go 等待合并进程释放后，再为每种格式启动独立离线进程。请为中间权重和最终产物预留磁盘空间。不同量化方案对分组大小、层宽和推理硬件有各自要求。导出结果需要匹配的 Transformers 和量化库或兼容推理引擎。

可以通过 `BQTRAIN_COMPRESSION_PYTHON` 指定单独的压缩解释器，保留训练环境中的依赖版本。以下为在本机验证过的独立 CPU 环境示例，需另用 `BQTRAIN_PYTHON` 指定训练解释器。

```sh
uv venv --python 3.13 .tools/compression
uv pip install --python .tools/compression/bin/python 'llmcompressor==0.16.0' 'torchao==0.18.0'
export BQTRAIN_COMPRESSION_PYTHON="$PWD/.tools/compression/bin/python"
make check-compression
```

### AMD Q4NX

在「导出 → AMD Q4NX」选择 Q4_0、Q4_1 或 Q4_K_M 的单文件 GGUF，再指定与其匹配的基座目录或 Hub 仓库。也可在 GGUF 导出中同时转换，结果保存在 `npu-q4nx` 子目录。Q4NX 只保存到本机。输出包括 `model.q4nx`、配置和分词器。用 NPU 部署时还需匹配的设备、引擎和模型架构。

转换使用 [AMD FastFlowLM 独立转换器](https://github.com/ROCm/FastFlowLM/blob/main/flm-dev-kit/FLM_Q4NX_Converter/README.md)。启动应用前将 `BQTRAIN_Q4NX_CONVERTER_DIR` 设为可信的 `FLM_Q4NX_Converter` 绝对目录，保留 `convert.py`、`q4nx/` 和 `configs/`。默认使用训练解释器，可以用 `BQTRAIN_Q4NX_PYTHON` 指向专用解释器。Go 按仓库版本下载并核验用户选择的文件，直接运行转换脚本，不把 Hub 令牌交给它。设置好转换器并安装 llama.cpp 后，`make check-mlx` 会额外验证独立转换和批量转换。

## Go 与计算子进程

`internal/native/training.go` 管理启动请求 ID、互斥和任务生命周期。训练记录保存在 `bq_train_runs`，稀疏指标保存在 `bq_train_metrics`。状态轮询与 SSE 都由 Go 提供。训练子进程只处理一次计算，从标准输入接收配置，通过带前缀的 JSON 事件汇报进度和结果。子进程不管理工作区数据库，也不提供训练 HTTP 服务。多进程训练使用本机进程间通信。退出时 Go 负责取消与回收。

| 路径 | 说明 |
| --- | --- |
| `/api/train/runtime`、`hardware`、`parallel/capabilities`、`parallel/plan` | 按需检查训练库、读取硬件和规划设备 |
| `/api/train/catalog`、`local-models`、`source-status`、`cache-status`、`verify-sources` | 训练目录、可用基座、缓存状态与切换确认 |
| `/api/train/step-guidance`、`offload`、`/api/settings/training-charts` | 步数建议、层卸载采样和图表设置 |
| `/api/train/token-preview`、`start`、`status`、`progress`、`stop` | 预览、启动、状态、事件流和带任务 ID 的停止 |
| `/api/train/start-requests/{id}`、`/api/train/runs` | 启动确认、取消与历史记录 |
| `/api/train/decision/score`、`/api/train/drafter-capability` | 本机结构化决策评分与草稿策略检查 |
| `/api/train/diffusion/` | 图片、说明、样图、媒体训练与记录 |
| `/api/models/checkpoints`、`/api/export/` | 目录扫描、导出、状态、日志和取消 |

## 已验证范围

下列为项目历史验证记录。当前对照检查使用模拟 Hub、临时工作区、合成训练事件和无 GPU 的浏览器，未重跑需要加速设备的测试。

在 Apple Silicon 上使用临时权重与合成数据实跑 MLX LoRA、QLoRA、DoRA、rsLoRA、全量训练及恢复、PEFT 转换、合并、F16 和 Q8_0 推理。独立 Unsloth 核心库覆盖 Clef 训练、断点、选项评分和导出，以及 EAGLE-3、DSpark 和 MTP 训练。CPU 小模型覆盖监督学习、全量、继续预训练、双进程 DDP 恢复、四种偏好或强化目标、分类、嵌入、Whisper、LLaVA、Qwen2-VL 视频问答、SD 1.5、SDXL、FLUX、SD3 和 Wan。另有浏览器测试从 Vue 表单提交训练并查看导出和历史。定向命令见[项目说明](../README.md#构建与验证)。

分类、嵌入、音频、图片和视频五类样例均重新加载导出结果，并用适配器与基座逐层比对合并权重。另验证了 REAP 裁剪、九种压缩格式、Q4NX 文件转换和通过本地模拟端点读取 S3 单文件及多分片。

使用 [SmolLM2-135M-Instruct 固定版本](https://huggingface.co/HuggingFaceTB/SmolLM2-135M-Instruct/tree/12fd25f77366fa6b3b4b768ec3050bf629380bac) 和 24 条临时算术对话，在离线环境中进行 MLX QLoRA 训练，从第 3 步和第 5 步的检查点恢复到第 36 步。原生适配器、合并权重和 PEFT 均能重新加载。在同一条样本上，原生与合并结果一致，使用原始基座的 PEFT 结果有差异。该样本属于训练集，不能用于判断泛化能力。

这些检查验证调度、梯度更新和文件链路。CUDA、真实多卡、大型模型、d1、AMD NPU 推理、真实 S3、W&B、vLLM 和 Hub 发布仍需在对应硬件或授权环境中验证。
