# 本机推理与客户端接入

## 选择模型和引擎

「模型库 → 推理引擎」和「运行环境 → 推理引擎」共用配置。先确定模型文件和架构，再决定默认或单次加载引擎。不支持的组合会提示原因。请使用可信的程序和模型目录。

| 引擎 | 适用场景 | 安装或选择 |
| --- | --- | --- |
| llama.cpp | GGUF 本地推理 | 用「路径与更新」安装独立引擎，或选择含 `llama-server` 的目录 |
| MLX | Apple Silicon 文本模型和 MLX LoRA | 选择已安装 mlx-lm 的 Python，或复用训练环境 |
| Transformers | 本地 Safetensors 文本模型和 PEFT 适配器 | 准备 torch、transformers、accelerate 和 peft |
| Splash | 兼容的 Apple Silicon 文本模型与草稿模型 | 参阅 [Splash 配置](splash.md) |

单次指定和单模型设置可覆盖默认选择。自动选择会根据模型格式和设备选择对应引擎。在「设置 → 推理与资源」查看实际驻留模型、进程、空闲时间与 API 模型 ID。模型文件、上下文、KV 缓存和并发都会影响内存占用。空闲卸载不会打断活跃请求。

## 独立 Python 推理

选择顺序为推理设置的解释器、`BQTRAIN_MLX_PYTHON`、工作区 `mlx/bin/python` 和训练解释器。推理进程仅加载本机文件，禁用远程代码并使用私有回环地址。适配器需要可读取的本地基座，移动目录后请确认配置中的基座路径。「训练记录」可以带入对话对比结果。

MLX 和 Transformers 计算进程随模型加载和卸载。它们不管理聊天历史、客户端授权或训练。文字形式的系统消息、采样参数和模板支持情况取决于所用模型。

## 连接 bqAgent 或其他 OpenAI 兼容客户端

1. 加载所需模型。在「设置 → 推理与资源」确认开启本机 API。端口选 0 会自动分配空闲端口，也可以指定 1024 到 65535 的可用端口。
2. 复制本次启动的地址和临时密钥，或到「设置 → API 密钥」创建独立密钥。独立密钥只展示一次，数据库保存摘要、前缀和授权范围。可限定有效期和模型。临时密钥在接口关闭后失效，独立密钥仍可撤销。
3. 将地址（含 `/v1`）配置到客户端。先查询模型清单，再使用返回的公开 ID。地址仅监听 `127.0.0.1`，拒绝带 Origin 的浏览器请求。不要向客户端提供桌面网关的内部路径。
4. 在「API 监控」查看模型、耗时、状态和词元统计。调用仅允许使用驻留模型，不会通过密钥加载任意路径、访问桌面文件或执行本机工具。

```sh
curl "$BQTRAIN_API_URL/models" -H "Authorization: Bearer $BQTRAIN_API_KEY"

curl "$BQTRAIN_API_URL/chat/completions" \
  -H "Authorization: Bearer $BQTRAIN_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"替换为返回的模型 ID","messages":[{"role":"user","content":"你好"}],"stream":false}'
```

## 成员、嵌入与 MCP

- 在「设置 → 账户与权限」创建推理成员，然后到「API 密钥」为成员创建密钥。成员授权和密钥授权同时生效，停用成员后其全部密钥不再接受新请求。删除成员会撤销所属的密钥。客户端只能使用已开放的推理接口。
- 在「推理与资源」可为已加载的模型设置别名。授权绑定原模型 ID，改名不改变客户端权限。
- 在「嵌入与语音」验证并加载本地 Sentence Transformers 模型或训练产物。已加载模型会出现在 `GET /v1/models` 中。向 `POST /v1/embeddings` 发送 `model` 和 `input`，可传一条文本或最多 32 条文本，支持 float 与 base64。卸载后停止接受该模型的 API 调用。
- 「网络与工具」可以为本次 API 会话打开 [Streamable HTTP MCP](https://modelcontextprotocol.io/specification/2025-03-26/basic/transports)。按需勾选 `list_models`、`generate_text` 和 `embed_text`。地址为当前端口下的 `/mcp`，使用相同的 Bearer 密钥。该入口不能调用桌面终端、读取文件或使用私人连接器。关闭 API 时同步关闭 MCP。

## 定向检查

- `make check-gguf` 联网安装独立引擎并验证微型 F16 和 Q8_0 权重，详见[本地 GGUF](native-gguf.md)。
- `make check-mlx` 在离线合成权重上验证两种 Python 推理引擎、训练、PEFT 和 MLX 适配器、合并与恢复。
- `go test -race ./internal/native -run '^Test(DesktopAPIKeys|RuntimeLease|EnginePreferenceRouting)$' -count=1` 检查模型授权、撤销、并发和请求断开。
