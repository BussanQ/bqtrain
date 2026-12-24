# 训练、记录与导出

入口位于 `frontend/src/training/Train.vue`、`Runs.vue` 和 `Export.vue`。三页使用同一 Studio Python 服务，训练进程、历史记录、导出队列和模型文件由服务端管理。已连接的 Studio 环境和可访问的数据路径是使用前提。

## 常用流程

1. 在「新建训练」选择模型标识、已下载的模型或本地目录。也可从模型库预填。按「读取推荐配置」检查模型，确认应用后更新参数。模型要求执行自定义代码时，先检查代码和版本指纹。使用来自第三方的模型和预设前请核对来源。
2. 在「训练数据」选择 Hugging Face、本地文件或 S3。可从数据集页带入本地副本、子集、训练分片和列映射。检查格式后确认样本，指定数据列对应的角色，必要时添加系统提示词和标签转换。使用「预览 Token」检查分词和参与损失计算的区域。
3. 在「训练参数」和「运行设置」配置训练目标、训练步数或轮数、批次、学习率、LoRA 目标模块、优化器、并行策略、日志和检查点。设备相关选项以当前服务报告的能力为准。提交前请核对右侧摘要和并行计划。恢复训练时，总步数包括已完成的步数。
4. 在「训练监控」查看阶段、损失、学习率、设备、训练进度和可用样图。停止时可决定是否保存。任务结束后在「训练记录」查看详情、比较两次运行、下载原始指标 CSV、复制参数或从可用检查点恢复。删除语言模型记录时可另选是否同时删除产物。
5. 在「导出模型」选择训练结果或手动填写路径。适配器、合并权重和多种 GGUF 量化可放入同一批次。完整基座、媒体 LoRA 与 GGUF 转 Q4NX 使用各自的流程。默认导出到本地，需要发布时显式开启 Hugging Face 选项并核对仓库和可见性。训练记录也可带入对话页进行基座对照，或带入图像、视频页面测试本地 LoRA。

### 模式和限制

- 语言、视觉语言、音频、嵌入和决策模型共用训练接口。`config.ts`、`resources.ts` 与 `validation.ts` 负责按任务组织请求和检查互斥项。训练目标包括 LoRA / QLoRA、全量微调、继续预训练、DPO、ORPO、KTO 和 GRPO。可用组合随设备和模型变化。当前 MLX 路径不提供偏好训练、GRPO 或嵌入训练。
- 图像与视频 LoRA 使用单独的模型系列、训练数据和启动接口。选择系列会填入推荐参数。素材目录支持导入、上传、查看和编辑说明。训练和部署可能使用不同基座，部署时根据服务报告的映射选择基座。
- 本机连接的服务列出 14 个扩散系列。当前 SDXL 训练器在 Apple Silicon 和 Intel XPU 上回退到 CPU FP32，预览也会较慢。其余 DiT 训练需受支持的 CUDA、ROCm 或 XPU 设备。系列出现在目录中并不保证本机能训练。
- 「训练预设」保存到当前桌面 WebView 的本地存储，也可导入或导出 JSON。序列化会排除专用凭据字段、远程代码授权和恢复路径。配置中仍可能包含本地目录和用户输入的文本，分享前请检查文件。Studio 的媒体参数预设单独管理，用户确认保存后才会写入服务。

## 接口依据与实现

目标为安装的 Unsloth.app 0.1.941-beta 和本机 Unsloth 2026.12.15。版本分别来自应用 `Contents/Info.plist` 和安装包元数据。下表的源码路径相对于本机 Python 包 `studio/backend/`。对照了静态声明、隔离服务的 OpenAPI 和实际返回值。媒体预设的 `baseChoice`、`__custom__` 与 `customBase` 约定还参考了同包前端 `frontend/dist/assets/train-base-selector-DSxyEg6J.js`。页面和交互由 Vue 3 独立实现。

| 范围 | 服务接口与依据 | BQTrain 行为 |
| --- | --- | --- |
| 硬件 | `/api/health?detect_hardware=true`、`/api/system/hardware`、`/api/train/hardware/visible`、`/api/train/parallel/capabilities` 和 `plan`。见 `main.py`、`routes/training.py`、`core/training/parallel_plan.py` | 硬件检测中可能临时返回 `chat_only=true`，等待检测结束再判定。按设备和可用并行模式显示 GPU 顺序、显存预算与精度设置。计划由服务计算。 |
| 模型与数据 | `/api/models/config/{model}`、`/api/hub/datasets/check-format`、`ai-assist-mapping`、`/api/train/token-preview`。见 `routes/models.py`、`hub/routes/datasets.py`、`utils/datasets/dataset_utils.py` | 列映射从数据列指向角色，系统提示词和标签转换分别用 `__system_prompt` 和 `__label_mapping`。模型配置和数据集接口按需传 `X-Unsloth-HF-Token`。 |
| 启动与监控 | `/api/train/start`、`start-requests`、`progress`、`status`、`stop`、`reset`。见 `models/training.py`、`routes/training.py`、`core/training/worker.py` | `session.ts` 按启动请求 ID 查询、确认或取消，按任务 ID 订阅 POST SSE 并轮询状态。停止、清理及进度订阅带上预期任务 ID，以免干扰新任务。 |
| 扩散训练 | `/api/train/diffusion/` 下的 `info`、`dataset`、`start`、`status`、`stop` 和 `runs`。见 `routes/training.py`、`core/training/diffusion_lora_trainer.py` 第 395–434 行、`core/training/diffusion_train_common.py` 第 900–924 行 | 按系列显示分辨率、缓存、层交换、采样和检查点。轮询任务进度。当前媒体停止接口只接收保存选项，客户端在停止前重新核对运行中的任务。 |
| 历史与参数 | `/api/train/runs`、`/api/train/diffusion/runs` 和 `/api/settings/generation-presets/training`。见 `routes/training_history.py`、`routes/settings.py` | `records.ts` 和 `metrics.ts` 合并两类记录，保持稀疏验证指标的实际步数。`Trend.vue` 支持缩放、平滑和对照，CSV 保留原始值。 |
| 导出 | `/api/models/checkpoints`、`/api/export/run`、`status`、`logs`、`cancel`、`cleanup`。见 `models/export.py` 和 `routes/export.py` | `exporting.ts` 检查格式、路径和发布选项。`exportSession.ts` 按操作 ID 跟踪批次，按游标增量读取日志。估算大小与 MoE 查询按需传 `X-HF-Token`。 |
| 单独导出 | `/api/export/load-checkpoint`、`export/base`、`export/diffusion-lora` 和 `convert/q4nx`。见 `routes/export.py` | 完整基座导出绑定已加载的检查点，在核对当前任务和路径后释放资源。媒体导出绑定本地 LoRA，Q4NX 使用所选 GGUF。 |

## 验证范围

- 在隔离实例上通过 Vue 页面发起一次真实的 MLX LoRA 训练。使用专用的微型 Llama 模型和 Alpaca JSONL，序列长度 512，批次与累积均为 1，LoRA 秩 4、缩放 8，目标为 `q_proj` 和 `v_proj`。3 步训练完成，服务记录 574 个 token，最终损失约 5.7929。这项检查验证流程，不代表模型质量。
- 验证了数据格式、分词预览、并行计划、两条记录的对照、训练曲线平滑和包含 3 条指标的 CSV。由历史记录进入导出页，原生 MLX LoRA 导出完成 1/1，产物包含 15,960 字节的 `adapters.safetensors`、配置和分词器。导出结束后服务报告空闲，已加载的检查点为空。
- 在隔离实例中上传一张临时生成的 72 × 72 PNG，修改并重新读取说明后清理试验素材。检查了浅色与深色布局。浏览器检查使用真实 API 和桌面弹窗替身。另用模拟的旧记录验证首屏之外任务的直达链接和页面切换后的图表恢复。
- 25 份不同模式和格式的请求通过该版本的 OpenAPI 模型校验。另用模拟双卡能力和拦截的提交接口检查 GPU 顺序、显存预算、按层切分、精度限制、推荐值应用和多格式导出请求。这部分没有在实卡上执行。
- 未实跑多卡、偏好与强化训练、扩散训练、恢复中断任务、S3、W&B、远端发布、第三方模型代码、QAT、REAP、GGUF 或 Q4NX 转换。设备能力、依赖和上游服务版本仍会影响实际可用性。

在项目根目录用支持 TypeScript 类型剥离的 Node.js 运行以下命令，可独立复查本模块的 Vue 模板、请求生成、设备限制、预设过滤、指标和导出计划。该测试不启动 Python 任务。

```sh
node --experimental-strip-types --test frontend/src/training/training.test.mts
```
