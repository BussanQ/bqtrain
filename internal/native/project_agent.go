package native

import "slices"

// For native tools the stored thread is authoritative. session_id was
// historically either the thread ID or the project ID, so never trust it in
// place of the stored project association. Project lists are restrictions
// on an explicit request, not grants to use a connector.
func projectToolScope(db reader, request M) (string, error) {
	project, thread := str(request, "project_id"), str(request, "thread_id")
	rag := obj(request["rag_scope"])
	if v := str(rag, "project_id"); v != "" {
		if project != "" && project != v {
			return "", noAccess
		}
		project = v
	}
	if v := str(rag, "thread_id"); v != "" {
		if thread != "" && thread != v {
			return "", noAccess
		}
		thread = v
	}
	if thread != "" {
		threads, e := rows(db, "SELECT project_id AS project FROM chat_threads WHERE id=?", thread)
		if e != nil {
			return "", e
		}
		if len(threads) > 0 {
			stored := str(threads[0], "project")
			if project != "" && project != stored {
				return "", noAccess
			}
			project = stored
		}
	}
	if session := str(request, "session_id"); session != "" && session != thread && session != project {
		legacy, e := rows(db, "SELECT id FROM chat_projects WHERE id=?", session)
		if e != nil {
			return "", e
		}
		if len(legacy) > 0 {
			if project != "" {
				return "", noAccess
			}
			project = session
		}
	}
	if project == "" {
		return "", nil
	}
	p, e := one(db, "SELECT mcp_server_ids AS allowed_json FROM chat_projects WHERE id=?", project)
	if e != nil {
		return "", noAccess
	}
	if request["mcp_enabled"] == true && p["allowed"] != nil {
		allowed := list(p["allowed"])
		for _, v := range list(request["mcp_server_ids"]) {
			id, ok := v.(string)
			if !ok || !slices.Contains(allowed, any(id)) {
				return "", noAccess
			}
		}
	}
	return project, nil
}
