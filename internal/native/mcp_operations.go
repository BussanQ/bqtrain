package native

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Only identity or minimal list endpoints are used to check access. Docs,
// Sheets and Slides have no list or "whoami" endpoint with these scopes.
// Their checks validate the OAuth session and list the local definitions.
func (c *directClient) verify() (bool, error) {
	var e error
	switch c.info.id {
	case "discord":
		_, e = c.request("GET", "/users/@me", nil, nil, false)
	case "telegram":
		_, e = c.request("POST", "/getMe", nil, M{}, false)
	case "dropbox":
		_, e = c.request("POST", "/users/get_current_account", nil, json.RawMessage("null"), false)
	case "gmail":
		_, e = c.request("GET", "/profile", nil, nil, false)
	case "google-drive":
		_, e = c.request("GET", "/about", url.Values{"fields": {"user(permissionId)"}}, nil, false)
	case "google-calendar":
		_, e = c.request("GET", "/users/me/calendarList", url.Values{"maxResults": {"1"}, "fields": {"kind"}}, nil, false)
	default:
		return false, nil
	}
	return true, e
}

func (c *directClient) call(name string, a M) (any, error) {
	defs := directTools(c.info.id)
	found := false
	for _, v := range defs {
		def := obj(v)
		if name == str(def, "name") && validConnectorArgs(obj(def["inputSchema"]), a) {
			found = true
			break
		}
	}
	if !found {
		return nil, noAccess
	}
	get := func(path string, q url.Values) (any, error) { return c.request("GET", path, q, nil, false) }
	post := func(path string, body any) (any, error) { return c.request("POST", path, nil, body, false) }
	q := url.Values{}
	copyArg := func(param, key string) {
		if val := str(a, key); val != "" {
			q.Set(param, val)
		}
	}
	limit := num(a, "limit")
	if limit == 0 {
		limit = 20
	}
	page := func(param string) { q.Set(param, strconv.Itoa(limit)); copyArg("pageToken", "page_token") }
	switch c.info.id {
	case "discord":
		switch name {
		case "list_servers":
			q.Set("limit", strconv.Itoa(limit))
			copyArg("after", "after")
			return get("/users/@me/guilds", q)
		case "list_channels":
			return get("/guilds/"+str(a, "server_id")+"/channels", nil)
		case "list_active_threads":
			return get("/guilds/"+str(a, "server_id")+"/threads/active", nil)
		case "read_messages":
			q.Set("limit", strconv.Itoa(limit))
			copyArg("before", "before")
			return get("/channels/"+str(a, "channel_id")+"/messages", q)
		}
	case "telegram":
		if name == "send_message" {
			return post("/sendMessage", a)
		}
		// No offset and no negative offset. Reading never acknowledges or
		// discards a pending update owned by another client of this bot.
		v, e := post("/getUpdates", M{"limit": 100, "timeout": 0})
		if e != nil {
			return nil, e
		}
		if list(v) == nil {
			return nil, invalidMCP
		}
		rows := []any{}
		seen := map[string]bool{}
		for i := len(list(v)) - 1; i >= 0 && len(rows) < limit; i-- {
			update := obj(list(v)[i])
			for _, kind := range []string{"message", "channel_post", "edited_message", "edited_channel_post", "business_message"} {
				msg := obj(update[kind])
				chat := obj(msg["chat"])
				if chat["id"] == nil {
					continue
				}
				id := fmt.Sprint(chat["id"])
				if name == "list_chats" {
					if !seen[id] {
						rows = append(rows, chat)
						seen[id] = true
					}
				} else if key := str(a, "chat_id"); key == id || strings.EqualFold(key, "@"+str(chat, "username")) {
					rows = append(rows, msg)
				}
				break
			}
		}
		return M{"items": rows, "pending_updates": len(list(v)), "queue_full": len(list(v)) == 100}, nil
	case "dropbox":
		switch name {
		case "list_files":
			if cursor := str(a, "cursor"); cursor != "" {
				return post("/files/list_folder/continue", M{"cursor": cursor})
			}
			return post("/files/list_folder", M{"path": str(a, "path"), "limit": limit})
		case "search_files":
			if cursor := str(a, "cursor"); cursor != "" {
				return post("/files/search/continue_v2", M{"cursor": cursor})
			}
			if strings.TrimSpace(str(a, "query")) == "" {
				return nil, errors.New("请提供搜索关键词或上一页返回的 cursor")
			}
			return post("/files/search_v2", M{"query": a["query"], "options": M{"max_results": limit}})
		case "read_file":
			return c.request("POST", "/files/download", nil, M{"path": a["path"]}, true)
		}
	case "gmail":
		switch name {
		case "list_messages", "list_threads", "list_drafts":
			page("maxResults")
			copyArg("q", "query")
			return get("/"+strings.TrimPrefix(name, "list_"), q)
		case "get_message", "get_thread", "get_draft":
			key := strings.TrimPrefix(name, "get_")
			r, e := get("/"+key+"s/"+str(a, key+"_id"), url.Values{"format": {"full"}})
			if e != nil {
				return nil, e
			}
			return gmailText(obj(r)), nil
		case "create_draft", "update_draft":
			raw, e := gmailDraft(a)
			if e != nil {
				return nil, e
			}
			body := M{"message": M{"raw": raw}}
			if name == "update_draft" {
				return c.request("PUT", "/drafts/"+str(a, "draft_id"), nil, body, false)
			}
			return post("/drafts", body)
		}
	case "google-drive":
		const fields = "id,name,mimeType,size,modifiedTime,webViewLink,parents"
		if name == "search_files" || name == "list_recent_files" {
			page("pageSize")
			q.Set("fields", "nextPageToken,incompleteSearch,files("+fields+")")
			q.Set("orderBy", "modifiedTime desc")
			filter := "trashed = false"
			if query := str(a, "query"); query != "" {
				filter += " and name contains '" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(query) + "'"
			}
			q.Set("q", filter)
			return get("/files", q)
		}
		path := "/files/" + str(a, "file_id")
		file, e := get(path, url.Values{"fields": {fields}, "supportsAllDrives": {"true"}})
		if e != nil || name == "get_file" {
			return file, e
		}
		typ := str(obj(file), "mimeType")
		switch typ {
		case "application/vnd.google-apps.document", "application/vnd.google-apps.presentation":
			path += "/export"
			q.Set("mimeType", "text/plain")
		case "application/vnd.google-apps.spreadsheet":
			path += "/export"
			q.Set("mimeType", "text/csv")
		default:
			if !strings.HasPrefix(typ, "text/") && typ != "application/json" && typ != "application/xml" {
				return nil, errors.New("此格式不支持文本预览")
			}
			q.Set("alt", "media")
			q.Set("supportsAllDrives", "true")
		}
		return c.request("GET", path, q, nil, true)
	case "google-calendar":
		if name == "list_calendars" {
			page("maxResults")
			return get("/users/me/calendarList", q)
		}
		id := str(a, "calendar_id")
		if id == "" {
			id = "primary"
		}
		path := "/calendars/" + url.PathEscape(id) + "/events"
		if name == "get_event" {
			return get(path+"/"+str(a, "event_id"), nil)
		}
		page("maxResults")
		copyArg("q", "query")
		for param, key := range map[string]string{"timeMin": "time_min", "timeMax": "time_max"} {
			if raw := str(a, key); raw != "" {
				if _, e := time.Parse(time.RFC3339, raw); e != nil {
					return nil, errors.New("请使用包含时区的 RFC 3339 时间")
				}
				q.Set(param, raw)
			}
		}
		q.Set("singleEvents", "true")
		q.Set("orderBy", "startTime")
		return get(path, q)
	case "google-sheets":
		path := "/" + str(a, "spreadsheet_id")
		if name == "get_spreadsheet" {
			return get(
				path,
				url.Values{"fields": {"spreadsheetId,properties,sheets(properties),namedRanges,spreadsheetUrl"}},
			)
		}
		area := str(a, "range")
		if area == "." || area == ".." {
			return nil, noAccess
		}
		path += "/values/" + url.PathEscape(area)
		if name == "get_values" {
			return get(path, nil)
		}
		method := "PUT"
		if name == "append_values" {
			method = "POST"
			path += ":append"
		}
		return c.request(
			method,
			path,
			url.Values{"valueInputOption": {"RAW"}},
			M{"values": a["values"], "majorDimension": "ROWS"},
			false,
		)
	case "google-docs", "google-slides":
		id := str(a, "document_id")
		if c.info.id == "google-slides" {
			id = str(a, "presentation_id")
		}
		var op M
		switch name {
		case "get_document", "get_presentation":
			return get("/"+id, nil)
		case "get_slide":
			return get("/"+id+"/pages/"+str(a, "page_id"), nil)
		case "create_document", "create_presentation":
			return post("", M{"title": a["title"]})
		case "append_text":
			op = M{"insertText": M{"text": a["text"], "endOfSegmentLocation": M{}}}
		case "append_slide":
			op = M{"createSlide": M{"slideLayoutReference": M{"predefinedLayout": "BLANK"}}}
		case "replace_all_text":
			op = M{
				"replaceAllText": M{"containsText": M{"text": a["find"], "matchCase": true}, "replaceText": a["replace"]},
			}
		default:
			return nil, noAccess
		}
		body := M{"requests": []M{op}}
		if id := str(a, "revision_id"); id != "" {
			body["writeControl"] = M{"requiredRevisionId": id}
		}
		return post("/"+id+":batchUpdate", body)
	}
	return nil, noAccess
}

func gmailDraft(a M) (string, error) {
	to, subject := str(a, "to"), str(a, "subject")
	if strings.ContainsAny(to+subject, "\r\n\x00") {
		return "", errors.New("收件人和主题不能换行")
	}
	addresses, e := mail.ParseAddressList(to)
	if e != nil || len(addresses) == 0 {
		return "", errors.New("草稿收件人地址无效")
	}
	names := make([]string, len(addresses))
	for i, addr := range addresses {
		names[i] = addr.String()
	}
	var text strings.Builder
	fmt.Fprintf(
		&text,
		"To: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		strings.Join(names, ", "),
		mime.QEncoding.Encode("utf-8", subject),
	)
	body := base64.StdEncoding.EncodeToString([]byte(str(a, "body")))
	for len(body) > 0 {
		n := min(len(body), 76)
		text.WriteString(body[:n] + "\r\n")
		body = body[n:]
	}
	return base64.RawURLEncoding.EncodeToString([]byte(text.String())), nil
}
func gmailText(msg M) M {
	result := M{"id": msg["id"]}
	if child, ok := msg["message"].(M); ok {
		result["message"] = gmailText(child)
		return result
	}
	if items := list(msg["messages"]); items != nil {
		messages := []M{}
		for _, item := range items {
			messages = append(messages, gmailText(obj(item)))
		}
		result["messages"] = messages
		return result
	}
	root := obj(msg["payload"])
	fields := M{}
	for _, x := range list(root["headers"]) {
		h := obj(x)
		k := strings.ToLower(str(h, "name"))
		switch k {
		case "from", "to", "cc", "date", "subject", "reply-to", "message-id":
			fields[k] = str(h, "value")
		}
	}
	result["headers"], result["snippet"], result["threadId"] = fields, msg["snippet"], msg["threadId"]
	texts, html := []string{}, []string{}
	files := []string{}
	var visit func(M, int)
	visit = func(part M, depth int) {
		if depth > 24 {
			return
		}
		if file := str(part, "filename"); file != "" {
			files = append(files, file)
			return
		}
		mimeType := str(part, "mimeType")
		if mimeType == "text/plain" || mimeType == "text/html" {
			data := str(obj(part["body"]), "data")
			if b, e := base64.RawURLEncoding.DecodeString(strings.TrimRight(data, "=")); e == nil && len(b) > 0 {
				if mimeType == "text/plain" {
					texts = append(texts, string(b))
				} else {
					html = append(html, string(b))
				}
			}
		}
		for _, child := range list(part["parts"]) {
			visit(obj(child), depth+1)
		}
	}
	visit(root, 0)
	if len(texts) > 0 {
		result["text"] = strings.Join(texts, "\n")
	} else if len(html) > 0 {
		result["html"] = strings.Join(html, "\n")
	}
	if len(files) > 0 {
		result["attachments"] = files
	}
	return result
}
