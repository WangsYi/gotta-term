package session

import (
	"os"
	"sort"
	"strings"
)

// envVar is one named environment value with the shape it came from.
type envVar struct {
	Name   string
	Value  string
	Expand bool // REG_EXPAND_SZ: %NAME% references still to be resolved
}

// buildEnv composes a child's environment from three sources, last one
// winning: what this process inherited, the system's own variables, then
// the user's.
//
// The registry is authoritative for every name it names — that is the
// point of reading it again for each shell — so a variable someone
// changed or removed since Gotta started cannot survive in a new tab on
// the strength of the copy this process was launched with. Names the
// registry does not carry (anything a launcher injected, the per-session
// markers callers add afterwards) keep their inherited value.
//
// Path is the one name the two hives add to each other rather than
// replace: the system's list first, then the user's own entries, the way
// a shell launched from Explorer sees them.
func buildEnv(inherited []string, machine, user []envVar) []string {
	base := map[string]envVar{}
	order := []string{} // first spelling seen per key, for the output
	set := func(v envVar) {
		k := strings.ToUpper(v.Name)
		if _, ok := base[k]; !ok {
			order = append(order, k)
		}
		base[k] = v
	}
	for _, kv := range inherited {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		set(envVar{Name: kv[:i], Value: kv[i+1:]})
	}
	for _, v := range machine {
		if usable(v) {
			set(v)
		}
	}
	systemPath, userPath := envVar{}, envVar{}
	for _, v := range machine {
		if usable(v) && strings.EqualFold(v.Name, "Path") {
			systemPath = v
		}
	}
	for _, v := range user {
		if !usable(v) {
			continue
		}
		if strings.EqualFold(v.Name, "Path") {
			userPath = v
			continue
		}
		set(v)
	}
	if systemPath.Name != "" || userPath.Name != "" {
		p := systemPath.Value
		switch {
		case systemPath.Value != "" && userPath.Value != "":
			p = strings.TrimSuffix(systemPath.Value, ";") + ";" + strings.TrimPrefix(userPath.Value, ";")
		case userPath.Value != "":
			p = userPath.Value
		}
		// The merged value is still whatever shape its parts were: a
		// registry Path is REG_EXPAND_SZ full of %SystemRoot% references.
		set(envVar{Name: "Path", Value: p, Expand: systemPath.Expand || userPath.Expand})
	}
	// Expandable values are resolved against the finished set, so a
	// system Path of %SystemRoot%\system32 reads as the real folder.
	out := make([]string, 0, len(order))
	for _, k := range order {
		v := base[k]
		if v.Expand {
			v.Value = expandRefs(v.Value, func(name string) (string, bool) {
				r, ok := base[strings.ToUpper(name)]
				return r.Value, ok
			})
		}
		out = append(out, v.Name+"="+v.Value)
	}
	// CreateProcess wants the block sorted; a child's own env lookups
	// assume it, and the inherited order plus registry order is not.
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToUpper(out[i][:strings.IndexByte(out[i], '=')]) <
			strings.ToUpper(out[j][:strings.IndexByte(out[j], '=')])
	})
	return out
}

// usable reports a registry value worth putting in an environment. The
// system hive carries bookkeeping values nobody asked for — the "!"
// placeholder entries and the non-string types among them.
func usable(v envVar) bool {
	return v.Name != "" && v.Name[0] != '!'
}

// expandRefs replaces %NAME% with the looked-up value, unknown names
// left as written (a shell seeing an unresolvable reference should see
// the same words the registry holds). %% collapses to a literal %.
func expandRefs(s string, lookup func(string) (string, bool)) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '%' {
			b.WriteByte('%')
			i += 2
			continue
		}
		end := strings.IndexByte(s[i+1:], '%')
		if end < 0 {
			b.WriteString(s[i:])
			break
		}
		name := s[i+1 : i+1+end]
		if v, ok := lookup(name); ok {
			b.WriteString(v)
		} else {
			b.WriteString(s[i : i+end+2])
		}
		i += end + 2
	}
	return b.String()
}

// inheritedEnv is this process's environment as envVars.
func inheritedEnv() []string { return os.Environ() }
