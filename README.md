# BQTrain

基于 Go、Wails、Vue 3 和 TypeScript 的中文模型推理与训练桌面应用。参考 macOS 上 Unsloth Studio 0.1.941-beta 和 0.1.942-beta 的工作流实现，命名和数据目录独立。本地 GGUF 的模型库、下载、推理、对话和监控由 Go 与独立 llama-server 提供。本机属主可直接使用 Go 实现的项目、多媒体、资源库、数据集和数据配方，也可以管理模型提供商、使用外部模型对话、管理 MCP、检索本机知识库和运行授权任务。使用训练、导出及其他 Studio 功能时，请手动启动 Python Studio。使用主要工作流无需启动 Unsloth.app。

## 开始使用

在 Apple Silicon Mac 上打开 [BQTrain.app](build/bin/BQTrain.app)。也可以解压发布包 `build/bin/BQTrain-macOS-arm64.zip`，将应用拖到「应用程序」。当前产物为本机构建，使用临时签名，没有 Apple 开发者公证。应用声明最低 macOS 13，Python 包和各个引擎可能需要更新的系统。

1. 本机模式打开应用即启动 Go 网关和任务调度，已启用的计划会继续运行。首次打开会建立独立数据目录并检测 Studio Python 解释器。状态栏左下角显示服务状态，点击可以查看启动日志、选择解释器、设置缓存与端口，或连接远程 Studio。
2. 使用项目、多媒体、资源库、数据集、数据配方、本地 GGUF、外部模型普通对话或模型下载均可跳过 Studio 安装。需要训练、合并、导出或专用引擎时，如果本机尚无 Studio 环境，在「运行环境」选择安装运行时。安装器需要 `uv`、网络连接和数 GB 可用空间，使用 Python 3.13 和 `unsloth[studio]==2026.12.15`。安装成功后，可在运行环境或依赖 Studio 的页面点击「启动 Studio」。安装包不包含 Python 环境、模型权重或 CUDA 驱动。
3. 打开「模型库」添加本地权重或从模型源下载，查看加载参数后载入，转到「对话」选择模型。GGUF 需要可运行的 `llama-server`。「运行环境 → 推理引擎」和「模型库 → 推理引擎」共用配置，可安装独立 llama.cpp、指定现有目录、检查更新、切换 CPU 后端，或管理 MLX、Splash、Studio 及本机默认引擎。Apple Silicon 可在「设置 → 推理与资源」指定独立 MLX Python，查看驻留进程、设置空闲卸载或为 bqAgent 开启本机 API。M3 及更新机型还可选用[独立 Splash 文本推理](docs/splash.md)。详见[本机推理与客户端接入](docs/native-inference.md)。
4. 在「设置 → 模型提供商」或对话选模窗口的「连接服务」中添加 OpenAI、DeepSeek、通义千问、Ollama 或自定义 OpenAI 兼容服务。读取模型后勾选，或手动填写模型 ID，保存后选择「对话」。详见[连接与隐私](docs/chat.md#本机外部连接)。
5. 在「项目」创建文件或关联工作目录，按需开启 Git 和知识检索。「多媒体」可导入本地素材、生成或转写内容。打开「资源库」整理收藏、归档或复制文件到项目。Git 操作需要 `git`，视频处理需要 `ffmpeg` 和 `ffprobe`，生成与转写所需的独立引擎、模型或兼容服务见[多媒体说明](docs/chat.md)。
6. 打开「数据集」导入 JSONL、JSON、CSV 或 Parquet，检查预览和列映射。选择「用作配方源」或在「数据配方」试用无需语言模型的口算与抽样模板。完整生成后可回到数据集查看产物。「用于训练」会转到训练页，训练、合并与导出需要单独启动 Studio。
7. 按 ⌘K 搜索页面、设置或历史对话。⌘B 切换导航栏，⌘N 新建对话，⌘, 打开设置。在 Mac 上关闭主窗口会保留后台服务，可从菜单栏查看训练进度或回到工作台，按 ⌘Q 完全退出。窗口右上角的外链按钮会在独立窗口打开当前服务随包提供的 Studio 界面，便于使用额外选项、专用编辑器或插件。

## 功能与操作说明

| 工作区 | 说明 |
| --- | --- |
| 对话、多媒体、助手、角色、提示词 | [模型选择、双栏比较、分支、角色续聊、检索和媒体](docs/chat.md) |
| MCP、联网搜索、知识库和无人值守工具 | [本机工具、审批和定向复验](docs/native-tools.md) |
| 模型库、数据集、数据配方 | [权重、引擎、样本与配方任务](docs/catalog.md) |
| 训练、训练记录、导出 | [设备、训练目标、断点恢复和导出队列](docs/training.md) |
| 项目、资源库、知识库、翻译、任务和监控 | [工作区与运行环境](docs/workspace.md) |
| 调研依据、页面清单与差异 | [本机样本、接口依据和已验证范围](docs/investigation.md) |

## 架构与数据

- `main.go`、`app.go` 和 `files.go` 管理桌面窗口、菜单、URL、生命周期与原生文件对话框。通过 `bqtrain://train`、`bqtrain://models` 或 `bqtrain://settings?tab=diagnostics` 可直接打开相应页面。
- `local.go` 与 `internal/native` 处理本地 GGUF、MLX、外部模型对话、提供商、定时任务和独立服务管理。Go 使用桌面工作区的聊天库、模型源设置与令牌。支持工具的 GGUF 和外部兼容模型可以使用 Go 管理的连接器、搜索与文档检索。代码工具和 Studio 专属授权继续使用手动启动的 Studio。使用 Xet 或需要 Studio 专用模型处理时，在「运行环境 → 模型缓存、嵌入后端与 Studio 兼容模式」启用「Studio 运行时使用其推理与模型库」，应用重启后手动启动 Studio。远程模式直接连接原 Studio。详见[本地 GGUF 契约与验证](docs/native-gguf.md)。
- `internal/native` 管理项目、媒体、资源和数据文件，`internal/recipe` 编译和执行配方。即使 Studio 已运行或开启推理兼容模式，这五个页面的本机属主请求也由 Go 处理。受保护的工作区仍需验证身份。连接远程服务或登录为其他成员时，沿用服务端的权限与数据范围。
- `internal/studio` 发现解释器，启动和停止 Python 服务，维护会话与凭据，处理本地目录授权。默认绑定 `127.0.0.1` 的动态端口。远程连接要求使用 HTTPS，回环地址可使用 HTTP。
- `internal/gateway` 提供按会话隔离的回环传输，转发 API、流式事件、分段媒体和文件。本机客户端可使用[独立回环 API](docs/native-inference.md)。如需 Studio 专属 API，请先启动 Studio，使用「设置 → API 密钥」显示的 OpenAI 兼容地址和自行创建的密钥。桌面应用管理的子进程使用独立临时密钥。需要固定地址时，在运行环境中配置端口。
- `frontend/src` 是独立的 Vue 工作区。macOS 额外提供隔离的 WebKit 窗口，加载所选 Python 服务提供的网页客户端。该窗口没有 Wails 桌面绑定。远程网页需要另行登录。
- 默认数据目录为 `~/.bqtrain`。配置在 `config.json`，本机自动登录密码保存在权限为 `0600` 的 `local.key`。该文件是明文凭据。数据库、文件与训练产物通常位于 `studio/`，单独安装的 Python 环境位于 `envs/`。不要分享整个目录。备份或迁移前请完整退出应用。
- BQTrain 不会自动导入原应用的账号、密钥或聊天记录。即使新下载写入独立缓存，Studio 也会发现其他 Hub 缓存、LM Studio 和 oMLX 等位置的本地权重。模型库中看到的这些文件仍在原处。删除权重和清理缓存前请确认路径。共享解释器、引擎及关联目录时也需注意影响范围。使用远程服务或外部模型时，指令、附件及相关上下文会交给所选服务处理。
- 可在启动进程前用 `BQTRAIN_HOME` 指定独立的绝对目录。自动发现时优先查找 `BQTRAIN_PYTHON` 指定的解释器，界面明确保存的解释器优先于自动发现。不要将数据目录指向原 Studio 工作区。

## 从源码构建

此版本在 macOS arm64 上使用 Go 1.26、Node.js 24、npm、Xcode 命令行工具和 Wails v2.17.4 构建。Makefile 会将指定版本的 Wails CLI 安装到项目的 `.tools/`，并按前端锁文件安装依赖。

```sh
make dev
```

开发模式会启动 Vite 和 Wails，浏览器单独打开 Vite 地址无法调用桌面接口。构建应用使用 `make build`，生成应用、安装 ZIP、源码 ZIP 和 SHA-256 校验文件使用 `make package`。仅打包源码可运行 `make source`，打包脚本使用 Python 3 标准库。源码包不含依赖目录、运行数据和本机调查证据。升级依赖后请先构建一次，运行 `make notices` 从实际模块收集许可声明，再重新打包。打包完成后可在项目根目录运行以下命令。

```sh
open build/bin/BQTrain.app
```

### 按模块验证

只执行与本次改动相关的命令。生成合成测试模型需要 Python、相应的模型库和转换脚本。已有微型 GGUF 时可直接执行原生推理测试，无需 Python。独立 GGUF 引擎检查会联网下载预编译组件。

| 命令 | 验证内容 |
| --- | --- |
| `npm run check --prefix frontend` | Vue 与 TypeScript 静态检查 |
| `go test -race . -run '^TestNative(OwnedWorkspace\|RecipePipeline)$' -count=1` | 在临时工作区验证本机路由、配方生成和重开。五个页面的浏览器验证见[数据模块](docs/catalog.md#本机-go-验证) |
| `make check-shell` | 配置、启动导航、菜单栏进度、退出检查、会话、流式网关、计划表达式与结果通知 |
| `make check-engine` | 真正启动、登录、创建项目、目录授权、凭据变更与重启 |
| `make check-gguf` | 在 Apple Silicon 上下载和校验独立 llama.cpp，用本机转换脚本生成微型 F16 并量化为 Q8_0，实际加载、流式推理、卸载与退出 |
| `make check-mlx` | Apple Silicon 上生成随机微型模型、流式推理、三步 LoRA 微调、导出及张量验证 |

合成模型用于检查接口和计算链路，不用于评估推理质量或训练收敛性。其余模块的单独测试命令见对应文档。

## 兼容性

当前交付针对 Apple Silicon。Windows、Linux、NVIDIA 多卡、其他 Python 版本组合、需授权的外部服务与大型媒体模型未做逐项实机验证。原应用的签名、自动升级渠道及原生系统集成未逐项复现。独立窗口使用服务端现有网页，适用范围取决于连接的 Studio 版本。Python 包和各个推理引擎保留各自许可证与使用条件。本项目与 Unsloth 官方没有隶属关系。
