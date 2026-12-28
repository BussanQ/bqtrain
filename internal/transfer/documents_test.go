package transfer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestTransferDocs(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for name, text := range map[string]string{
		"batch/roles.csv": "role,content,thread_id,title\nuser,abc,1,first\nassistant,\"a, b\",1,first\nuser,xyz,2,second\n",
		"qa.csv":          "question,answer\none,two\n",
		"export.md":       "# 标题\n## 用户\n你好\n## 助手\n\n```md\n## 用户\n```\n解释",
		"second.markdown": "**User:** Hi\n**Assistant**: Hello",
		"rows.ndjson":     "{\"role\":\"user\",\"content\":\"row 1\"}\nbad\n{\"role\":\"assistant\",\"content\":\"row 2\"}",
		"bad.json":        "bad", "../outside.json": "{}", "C:\\foo.json": "{}", "local.txt": "ignore", "archive.zip": "ignore",
	} {
		f, e := archive.Create(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = io.WriteString(f, text); e != nil {
			t.Fatal(e)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	result, e := Decode(t.Context(), "export.ZIP", data.Bytes())
	if e != nil || result.Skipped != 3 || len(result.Files) != 5 {
		t.Fatal(e, result)
	}
	for _, file := range result.Files {
		value := string(file.Data)
		if !json.Valid(file.Data) {
			t.Fatal(value)
		}
		switch file.Name {
		case "roles.csv":
			if strings.Count(value, `"messages"`) != 2 || !strings.Contains(value, "a, b") {
				t.Fatal(value)
			}
		case "export.md":
			if !strings.Contains(value, "标题") || !strings.Contains(value, "## 用户") ||
				strings.Count(value, `"role"`) != 2 {
				t.Fatal(value)
			}
		case "rows.ndjson":
			if file.Skipped != 1 || strings.Contains(value, "bad") {
				t.Fatal(value, file)
			}
		case "second.markdown":
			if strings.Contains(value, "**") || !strings.Contains(value, "Hi") {
				t.Fatal(value)
			}
		case "qa.csv":
			if !strings.Contains(value, "assistant") {
				t.Fatal(value)
			}
		default:
			t.Fatal(file)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = Decode(ctx, "export.zip", data.Bytes()); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e = Decode(t.Context(), "export.zip", []byte("bad")); e == nil {
		t.Fatal("invalid ZIP accepted")
	}
}
