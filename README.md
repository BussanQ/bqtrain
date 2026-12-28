# BQTrain

BQTrain 提供 Wails 桌面应用和独立 Go 服务 `bqtraind`。两者使用同一套 Vue 3 界面和 Go 后端。Go 负责工作区、账号、任务调度、训练生命周期、模型管理、对话和 API。应用不启动、不连接 Unsloth Studio，也不要求安装其代码或服务。训练时可直接调用 [Unsloth](https://github.com/unslothai/unsloth) 核心库。

界面支持简体中文和 English，可在登录页或设置中切换。「跟随系统」也只会选用这两种语言。输入数据、用户自定义文本和模型输出保留原文。逐项验收记录见[功能对照](docs/studio-parity.md)。

## 快速开始

### 桌面应用

在 Apple Silicon Mac 上打开 [BQTrain.app](build/bin/BQTrain.app)，或解压 `build/bin/BQTrain-macOS-arm64.zip`。本机构建使用临时签名，未经 Apple 公证。应用声明最低 macOS 13，各推理引擎和计算库可能需要更高版本。

Windows x64 解压后运行 `BQTrain/BQTrain.exe`。Linux x64 解压后运行 `./BQTrain/BQTrain`，需要 GTK 3 和 WebKitGTK 4.1。无图形桌面的服务器可使用下方的独立服务。

1. 启动后即可使用项目、资源库、模型下载、数据集、数据配方、训练记录、知识库和计划任务。新工作区默认位于 `~/.bqtrain`。
2. **本地推理**。在「运行环境 → 推理引擎」安装独立 llama.cpp，或选择已有的 `llama-server` 目录。在「模型库」添加 GGUF 权重，加载后进入「对话」。MLX、Transformers 和 Splash 的配置见[本机推理](docs/native-inference.md)。
3. **开始训练**。在「运行环境」选择可信的 Python 解释器，或用 uv 安装独立训练依赖。保存后可用「检查训练库」查看版本。在「数据集」导入 JSONL 等样本，选择「用于训练」，选择模型、目标和训练参数，先预览词元再提交。详见[训练、恢复和导出](docs/training.md)。
4. **外部模型**。在「设置 → 模型提供商」添加兼容服务并选择模型。消息、附件和已授权的上下文会发送到该服务。全局对话指令和记忆默认只用于本机模型。
5. **客户端接入**。在「设置 → 推理与资源」显式开启回环 API。在「账户与权限」管理推理成员，在「API 密钥」限制有效期和可用模型。接口支持对话、嵌入向量和可选的本机 MCP 工具，详见[客户端接入](docs/native-inference.md)。
6. **桌面操作**。按 ⌘K 搜索，⌘B 切换导航栏，⌘N 新建对话，⌘, 打开设置。macOS 上关闭窗口会保留后台任务，菜单栏显示训练进度。按 ⌘Q 完整退出。

### 独立服务

解压对应平台的 `bqtraind` 压缩包，或在源码目录执行 `make server`，运行生成的程序。服务内嵌网页资源，启动后无需 Wails、Node.js 或外部静态文件服务器。

```sh
./build/bin/bqtraind -home "$HOME/.bqtrain-web" -listen 127.0.0.1:8110
```

从服务包启动时，在解压后的 `bqtraind` 目录运行 `./bqtraind`，Windows PowerShell 使用 `.\bqtraind.exe`。打开终端显示的地址。首次启动打印属主登录名和有效期为 20 分钟的一次性设置码。设置密码后保管好凭据。使用 `-listen 127.0.0.1:0` 可自动分配端口。完整参数见 `bqtraind -help`。需要远程访问时先阅读[工作台与账号](docs/workspace.md#网页工作台与账号)。网页工作台与客户端推理 API 分别配置。

桌面和服务可以轮流打开同一工作区。要同时运行，给两个进程选择不同的绝对目录。网页端选择的训练路径位于服务主机，客户端文件请通过上传导入。

## 组成和边界

| 模块 | 责任 |
| --- | --- |
| [桌面与工作区](docs/workspace.md) | Wails 窗口、文件选择、项目、资源库、设置、SQLite 持久化和定时任务 |
| [本机网关](internal/gateway/gateway.go) | 按会话隔离的回环接口、流式响应和文件传输。未实现的路由直接报错 |
| [训练调度](internal/native/training.go) | Go 接收和校验请求，管理进程、互斥、进度、取消、检查点、历史和导出 |
| [数值计算](internal/native/worker/) | 单任务 Python 子进程调用 [Unsloth](https://github.com/unslothai/unsloth)、PyTorch、TRL、MLX 或 Diffusers。无训练 HTTP 服务 |
| [运行组件](internal/hostenv/) | 管理 uv 隔离环境、引擎安装、解释器选择和本机配置 |
| [对话与多媒体](docs/chat.md) | 对话、角色、助手、提示词、翻译、深度研究、音频、图片和视频工作区 |
| [工具与授权](docs/native-tools.md) | 搜索、MCP、知识库、技能和对话沙盒 |
| [模型、数据与配方](docs/catalog.md) | 本机扫描、Hub、数据预览、格式检测与合成 |

Python 和模型权重不随应用打包。Apple Silicon 默认使用 MLX 微调文本模型，也可以显式选择 PyTorch CPU。NVIDIA CUDA 文本和视觉训练直接调用 Unsloth。Go 负责设备分配、资源预检、单机并行布局、创建和回收工作进程、检查点与恢复。可用训练目标随设备、模型和库版本变化。训练库按需加载，也可在设置中显式启用启动预热。

## 工作区与迁移

- 启动前可设置 `BQTRAIN_HOME` 为独立绝对目录。新数据库为 `workspace/bqtrain.db`，模型产物在 `workspace/outputs` 和 `workspace/exports`。不要将数据目录指向其他产品的工作区。
- 升级已有 BQTrain 工作区会沿用已有数据库、文件和凭据格式。受保护的旧目录若缺少原有 `local.key`，应用会停止打开该工作区。请恢复完整备份，或选用新目录。不会自动导入其他应用的账号或模型。
- 解释器按界面保存的路径、`BQTRAIN_PYTHON`、本机安装器最后一次成功的环境依次选择。安装器需要 uv、网络和足够的磁盘空间。指定的路径、下载镜像、模型和工具命令均须可信。
- 备份前请完全退出应用。数据目录包含私人对话、模型路径、凭据和密钥。已关联的外部项目、共享缓存和模型可能仍在原位置。

## 构建与验证

开发环境使用 macOS arm64、Go 1.26、Node.js 24、npm、Xcode 命令行工具、Wails v2.17.4。Makefile 使用前端锁文件，并将 Wails 安装到项目的 `.tools/`。

```sh
make dev
make build
make verify
make package
```

`make package` 构建并检查桌面应用与独立服务，分别输出桌面 ZIP、服务 ZIP、源码 ZIP 和相应 SHA-256 校验文件。`make package-server` 可单独构建服务包。Linux 桌面构建需要 GTK 3 与 WebKitGTK 4.1 开发文件。仅制作源码包可运行 `make source`，需要 Python 3 标准库。更新依赖后，先构建，再执行 `make notices` 并重新打包。

按模块选择下列命令。离线模型检查使用临时随机权重和合成数据，不用于衡量模型质量。

| 命令 | 验证内容 |
| --- | --- |
| `make check-independence` | 静态检查 Go 依赖、前端依赖、Python 工作进程导入与启动命令，无需模型或加速设备 |
| `node --test frontend/tests/locales.mjs` | 检查两个语言选项、英文词条覆盖、诊断参数和用户输入保留 |
| `make check-shell` | 配置、启动、属主权限、网关和任务表单 |
| `make check-training` | Go 调度竞态、停止与恢复、导出和前端训练参数 |
| `make check-engine` | 在临时目录联网安装训练环境，确认核心库可用且找不到 Studio 模块 |
| `make check-mlx` | MLX 与 Transformers 推理、训练、适配器、权重合并、GGUF 和恢复 |
| `make check-unsloth` | Clef 训练、恢复、评分、导出，EAGLE-3、DSpark 和 MTP 草稿训练，REAP 专家裁剪 |
| `make check-compression` | 批量合并、量化并重新加载九种压缩格式，依赖见[合并后压缩](docs/training.md#合并后压缩) |
| `make check-torch` | PyTorch 与 TRL 文本目标、分类、嵌入、语音、视觉和扩散模型 |
| `make check-service-training` | 在独立服务的临时工作区上传样本、启动训练、重载页面、停止保存、恢复和导出。使用 POSIX 环境的 Python 标准库模拟计算进程，无需模型和 GPU |
| `make check-training-ui` | 在浏览器验证语言、决策与图片训练，含历史、草稿、评分、导出与恢复 |
| `make check-gguf` | 临时安装独立 llama.cpp，实测 F16 和 Q8_0 流式推理 |

模型测试需要用 `BQTRAIN_PYTHON` 指定对应环境。浏览器检查还需要 `BQ_NATIVE_PLAYWRIGHT` 指向 Playwright 模块，可用 `BQ_NATIVE_CHROMIUM` 指定 Chromium。检查实际硬件和未覆盖项见[训练文档](docs/training.md)。

工作台账号和权限由当前 Go 服务管理。远程访问、临时链接、工具执行和模型发布均需明确开启。临时链接依赖另行安装的 `cloudflared`。本项目与 Unsloth 官方没有隶属关系。外部计算库、引擎和模型分别受其许可条款约束。
