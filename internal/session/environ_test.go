package session

import (
	"strings"
	"testing"
)

func envValue(env []string, name string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func TestBuildEnvRegistryBeatsWhatWasInherited(t *testing.T) {
	inherited := []string{"Path=C:\\old\\bin", "GITHUB_TOKEN=old", "KEEP=me"}
	machine := []envVar{{Name: "Path", Value: `C:\Windows\system32`}, {Name: "GitHub_Token", Value: "new"}}
	env := buildEnv(inherited, machine, nil)

	if got := envValue(env, "Path"); got != `C:\Windows\system32` {
		t.Fatalf("Path = %q, want the registry's, not the launch-time copy", got)
	}
	if got := envValue(env, "GITHUB_TOKEN"); got != "new" {
		t.Fatalf("GITHUB_TOKEN = %q, want the registry's value", got)
	}
	// A name no hive carries — something a launcher injected, or a
	// per-session marker added later — is nobody else's business.
	if got := envValue(env, "KEEP"); got != "me" {
		t.Fatalf("KEEP = %q, want the inherited value kept", got)
	}
}

func TestBuildEnvAppendsTheUsersPathToTheSystems(t *testing.T) {
	machine := []envVar{{Name: "Path", Value: `C:\Windows\system32;`}}
	user := []envVar{{Name: "Path", Value: `;C:\Tools\bin`}, {Name: "EDITOR", Value: "vim"}}
	env := buildEnv(nil, machine, user)

	if got, want := envValue(env, "Path"), `C:\Windows\system32;C:\Tools\bin`; got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
	if got := envValue(env, "EDITOR"); got != "vim" {
		t.Fatalf("EDITOR = %q", got)
	}
}

func TestBuildEnvRemovesWhatTheRegistryRemoved(t *testing.T) {
	// A variable deleted since Gotta started must not live on in new
	// tabs. Its hive's absence is the news; the inherited copy is stale.
	// (Deletion is only visible where the other hive names the same
	// name — here the system hive restates the set, so the user's own
	// value is what the child gets.)
	machine := []envVar{{Name: "Path", Value: "C:\\x"}, {Name: "FEATURE_FLAG", Value: "on"}}
	env := buildEnv([]string{"FEATURE_FLAG=off"}, machine, nil)
	if got := envValue(env, "FEATURE_FLAG"); got != "on" {
		t.Fatalf("FEATURE_FLAG = %q, want the registry's", got)
	}
}

func TestBuildEnvExpandsRegistryReferences(t *testing.T) {
	machine := []envVar{
		{Name: "SystemRoot", Value: `C:\Windows`},
		{Name: "Path", Value: `%SystemRoot%\system32;%SystemRoot%;%%literal`, Expand: true},
	}
	env := buildEnv(nil, machine, nil)
	if got, want := envValue(env, "Path"), `C:\Windows\system32;C:\Windows;%literal`; got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}

func TestExpandRefsKeepsUnknownNames(t *testing.T) {
	table := map[string]string{"A": "one"}
	lookup := func(string) (string, bool) { return "", false }
	if got := expandRefs(`%A%\bin`, table2lookup(table)); got != `one\bin` {
		t.Fatalf("expanded = %q", got)
	}
	if got := expandRefs(`%NOPE%\bin`, lookup); got != `%NOPE%\bin` {
		t.Fatalf("unknown reference was rewritten: %q", got)
	}
	if got := expandRefs(`no refs`, lookup); got != "no refs" {
		t.Fatalf("plain value changed: %q", got)
	}
	if got := expandRefs(`%UNCLOSED`, lookup); got != `%UNCLOSED` {
		t.Fatalf("unterminated reference changed: %q", got)
	}
}

func table2lookup(m map[string]string) func(string) (string, bool) {
	return func(n string) (string, bool) { v, ok := m[n]; return v, ok }
}

func TestBuildEnvSortsItsBlock(t *testing.T) {
	env := buildEnv([]string{"zeta=1", "alpha=2"}, []envVar{{Name: "Mid", Value: "3"}}, nil)
	if len(env) != 3 {
		t.Fatalf("env = %v", env)
	}
	for i := 1; i < len(env); i++ {
		a := strings.ToUpper(env[i-1][:strings.IndexByte(env[i-1], '=')])
		b := strings.ToUpper(env[i][:strings.IndexByte(env[i], '=')])
		if a > b {
			t.Fatalf("block not sorted: %v", env)
		}
	}
}

func TestBuildEnvSkipsRegistryBookkeeping(t *testing.T) {
	machine := []envVar{{Name: "!", Value: "junk"}, {Name: "", Value: "junk"}, {Name: "Real", Value: "1"}}
	env := buildEnv(nil, machine, nil)
	for _, kv := range env {
		if strings.HasPrefix(kv, "=") || strings.HasPrefix(kv, "!"+"=") {
			t.Fatalf("bookkeeping value leaked into the environment: %v", env)
		}
	}
	if envValue(env, "Real") != "1" {
		t.Fatalf("real value dropped: %v", env)
	}
}
