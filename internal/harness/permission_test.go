package harness

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPermissions(t *testing.T) {
	for name, test := range map[string]struct{ got, want Permission }{
		"tool":               {ToolPermission("publish", json.RawMessage(`{"a":1}`)), Permission{Action: "use the tool publish", Detail: "{\n  \"a\": 1\n}"}},
		"tool, not JSON":     {ToolPermission("publish", json.RawMessage(`{raw`)), Permission{Action: "use the tool publish", Detail: "{raw"}},
		"command with scope": {CommandPermission("go test", "Codex", "pkg"), Permission{Action: "run a command", Detail: "go test", Grant: "Codex\x00pkg\x00go test"}},
		"edit":               {EditPermission([]string{"a.go", "b.go"}), Permission{Action: "edit files", Detail: "a.go\nb.go", Paths: []string{"a.go", "b.go"}}},
	} {
		if !reflect.DeepEqual(test.got, test.want) {
			t.Errorf("%s = %+v, want %+v", name, test.got, test.want)
		}
	}
}

func TestGrantDir(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Dir(root)
	for _, test := range []struct{ root, dir, want string }{
		{root, filepath.Join(root, "pkg", "sub"), "pkg/sub"},
		{root, outside, outside},
		{"", root, root},
		{root, "", ""},
	} {
		if got := GrantDir(test.root, test.dir); got != test.want {
			t.Errorf("GrantDir(%q, %q) = %q, want %q", test.root, test.dir, got, test.want)
		}
	}
}

func TestAllowedCommandFields(t *testing.T) {
	fields := map[string]json.RawMessage{"command": nil, "timeout": nil}
	if !AllowedCommandFields(fields, "command", "timeout", "description") || AllowedCommandFields(fields, "command") {
		t.Fatal("unknown command fields were not detected")
	}
}
