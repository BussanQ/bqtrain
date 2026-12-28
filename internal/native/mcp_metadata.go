package native

import (
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
)

func connectorDefinition(t M) M {
	d := M{"name": str(t, "name"), "description": str(t, "description"), "inputSchema": t["inputSchema"]}
	an := M{}
	for _, key := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
		if v, ok := obj(t["annotations"])[key].(bool); ok {
			an[key] = v
		}
	}
	if len(an) > 0 {
		d["annotations"] = an
	}
	if an["destructiveHint"] == true {
		d["confirm_required"] = true
	}
	meta := obj(t["_meta"])
	ui := obj(meta["ui"])
	uri := str(ui, "resourceUri")
	if uri == "" {
		uri = str(meta, "ui/resourceUri")
	}
	if u, e := url.Parse(uri); e == nil && u.Scheme == "ui" && u.Opaque == "" && u.User == nil &&
		(u.Host != "" || u.Path != "") &&
		len(uri) <= 2048 {
		d["ui_uri"] = uri
	}
	if visibility := list(ui["visibility"]); visibility != nil {
		d["app_only"] = !slices.Contains(visibility, any("model"))
		d["model_only"] = !slices.Contains(visibility, any("app"))
	}
	return d
}

// Bind Slack capabilities to the permissions selected by the user even
// if an existing token has a broader scope or the server lists more tools.
func scopedConnectorTools(cfg M, tools []any) []any {
	if cfg["builtin_id"] != nil {
		for _, row := range tools {
			obj(row)["confirm_required"] = true
		}
	}
	if cfg["connector_id"] != "slack" {
		return tools
	}
	enabled := list(cfg["slack_permissions"])
	out := []any{}
	for _, raw := range tools {
		row := obj(raw)
		switch str(row, "name") {
		case "slack_search_public",
			"slack_search_channels",
			"slack_read_channel",
			"slack_read_thread",
			"slack_search_users",
			"slack_read_user_profile":
		case "slack_search_public_and_private":
			if !slices.Contains(enabled, any("private")) && !slices.Contains(enabled, any("messages")) {
				continue
			}
		case "slack_send_message", "slack_schedule_message":
			if !slices.Contains(enabled, any("send")) {
				continue
			}
			row["confirm_required"] = true
		case "slack_get_file_upload_url", "slack_complete_file_upload":
			if !slices.Contains(enabled, any("upload")) {
				continue
			}
			row["confirm_required"] = true
		default:
			continue
		}
		out = append(out, row)
	}
	return out
}

func setImageMappings(cfg M, raw any) error {
	values := list(raw)
	if values == nil || len(values) > 32 || len(values) > 0 && knownConnector(str(cfg, "connector_id")).native() {
		return errors.New("此连接的图片映射无效")
	}
	seen := map[string]bool{}
	clean := []any{}
	for _, v := range values {
		row := obj(v)
		tool, field, encoding := str(row, "tool"), str(row, "field"), str(row, "encoding")
		if !mcpName.MatchString(tool) || seen[tool] || !mcpName.MatchString(field) ||
			(encoding != "base64" && encoding != "data_url") {
			return errors.New("每项工具只能映射一个字符串字段，编码请选择 base64 或 data_url")
		}
		if t := connectorTool(cfg, tool); t != nil {
			if obj(obj(obj(t["inputSchema"])["properties"])[field])["type"] != "string" {
				return errors.New("指定工具中没有此字符串字段")
			}
		}
		seen[tool] = true
		clean = append(clean, M{"tool": tool, "field": field, "encoding": encoding})
	}
	if len(clean) > 0 || cfg["image_input_mappings"] != nil {
		if encode(clean) != encode(cfg["image_input_mappings"]) {
			cfg["tool_permissions"] = M{}
		}
		cfg["image_input_mappings"] = clean
	}
	return nil
}

func currentAttachment(m M) string {
	messages := list(m["messages"])
	for i := len(messages) - 1; i >= 0; i-- {
		msg := obj(messages[i])
		if msg["role"] != "user" {
			continue
		}
		var url string
		for _, v := range list(msg["content"]) {
			part := obj(v)
			if part["type"] != "image_url" {
				continue
			}
			if url != "" || embeddedPixels(part) <= 0 {
				return ""
			}
			url = str(obj(part["image_url"]), "url")
			if len(url) > 12<<20 {
				return ""
			}
		}
		return url
	}
	return ""
}

// Do not put data URLs in tool definitions, approvals, logs or history.
// Only an explicit reference to the sole user image in the current turn
// can resolve to bytes. No local paths, previous turns or fetched URLs.
func (t *toolSpec) bindImage(cfg M, current string) (bool, error) {
	for _, val := range list(cfg["image_input_mappings"]) {
		row := obj(val)
		if row["tool"] != t.remote {
			continue
		}
		key := str(row, "field")
		props := maps.Clone(obj(t.schema["properties"]))
		if obj(props[key])["type"] != "string" {
			return true, errors.New("图片输入字段已改变，请重新配置连接器映射")
		}
		if current == "" {
			return true, nil
		}
		props[key] = M{
			"type":        "string",
			"enum":        []any{"attached_image"},
			"description": "Use attached_image to pass the single image attached to this user message. Requires approval.",
		}
		t.schema = maps.Clone(t.schema)
		t.schema["properties"] = props
		required := slices.Clone(list(t.schema["required"]))
		if !slices.Contains(required, any(key)) {
			required = append(required, key)
		}
		t.schema["required"] = required
		t.imageKey, t.image = key, current
		if row["encoding"] == "base64" {
			_, t.image, _ = strings.Cut(current, ";base64,")
		}
		t.allow = false
		return true, nil
	}
	return false, nil
}

func (t toolSpec) attachedArgs(args M) (M, error) {
	if t.imageKey == "" {
		return args, nil
	}
	if args[t.imageKey] != "attached_image" || t.image == "" {
		return nil, noAccess
	}
	result := maps.Clone(args)
	result[t.imageKey] = t.image
	return result, nil
}
