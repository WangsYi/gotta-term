package editorpane

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/format"
	"path/filepath"
	"strings"
)

var errNoFormatter = errors.New("no formatter for this type")

// formattable reports whether a file has a stdlib formatter —
// json.Indent and go/format cover JSON and Go at zero cost; TOML,
// YAML & co. need external parsers that round-trip badly.
func formattable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json", ".jsonc", ".go":
		return true
	}
	return false
}

// formatSource pretty-prints src by the file's extension.
func formatSource(name, src string) (string, error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json", ".jsonc":
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(src), "", "  "); err != nil {
			return "", err
		}
		return buf.String(), nil
	case ".go":
		out, err := format.Source([]byte(src))
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	return "", errNoFormatter
}
