package native

import (
	"fmt"
	"strings"
	"testing"
)

func TestMCPControlScopes(t *testing.T) {
	s := testService(t)
	ephemeral, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	endpoint := "http://" + s.public.Addr + "/mcp"
	enabled := M{}
	for _, tool := range inferenceTools {
		enabled[tool.name] = true
	}
	if len(enabled) != 23 {
		t.Fatal(len(enabled))
	}
	agentAPI(t, s, "PUT", "settings/mcp-access", M{"enabled": true, "tool_states": enabled}, 200)
	full := M{"name": "trusted", "access": "full", "confirm_full": true}
	grant := agentAPI(t, s, "POST", "auth/api-keys", full, 200)
	id := fmt.Sprintf("auth/api-keys/%d", num(grant, "id"))
	account := agentAPI(t, s, "POST", "auth/accounts", M{"name": "member"}, 200)
	linked := agentAPI(
		t,
		s,
		"POST",
		"auth/api-keys",
		M{"name": "member", "member_id": account["id"], "access": "inference"},
		200,
	)
	agentAPI(t, s, "PATCH", fmt.Sprintf("auth/api-keys/%d", num(linked, "id")), full, 400)
	for _, key := range []string{ephemeral, str(linked, "key"), str(grant, "key")} {
		client, err := openMCP(t.Context(), endpoint, M{"Authorization": "Bearer " + key}, false)
		if err != nil {
			t.Fatal(err)
		}
		defer client.cleanup()
		catalog, err := client.discover()
		if err != nil {
			t.Fatal(err)
		}
		call := func(name string, args M) (M, error) {
			return client.rpc("tools/call", M{"name": name, "arguments": args}, false)
		}
		if key != grant["key"] {
			if len(catalog) != 4 {
				t.Fatal(len(catalog))
			}
			if _, err = call("start_training", M{"config": M{}}); err == nil {
				t.Fatal("inference key called a full tool")
			}
			continue
		}
		if len(catalog) != 23 {
			t.Fatal(len(catalog))
		}
		for name, args := range map[string]M{"workbench_status": {}, "list_training_runs": {}, "get_job": {"kind": "export"}, "voices": {}, "list_media": {"kind": "image"}, "datasets": {}} {
			reply, err := call(name, args)
			if err != nil || reply["isError"] != false {
				t.Fatal(name, reply, err)
			}
		}
		for _, bad := range []M{{"trust_remote_code": true}, {"inner": M{"secret_access_key": "fake"}}, {"push_to_hub": true}, {"llama_extra_args": []string{"test"}}} {
			reply, err := call("start_training", M{"config": bad})
			if err != nil || reply["isError"] != true || strings.Contains(encode(reply), "fake") {
				t.Fatal(reply, err)
			}
		}
		agentAPI(t, s, "PATCH", id, M{"name": "downgraded", "access": "inference"}, 200)
		if _, err = call("workbench_status", M{}); err == nil {
			t.Fatal("downgrade did not revoke management scope")
		}
		if tools, e := client.discover(); e != nil || len(tools) != 4 {
			t.Fatal(tools, e)
		}
	}
}
