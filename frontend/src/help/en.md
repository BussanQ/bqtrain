# From a model to your first training run

## Prepare the runtime

Choose a local engine in Model hub → Inference engines. You can chat with GGUF models using llama.cpp. For training, exports or media generation, open Runtime to select an existing Python installation or create an isolated environment with uv. Check available disk space and the compute backend first. Changing the interpreter leaves weights and datasets in place.

## Start a chat

Select downloaded weights or choose a repository and quantization in the online catalog. Review the context length and memory estimate before loading. You can also add an external connection in Settings → Model providers. Review which text, documents and tool results you are comfortable sending to a provider.

Temporary chats stay in the current window. Choose Save to history before leaving to keep a chat. Project attachments must be shared first and then selected in another chat. Review permissions and scope before using the browser, terminal, computer controls or connectors.

## Prepare training data

Preview samples and column mappings in Datasets. To use chat history, open Settings → Import and export and select Use chats as training data. Choose a project and date range, preview complete exchanges and check for sensitive information. You can export JSONL, open a recipe or load the data into Training.

## Train and resume

In Training, choose the base model and method, data, training parameters and runtime settings. Review token previews, device assignments, batch size and context length. Go schedules the compute processes when you submit the run. Stopping the service interrupts work. To resume later, stop and save the run, then wait for the checkpoint to finish writing.

Use training history to inspect charts, compare runs, resume a checkpoint or export a model. Clipping affects chart display only. Export formats depend on your model and training method. Check publication rights and repository visibility before uploading.

## Access and keys

On desktop, enable web access in Settings → Accounts and permissions. For the standalone service, run `bqtraind -listen 127.0.0.1:8110` and create your login with the one-time setup code printed in the terminal. Configure HTTPS for remote access. Run `bqtraind --version` to view the version.

Create a separate key for each client in Settings → API keys. Limit access to the models and tools it needs. Preview links and workspace sign-ins grant different permissions. Revoke links when you no longer need them.

## Troubleshooting

Start in Settings → Diagnostics and logs. Check model names, paths and sensitive information before sharing logs. To repair an installation, create a new isolated environment in Runtime and switch interpreters. Before updating, save active work and keep a backup of your workspace.
