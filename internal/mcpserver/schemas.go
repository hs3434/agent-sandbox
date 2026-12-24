package mcpserver

import "github.com/google/jsonschema-go/jsonschema"

// toolSchemas gives each tool a structured InputSchema (required/enum/types)
// so agents get machine-readable contracts instead of free-form objects.
// additionalProperties stays default-true: prose descriptions remain the
// human-readable fallback, schemas are the floor not a straitjacket.
var toolSchemas = map[string]*jsonschema.Schema{
	"container_create": obj(
		entry("name", str(), "container name — the asset address"),
		entry("image", str(), "image name; use container_images to list"),
		entry("mode", str(), "body PID-1: 'exec' (default — durable carrier, agent execs attach to it) or 'image' (the image's own CMD/ENTRYPOINT runs as the body — declarative services from a Dockerfile)"),
		entry("tags", mapS(), "label map"),
	),
	"container_remove": obj(
		entry("id", str(), "resource id"),
		entry("name", str(), "name resolves to id"),
		entry("purge", boolS(), "true also deletes the workdir"),
	),
	"container_build": obj(
		entry("tag", str(), "explicit image tag — prevents collision"),
		entry("dockerfile", str(), "workdir-relative Dockerfile path"),
		entry("machine", str(), "env to build from (workdir = build context); default env if omitted"),
		entry("id", str(), "env id (same as machine)"),
		"tag",
	),
	"container_images": obj(),
	"shell_exec": obj(
		entry("cmd", str(), "command to run"),
		entry("shell_id", str(), "run inside an existing session"),
		entry("machine", str(), "target a declared machine"),
		entry("timeout_seconds", intS(), "blocking budget; 0 = engine default 60s"),
		entry("async", boolS(), "true returns a handle immediately"),
		"cmd",
	),
	"shell_new": obj(
		entry("machine", str(), "target machine/env"),
		entry("purpose", str(), "label shown in async_list"),
	),
	"shell_remove": obj(
		entry("shell_id", str(), "session id from shell_new"),
		"shell_id",
	),
	"machine_connect": obj(
		entry("machine", str(), "declared machine name (status shows the ssh key)"),
		"machine",
	),
	"machine_disconnect": obj(
		entry("machine", str(), "declared machine name (status shows the ssh key)"),
		"machine",
	),
	"async_list": obj(
		entry("state", str(), `"all" = include the terminal window (newest 50 dead rows + truncated count). Default (omitted): running processes and live shell sessions ONLY — deaths and offline transitions arrive via _events / events; machine-level state lives in status.`),
	),
	"async_read": obj(
		entry("handle_id", str(), "id from async_list: 64-hex exec, cp-* companion, bld-* build, or shell:<id> session"),
		"handle_id",
	),
	"async_kill": obj(
		entry("handle_id", str(), "live async handle from async_list: 64-hex exec or cp-* companion (shell:* must use shell_remove; bld-* cannot be signaled)"),
		"handle_id",
	),
	"file_read": obj(
		entry("path", str(), "file path (workdir-relative or container-namespace)"),
		entry("machine", str(), "target machine"),
		entry("offset", intS(), "1-indexed line to start from (default 1)"),
		entry("limit", intS(), "max lines per page (default 500, max 2000)"),
		"path",
	),
	"file_write": obj(
		entry("path", str(), "file path"),
		entry("content", str(), "full file content (normalized to UTF-8 LF)"),
		entry("machine", str(), "target machine"),
		"path", "content",
	),
	"file_patch": obj(
		entry("path", str(), "file path"),
		entry("old_string", str(), "exact text to find"),
		entry("new_string", str(), "replacement text"),
		entry("replace_all", boolS(), "replace every occurrence"),
		"path", "old_string", "new_string",
	),
	"file_search": obj(
		entry("pattern", str(), "substring or regex"),
		entry("path", str(), "directory to search"),
		entry("search_type", enum("content", "files"), "content (default) or file-name search"),
		entry("file_glob", str(), "filename filter for content search"),
		entry("output_mode", enum("content", "files_only", "count"), "result shape for content search"),
		entry("limit", intS(), "max matches (default 50)"),
		entry("offset", intS(), "skip first N"),
		entry("context", intS(), "context lines around matches"),
		entry("timeout_seconds", intS(), "per-command budget, ceiling 300s"),
		entry("machine", str(), "target machine"),
		"pattern",
	),
	"status": obj(),
	"events": obj(
		entry("after_seq", intS(), "cursor from the previous call; omitted/0 = TAIL (the newest window, not the genesis log)"),
	),
	"resource_inspect": obj(
		entry("id", str(), "resource id"),
		entry("name", str(), "name resolves to id"),
		entry("tail", intS(), "optional: include the last N lines of the body's console output (PID-1 logs — the WHY half of body_died); max 500"),
	),
	"state_get": obj(),
	"state_put": obj(
		entry("doc", mapS(), "the whole memory document"),
		"doc",
	),
}

// obj builds an object schema: entries in order, then required names.
func obj(entries ...any) *jsonschema.Schema {
	props := map[string]*jsonschema.Schema{}
	var required []string
	for i := 0; i < len(entries); i++ {
		switch v := entries[i].(type) {
		case [2]any: // entry() result: name+schema
			props[v[0].(string)] = v[1].(*jsonschema.Schema)
		case string: // required name
			required = append(required, v)
		}
	}
	return &jsonschema.Schema{Type: "object", Properties: props, Required: required}
}

// entry is [2]any{name, schema} with the description attached.
func entry(name string, s *jsonschema.Schema, desc string) [2]any {
	s.Description = desc
	return [2]any{name, s}
}

func str() *jsonschema.Schema   { return &jsonschema.Schema{Type: "string"} }
func boolS() *jsonschema.Schema { return &jsonschema.Schema{Type: "boolean"} }
func intS() *jsonschema.Schema  { return &jsonschema.Schema{Type: "integer"} }
func mapS() *jsonschema.Schema  { return &jsonschema.Schema{Type: "object"} }
func enum(vals ...string) *jsonschema.Schema {
	e := make([]any, len(vals))
	for i, v := range vals {
		e[i] = v
	}
	return &jsonschema.Schema{Type: "string", Enum: e}
}
