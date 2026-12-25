# 模型库、数据集与数据配方

三个页面分别由 `frontend/src/models/Models.vue`、`Data.vue` 和 `Recipes.vue` 实现。Vue 负责文件选择、参数、校验提示和任务状态。本机默认由 Go 扫描、下载和加载 GGUF，共用工作区内的启动偏好与置顶设置。训练数据格式检测、合成和配方历史继续由 Studio 服务提供。远端及完整 Studio 推理模式保留原有服务路径。见[原生 GGUF 对照与验证](native-gguf.md)。

## 操作路径

- 「模型库 → 推理引擎」与「运行环境 → 推理引擎」提供相同的引擎配置。属主可查看四项引擎、选择本机默认、管理路径和内存并发。模型详情的「加载设置」可单次指定或保存单模型例外。见[引擎选择顺序](native-inference.md#选择模型和引擎)。
- 在模型库添加权重文件或目录。选择文件会登记其父目录，权重留在原位。扫描目录支持递归开关、推荐位置、服务端浏览和未使用的伴随文件检查。
- 打开模型详情可选量化或 MLX 精度、Engram 表，检查更新或选择加载设置。加载前可以校验模板、估算内存、调整 KV 缓存、并发、草稿模型与 GPU 分配。自定义模型代码需单独扫描，确认后仅将对应版本的指纹传给本次加载。
- 在线目录支持 Hugging Face、配置的镜像和 ModelScope。本机属主通过 Go 下载两个来源的整仓、分片权重与索引、MLX 精度目录和 GGUF 量化及附件。[独立 mlx-lm](native-inference.md) 支持本地 MLX 文本权重，数据集检查与其他专用推理仍需 Studio。受限的 Hugging Face 仓库请先选择可信主端点，再保存令牌。在线目录不会把桌面网关凭据发送给外部站点。
- 在数据集上传 JSON、JSONL、CSV 或 Parquet 后，检查样本、子集、分割和建议映射。选择「用于训练」将当前副本、分割和映射传给训练页，选择「用作配方源」保留字段名，在线数据源需显式读取样例解析文件。
- 数据配方可从空白、JSON 文件或六个中文模板开始。点击节点编辑，从加号拖到目标列建立引用，或点击加号增加下游列。也可用列表、JSON 编辑、撤销、重做和自动排版。注释仅用于画布。首次运行可用「口算练习」或「分层抽样」检查本地流程，无需加载模型。
- 可用本地结构化文件、Hugging Face、分块文档或 GitHub 作为种子。采样、表达式、文本、结构化数据、代码、评分、代码校验、嵌入和图像列提供表单，复杂参数、工具集与扩展字段支持 JSON。模型配置可引用当前本地模型或外部端点。同一任务的本地模型配置需指向同一个已加载模型和量化版本。
- 预览临时保存在当前任务，可下载 JSONL。完整生成会写入工作区，支持合并批次、导出 Parquet、转到数据集页面和确认后发布到 Hugging Face。Studio 可将 Parquet 数据与元数据打包为 ZIP，保存时采用服务返回的文件名。
- 配方的结构和画布可导出为 JSON。旧集合文件的 `recipes` 和 `executions` 可批量导入，服务端跳过已有记录。外部模型建议使用 `api_key_env`，发布用的临时令牌不写入配方。第三方配方运行前请核对来源、路径、服务端点和 MCP 命令。

## 接口依据

以下路径相对于已安装 Python 包的 `studio/backend/`。实现参考本地路由、请求模型、服务逻辑、生成的 OpenAPI 与隔离实例响应。界面、模板内容和交互代码独立编写。

| 功能 | 主要接口 | 服务端依据 |
| --- | --- | --- |
| 本机和缓存权重 | `/api/hub/local`、`unsloth-models`、`cached-gguf`、`cached-models`、`hidden-models`、`scan-folders` | `hub/routes/inventory.py`、`hub/schemas/inventory.py`、`hub/services/models/local_inventory.py` |
| 版本与清理 | `/api/hub/gguf-variants`、`checkpoint-update`、`delete-impact`、`delete-cached`、`orphan-companions`、`local/delete` | `hub/routes/inventory.py`、`hub/services/models/cache_inventory.py` |
| 浏览与仓库源 | `/api/models/browse-folders`、`recommended-folders`、`/api/health`、`/api/hub/modelscope/api/`、`/api/hub/proxy/` | `routes/models.py`、`main.py`、`hub/modelscope/router.py`、`hub/endpoint_proxy.py` |
| 下载任务 | 模型用 `/api/hub`，数据集用 `/api/hub/datasets`，其下有 `download`、`active-downloads`、`download-status`、`download-progress`、`download/cancel` 等 | `hub/schemas/downloads.py`、`hub/services/models/downloads.py`、`hub/services/datasets/downloads.py` |
| 模型加载和偏好 | `/api/inference/validate`、`estimate-memory`、`load`、`load-progress`、`unload`、`/api/settings/openai-auto-switch/overrides`、`/api/models/remote-code-scan` | `routes/inference.py`、`routes/settings.py`、`routes/models.py`、`utils/openai_auto_switch_settings.py` |
| 引擎与内存 | `/api/engines`、`/api/llama/backend`、`/api/llama/update*`、`/api/settings/model-memory`、`vram-budget`、`multi-model` | 引擎与 llama 路由的 OpenAPI、`routes/settings.py` |
| 数据集 | `/api/hub/datasets/upload`、`local`、`cached`、`local-options`、`hub-options`、`check-format` | `hub/routes/datasets.py`、`hub/services/datasets/local_options.py`、`hub/services/datasets/formatting.py` |
| 配方与任务 | `/api/data-recipe/recipes`、`seed/*`、`mcp/tools`、`validate`、`jobs/*` | `routes/data_recipe/{library,seed,mcp,validate,jobs}.py`、`models/data_recipe.py`、`storage/data_recipes_db.py`、`core/data_recipe/jobs/{manager,worker}.py` |

列类型、采样、后处理、种子分区和运行参数还参考了环境中的 `data_designer/config/`、`data_designer_unstructured_seed/config.py` 与 `data_designer_github_repo_seed/config.py`。Studio 的原生能力受安装版本、账户权限、平台、设备和可选依赖影响。

## 关键约定

- 保留仓库的实体副本与不透明的加载标识。删除缓存先请求影响范围，显示目标和伴随副本并单独确认。移除扫描范围只取消登记。
- 本机所有模型任务合计最多并发传输四个文件，单个文件顺序写入。限速以 Mbps 计，任务共用带宽。请求中断、超时、408、429 与服务端 5xx 会退避重试。单个文件最多重试三次。取消会中断传输和等待，重试时优先续传。遇到不支持 Range 的服务会重新下载当前文件。
- 可在「设置 → 模型源与路径」为 Hugging Face 填写备用下载镜像。主端点连续两次出现可恢复的文件传输失败后，备用镜像仅接收固定提交的文件请求，不接收主端点的令牌。提交清单仍由主端点提供。切换主端点不会迁移已保存的令牌，旧版未绑定的令牌只会用于官方端点。ModelScope 使用独立公开接口。
- 临时文件按仓库、端点、提交、文件路径与摘要隔离。下载按原始清单校验，分片索引与摘要不符会停止发布。已经存在且内容冲突的快照文件会保留。全部校验完成后再链接文件并原子切换 `refs/main`。
- 下载以仓库、变体和任务代数区分。限定文件范围的任务使用服务规定的 `@scope`，MLX 子集走专用进度接口。离开目录后服务仍可继续下载，返回时接续当前账户的活跃任务。
- 保存已有配方带上 `baseUpdatedAt`。服务返回冲突或删除时保留当前编辑，允许保存为副本。界面通过状态快照和 SSE 观察任务，按确切任务 ID 关联记录。历史保存运行摘要与列统计，避免把所有生成样本和日志重复写入记录。
- Studio 的任务管理器只保留一个当前任务。先下载需要保留的预览再启动下一次任务。完整任务的历史下载和发布使用保存的产物位置，签名下载链接即时申请。

## 验证范围

目录模块单测可单独运行。

```sh
node --experimental-strip-types --test frontend/src/models/*.test.mjs
```

### 模块单测和模拟响应

- 14 个纯函数用例通过，覆盖副本隔离、仓库 ID、下载范围、版本选择、启动参数转换、GPU 校验、字段转交、模板、图引用、导入与敏感字段检查。
- 用本地模拟仓库响应验证分页、量化选择、进度与带任务代数的取消请求。这一步未下载真实模型。

### 真实隔离服务与浏览器联调

- 在隔离 Studio 与 Chromium 中检查模型列表、加载设置、引擎状态。用合成 JSONL 验证上传、表格与单条样本、训练页跳转和副本移除。
- 在隔离服务中校验六个模板，其中摘要模板使用合成 TXT 上传与切片。口算模板的七行预览逐行核对了算式和答案，检查了运行日志、历史、统计与签名 JSONL 文件。
- 完整生成 25 行，验证第二页、签名导出包中的 Parquet 文件及数据集页读取。另以合成的两行本地数据验证配方种子交接、注释拖动、变量引用、JSON 导出内容和真实预览结果。测试创建的配方、文件和输出目录均已清理。

- 在原生 macOS 界面载入本地合成的 F16 GGUF，验证对话、限制输出长度、重新生成、分支保留和进程监控。同时核实默认工作区会发现系统缓存、LM Studio 和 oMLX 等目录的共享权重。删除前应确认绝对路径。
- `make check-gguf` 在临时目录调用独立安装器，校验独立 llama.cpp，转换随机生成的四层 Llama 模型，再通过 Go 网关进行流式推理、卸载和停止服务。本次 F16 和 Q8_0 各收到 11 个数据帧和最终结束标记。帧数随引擎版本和采样可能改变。

### 未实测和环境限制

测试使用临时生成的语言模型，未下载真实仓库的模型权重，也未切换已有共享引擎、加载大型图像模型、删除已有模型、改写共享偏好、连接第三方 MCP、调用收费模型或发布数据。实时仓库的网络、授权、镜像兼容性和具体硬件的性能仍取决于使用环境。画布从已知字段和常见 Jinja 引用推断连线，动态模板与插件语义以服务校验为准。高级插件字段可通过 JSON 编辑。模板为中文新示例，不包含原应用的教学素材。
