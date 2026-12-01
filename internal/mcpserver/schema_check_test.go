package mcpserver

import "testing"

func TestToolSchemasCoverAllRegistered(t *testing.T) {
	s := New(Deps{}) // no backends: face audit mode
	for _, name := range s.ToolNames() {
		if _, ok := toolSchemas[name]; !ok {
			t.Errorf("tool %q registered but has no schema", name)
		}
	}
	for name := range toolSchemas {
		found := false
		for _, n := range s.ToolNames() {
			if n == name {
				found = true
			}
		}
		if !found {
			t.Errorf("schema %q declared but tool not registered", name)
		}
	}
}
