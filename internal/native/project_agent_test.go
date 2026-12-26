package native

import (
	"context"
	"errors"
	"testing"
)

func TestWorkspaceProjectToolLimits(t *testing.T) {
	s := testService(t)
	selected, other := "bqm-"+randomID(), "bqm-"+randomID()
	for _, id := range []string{selected, other} {
		cfg := M{"is_enabled": true, "display_name": "本机工具", "updated_at": "1", "tools": []M{{"name": "demo", "inputSchema": M{}}}, "tool_permissions": M{"demo": "allow"}}
		if _, e := s.db.Exec("INSERT INTO bq_connectors(id,config) VALUES(?,?)", id, encode(cfg)); e != nil {
			t.Fatal(e)
		}
	}
	workspaceRequest(t, s, "POST", testProjects, M{"id": "limits", "name": "项目权限", "mcpServerIds": []string{selected}}, 200)
	workspaceRequest(t, s, "POST", "chat/threads", M{"id": "thread", "projectId": "limits", "title": "工具", "modelType": "base", "createdAt": 1}, 200)
	req := M{"thread_id": "thread", "session_id": "limits", "mcp_enabled": true, "mcp_server_ids": []any{selected}}
	if tools, e := desktopTools(s.db, req, false); e != nil || len(tools) != 1 {
		t.Fatal(e, tools)
	}
	req["mcp_server_ids"] = []any{selected, other}
	if _, e := desktopTools(s.db, req, false); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	req["mcp_server_ids"] = []any{other}
	req["session_id"] = "thread"
	if _, e := desktopTools(s.db, req, false); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	if _, e := desktopTools(s.db, M{"session_id": "limits", "mcp_enabled": true, "mcp_server_ids": []any{other}}, false); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	task := taskToolRequest(M{"projectId": "limits", "mcpServerIds": []any{other}})
	if _, e := desktopTools(s.db, task, true); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	if _, e := projectToolScope(s.db, M{"thread_id": "thread", "rag_scope": M{"project_id": "different"}}); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	if tools, e := desktopTools(s.db, M{"thread_id": "thread", "mcp_enabled": false}, false); e == nil || len(tools) != 0 {
		t.Fatal("项目设置意外启用了工具")
	}
	ctx, release := s.agentContext(context.Background(), "projects/limits")
	defer release()
	workspaceRequest(t, s, "PATCH", testProjects+"/limits", M{"mcpServerIds": nil}, 200)
	if ctx.Err() == nil {
		t.Fatal("权限变更未撤销原始执行上下文")
	}
	if tools, e := desktopTools(s.db, req, false); e != nil || len(tools) != 1 {
		t.Fatal(e, tools)
	}
	workspaceRequest(t, s, "PATCH", testProjects+"/limits", M{"mcpServerIds": []any{}}, 200)
	if _, e := desktopTools(s.db, req, false); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	if tools, e := desktopTools(s.db, M{"mcp_enabled": true, "mcp_server_ids": []any{other}}, false); e != nil || len(tools) != 1 {
		t.Fatal(e, tools)
	}
}
