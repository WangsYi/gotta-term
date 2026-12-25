package agentproto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"sync"
)

type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lineWriter) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w == nil {
		return io.ErrClosedPipe
	}
	_, err = l.w.Write(b)
	return err
}

func scanJSONLines(r io.Reader, handle func(line []byte)) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			cp := make([]byte, len(trimmed))
			copy(cp, trimmed)
			handle(cp)
		}
		if err != nil {
			break
		}
	}
}

func strVal(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if m == nil {
			return ""
		}
		if v, ok := m[k]; ok && v != nil {
			switch s := v.(type) {
			case string:
				if s != "" {
					return s
				}
			case fmt.Stringer:
				return s.String()
			}
		}
	}
	return ""
}

func intVal(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if m == nil {
			return 0
		}
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case int64:
				return int(n)
			case json.Number:
				if x, err := n.Int64(); err == nil {
					return int(x)
				}
			case string:
				if x, err := strconv.Atoi(n); err == nil {
					return x
				}
			}
		}
	}
	return 0
}

func floatVal(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if m == nil {
			return 0
		}
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				return n
			case float32:
				return float64(n)
			case int:
				return float64(n)
			case int64:
				return float64(n)
			case json.Number:
				if x, err := n.Float64(); err == nil {
					return x
				}
			case string:
				if x, err := strconv.ParseFloat(n, 64); err == nil {
					return x
				}
			}
		}
	}
	return 0
}

func mapVal(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if m == nil {
			return nil
		}
		if sub, ok := m[k].(map[string]any); ok {
			return sub
		}
	}
	return nil
}

func sliceVal(m map[string]any, keys ...string) []any {
	for _, k := range keys {
		if m == nil {
			return nil
		}
		if arr, ok := m[k].([]any); ok {
			return arr
		}
	}
	return nil
}

func imageFromMap(m map[string]any) *ImageBlock {
	if m == nil {
		return nil
	}
	src := mapVal(m, "source")
	if src == nil {
		src = m
	}
	b64 := strVal(src, "data", "base64")
	url := strVal(src, "uri", "url")
	pth := strVal(src, "path")
	mime := strVal(src, "mimeType", "media_type", "mime")
	alt := strVal(m, "alt", "title", "name")
	if b64 == "" && url == "" && pth == "" {
		return nil
	}
	return &ImageBlock{
		Alt:        alt,
		MIMEType:   mime,
		DataBase64: b64,
		Path:       pth,
		URL:        url,
	}
}

// NewDriver returns the registered structured protocol Driver for mode.
func NewDriver(mode string) (Driver, error) {
	if spec, ok := LookupProtocol(mode); ok && spec.NewDriver != nil {
		return spec.NewDriver(), nil
	}
	return nil, fmt.Errorf("agentproto: unsupported structured mode %q", mode)
}
