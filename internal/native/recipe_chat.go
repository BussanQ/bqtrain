package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"bqtrain/internal/recipe"
)

// Datasets can store an image as a binary Arrow/Parquet field, a
// Hugging Face image struct or an inline data URI. Never fetch locations
// supplied by a dataset, including the path in an HF image struct.
func recipeImageData(v any) string {
	if image, ok := v.(M); ok {
		if image["type"] == "image" {
			v = image["data"]
		} else {
			v = image["bytes"]
		}
	}
	switch value := v.(type) {
	case []byte:
		if base64.StdEncoding.EncodedLen(len(value)) <= 32<<20 {
			return base64.StdEncoding.EncodeToString(value)
		}
	case string:
		if !strings.HasPrefix(value, "data:") || strings.HasPrefix(value, "data:image/") {
			return value
		}
	}
	return ""
}

func recipeImages(call recipe.Call) ([]any, error) {
	refs := []any{}
	size := 0
	for _, raw := range list(call.Column.Config["multi_modal_context"]) {
		key := str(obj(raw), "column_name")
		data := recipeImageData(call.Row[key])
		if len(refs) >= 16 || len(data) == 0 || size+len(data) > 32<<20 {
			return nil, fmt.Errorf("参考列 %s 需要内嵌图像，最多 16 张、合计 32 MiB", key)
		}
		f, err := mediaReference(data, "image", key)
		if err != nil {
			return nil, err
		}
		const prefix = "data:image/png;base64,"
		size += len(prefix) + base64.StdEncoding.EncodedLen(len(f.data))
		if size > 32<<20 {
			return nil, errors.New("参考图像解码后合计超过 32 MiB")
		}
		refs = append(refs, prefix+base64.StdEncoding.EncodeToString(f.data))
	}
	return refs, nil
}

func recipeMessages(call recipe.Call) ([]any, error) {
	var messages []any
	system := call.System
	c := call.Column
	switch c.Kind {
	case "llm-code":
		system += "\n直接返回 " + str(c.Config, "code_lang") + " 代码，不要添加 Markdown 围栏或解释。"
	case "llm-structured":
		system += "\n只返回符合下列 JSON Schema 的数据。\n" + encode(c.Config["output_format"])
	case "llm-judge":
		system += "\n请依照下面的评分标准进行评估，每项只选一个列出的分数并简要说明依据，按要求返回 JSON。\n" + encode(c.Config["scores"])
	}
	if strings.TrimSpace(system) != "" {
		messages = append(messages, M{"role": "system", "content": strings.TrimSpace(system)})
	}
	user := M{"role": "user", "content": call.Prompt}
	images, err := recipeImages(call)
	if err != nil {
		return nil, err
	}
	if len(images) > 0 {
		parts := []any{M{"type": "text", "text": call.Prompt}}
		for _, data := range images {
			parts = append(parts, M{"type": "image_url", "image_url": M{"url": data}})
		}
		user["content"] = parts
	}
	return append(messages, user), nil
}

func judgeSchema(cfg M) M {
	fields := M{}
	for _, raw := range list(cfg["scores"]) {
		score := obj(raw)
		options := slices.Sorted(maps.Keys(obj(score["options"])))
		fields[str(score, "name")] = M{"type": "object", "description": str(score, "description"), "additionalProperties": false, "required": []string{"score", "reasoning"}, "properties": M{
			"score": M{"type": "string", "enum": options}, "reasoning": M{"type": "string"},
		}}
	}
	return M{"type": "object", "properties": fields, "required": slices.Sorted(maps.Keys(fields)), "additionalProperties": false}
}

func recipeChatBody(c *recipe.Column, mdl *recipeModel, messages []any, set *recipeToolset) M {
	req := M{"messages": messages, "stream": false}
	for _, key := range []string{"max_tokens", "max_completion_tokens", "temperature", "top_p", "top_k", "seed", "presence_penalty", "frequency_penalty", "repetition_penalty", "stop", "reasoning_effort", "enable_thinking"} {
		if v := mdl.params[key]; v != nil {
			req[key] = v
		}
	}
	if set != nil {
		req["tools"] = set.functions
	}
	if c.Kind == "llm-structured" || c.Kind == "llm-judge" {
		shape := obj(c.Config["output_format"])
		if c.Kind == "llm-judge" {
			shape = judgeSchema(c.Config)
		}
		req["response_format"] = M{"type": "json_schema", "json_schema": M{"name": "generated_output", "strict": true, "schema": shape}}
	}
	return req
}

func stripRecipeFence(raw string) string {
	text := strings.TrimSpace(raw)
	const fence = "\x60\x60\x60"
	if strings.HasPrefix(text, fence) {
		if _, body, ok := strings.Cut(text, "\n"); ok {
			if content, _, ok := strings.Cut(body, fence); ok {
				return strings.TrimSpace(content)
			}
		}
	}
	return text
}

func recipeAnswer(c *recipe.Column, message M) (any, error) {
	text := str(message, "content")
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("模型未返回文本")
	}
	switch c.Kind {
	case "llm-code":
		return stripRecipeFence(text), nil
	case "llm-structured", "llm-judge":
		var v any
		if json.Unmarshal([]byte(stripRecipeFence(text)), &v) != nil {
			return nil, errors.New("模型返回的 JSON 格式无效")
		}
		if c.Kind == "llm-structured" {
			if c.Schema.Validate(v) != nil {
				return nil, errors.New("模型输出不符合 JSON Schema")
			}
			return v, nil
		}
		scores := obj(v)
		if len(scores) != len(list(c.Config["scores"])) {
			return nil, errors.New("模型没有逐项返回评分")
		}
		for _, item := range list(c.Config["scores"]) {
			rule := obj(item)
			key := str(rule, "name")
			score := obj(scores[key])
			if _, ok := obj(rule["options"])[fmt.Sprint(score["score"])]; !ok || str(score, "reasoning") == "" {
				return nil, fmt.Errorf("请为 %s 给出合法评分和说明", key)
			}
		}
		return scores, nil
	}
	return text, nil
}

func (rt *recipeRuntime) chat(ctx context.Context, mdl *recipeModel, call recipe.Call) (any, M, error) {
	c := call.Column
	initial, err := recipeMessages(call)
	if err != nil {
		return nil, nil, err
	}
	set := rt.tools[str(c.Tools, "tool_alias")]
	messages := slices.Clone(initial)
	restarts := num(rt.job.settings, "max_conversation_restarts")
	corrections := num(rt.job.settings, "max_conversation_correction_steps")
	// Never repeat an issued tool call when correcting a malformed answer.
	rounds, adjusted, restarted := 0, 0, 0
	for {
		if len(encode(messages)) > 40<<20 {
			return nil, nil, errors.New("生成上下文超过 40 MiB")
		}
		reply, e := rt.request(ctx, mdl, "/chat/completions", recipeChatBody(c, mdl, messages, set))
		if e != nil {
			return nil, nil, e
		}
		choices := list(reply["choices"])
		if len(choices) == 0 {
			return nil, nil, badReply
		}
		msg := obj(obj(choices[0])["message"])
		assistant := M{"role": "assistant", "content": msg["content"]}
		if calls := list(msg["tool_calls"]); len(calls) > 0 {
			if set == nil || rounds >= set.maxTurns || len(calls) > 8 {
				return nil, nil, errors.New("工具调用未授权或超过轮次限制")
			}
			rounds++
			assistant["tool_calls"] = calls
			messages = append(messages, assistant)
			for _, raw := range calls {
				result, e := rt.invokeTool(ctx, set, obj(raw))
				if e != nil {
					return nil, nil, e
				}
				messages = append(messages, result)
			}
			continue
		}
		messages = append(messages, assistant)
		value, e := recipeAnswer(c, msg)
		if e != nil {
			if adjusted < corrections {
				adjusted++
				messages = append(messages, M{"role": "user", "content": e.Error() + "，请按照原始要求修正结果。"})
				continue
			}
			if restarted < restarts && rounds == 0 {
				restarted++
				messages = slices.Clone(initial)
				continue
			}
			return nil, nil, e
		}
		var extra M
		if c.Config["extract_reasoning_content"] == true {
			extra = M{c.Name + "__reasoning_content": str(msg, "reasoning_content")}
		}
		trace := str(c.Config, "with_trace")
		if trace == "all_messages" || trace == "last_message" {
			if extra == nil {
				extra = M{}
			}
			if trace == "last_message" {
				messages = []any{assistant}
			}
			extra[c.Name+"__trace"] = messages
		}
		return value, extra, nil
	}
}
