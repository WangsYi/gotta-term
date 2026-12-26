package project

import (
	"strconv"
	"strings"
)

// tomlDoc is a lightweight, zero-dependency TOML representation tailored for
// pyproject.toml and Cargo.toml manifests.
type tomlDoc struct {
	root        map[string]any
	arrayTables map[string][]map[string]any
}

func parseTOML(src string) *tomlDoc {
	src = stripBOM(src)
	doc := &tomlDoc{
		root:        map[string]any{},
		arrayTables: map[string][]map[string]any{},
	}
	p := &tomlParser{src: src, pos: 0, doc: doc, cur: doc.root}
	p.parse()
	return doc
}

func (d *tomlDoc) table(path ...string) map[string]any {
	if d == nil {
		return nil
	}
	cur := d.root
	for _, seg := range path {
		next, ok := cur[seg]
		if !ok {
			return nil
		}
		m, ok := next.(map[string]any)
		if !ok {
			return nil
		}
		cur = m
	}
	return cur
}

func (d *tomlDoc) arrayTable(name string) []map[string]any {
	if d == nil {
		return nil
	}
	return d.arrayTables[name]
}

func tomlString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func tomlBool(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	v, ok := m[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func tomlMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func tomlStrings(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	arr, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

type tomlParser struct {
	src string
	pos int
	doc *tomlDoc
	cur map[string]any
}

func (p *tomlParser) eof() bool { return p.pos >= len(p.src) }

func (p *tomlParser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

func (p *tomlParser) skipWS() {
	for !p.eof() {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' {
			p.pos++
		} else {
			break
		}
	}
}

func (p *tomlParser) skipWSAndComments() {
	for !p.eof() {
		c := p.src[p.pos]
		switch c {
		case ' ', '\t', '\r', '\n':
			p.pos++
		case '#':
			p.skipLine()
		default:
			return
		}
	}
}

func (p *tomlParser) skipLine() {
	for !p.eof() {
		c := p.src[p.pos]
		p.pos++
		if c == '\n' {
			return
		}
	}
}

func (p *tomlParser) parse() {
	for !p.eof() {
		p.skipWSAndComments()
		if p.eof() {
			break
		}
		if p.peek() == '[' {
			p.parseHeader()
			continue
		}
		keys := p.parseKeyPath()
		if len(keys) == 0 {
			p.skipLine()
			continue
		}
		p.skipWS()
		if p.eof() || p.peek() != '=' {
			p.skipLine()
			continue
		}
		p.pos++ // '='
		p.skipWS()
		val := p.parseValue()
		assignKeyPath(p.cur, keys, val)
		p.skipToLineEnd()
	}
}

func (p *tomlParser) skipToLineEnd() {
	for !p.eof() {
		c := p.src[p.pos]
		if c == '\n' {
			p.pos++
			return
		}
		if c == '#' {
			p.skipLine()
			return
		}
		if c == ' ' || c == '\t' || c == '\r' {
			p.pos++
			continue
		}
		// Unexpected trailing token; advance to next line to stay resilient.
		p.skipLine()
		return
	}
}

func (p *tomlParser) parseHeader() {
	p.pos++ // '['
	isArray := false
	if !p.eof() && p.peek() == '[' {
		isArray = true
		p.pos++
	}
	p.skipWS()
	keys := p.parseKeyPath()
	p.skipWS()
	if !p.eof() && p.peek() == ']' {
		p.pos++
	}
	if isArray && !p.eof() && p.peek() == ']' {
		p.pos++
	}
	p.skipToLineEnd()
	if len(keys) == 0 {
		return
	}
	if isArray {
		name := strings.Join(keys, ".")
		tbl := map[string]any{}
		p.doc.arrayTables[name] = append(p.doc.arrayTables[name], tbl)
		p.cur = tbl
		return
	}
	p.cur = ensureTablePath(p.doc.root, keys)
}

func ensureTablePath(root map[string]any, keys []string) map[string]any {
	cur := root
	for _, k := range keys {
		if existing, ok := cur[k]; ok {
			if m, ok := existing.(map[string]any); ok {
				cur = m
				continue
			}
		}
		next := map[string]any{}
		cur[k] = next
		cur = next
	}
	return cur
}

func assignKeyPath(tbl map[string]any, keys []string, val any) {
	if len(keys) == 0 {
		return
	}
	if len(keys) == 1 {
		tbl[keys[0]] = val
		return
	}
	sub := ensureTablePath(tbl, keys[:len(keys)-1])
	sub[keys[len(keys)-1]] = val
}

func (p *tomlParser) parseKeyPath() []string {
	var keys []string
	for !p.eof() {
		p.skipWS()
		k, ok := p.parseKeySegment()
		if !ok {
			break
		}
		keys = append(keys, k)
		p.skipWS()
		if !p.eof() && p.peek() == '.' {
			p.pos++
			continue
		}
		break
	}
	return keys
}

func (p *tomlParser) parseKeySegment() (string, bool) {
	if p.eof() {
		return "", false
	}
	c := p.peek()
	if c == '"' {
		return p.parseBasicString(), true
	}
	if c == '\'' {
		return p.parseLiteralString(), true
	}
	start := p.pos
	for !p.eof() {
		ch := p.src[p.pos]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			p.pos++
		} else {
			break
		}
	}
	if p.pos == start {
		return "", false
	}
	return p.src[start:p.pos], true
}

func (p *tomlParser) parseValue() any {
	p.skipWS()
	if p.eof() {
		return nil
	}
	switch p.peek() {
	case '"':
		if strings.HasPrefix(p.src[p.pos:], `"""`) {
			return p.parseMultilineBasicString()
		}
		return p.parseBasicString()
	case '\'':
		if strings.HasPrefix(p.src[p.pos:], `'''`) {
			return p.parseMultilineLiteralString()
		}
		return p.parseLiteralString()
	case '[':
		return p.parseArray()
	case '{':
		return p.parseInlineTable()
	default:
		return p.parseScalar()
	}
}

func (p *tomlParser) parseBasicString() string {
	p.pos++ // opening '"'
	var b strings.Builder
	for !p.eof() {
		c := p.src[p.pos]
		p.pos++
		if c == '"' {
			return b.String()
		}
		if c == '\\' && !p.eof() {
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte(esc)
			}
			continue
		}
		if c == '\n' {
			break
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (p *tomlParser) parseMultilineBasicString() string {
	p.pos += 3
	if !p.eof() && p.peek() == '\r' {
		p.pos++
	}
	if !p.eof() && p.peek() == '\n' {
		p.pos++
	}
	var b strings.Builder
	for !p.eof() {
		if strings.HasPrefix(p.src[p.pos:], `"""`) {
			p.pos += 3
			return b.String()
		}
		c := p.src[p.pos]
		p.pos++
		if c == '\\' && !p.eof() {
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte(esc)
			}
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (p *tomlParser) parseLiteralString() string {
	p.pos++ // opening '\''
	start := p.pos
	for !p.eof() {
		c := p.src[p.pos]
		if c == '\'' {
			s := p.src[start:p.pos]
			p.pos++
			return s
		}
		if c == '\n' {
			return p.src[start:p.pos]
		}
		p.pos++
	}
	return p.src[start:p.pos]
}

func (p *tomlParser) parseMultilineLiteralString() string {
	p.pos += 3
	if !p.eof() && p.peek() == '\r' {
		p.pos++
	}
	if !p.eof() && p.peek() == '\n' {
		p.pos++
	}
	start := p.pos
	for !p.eof() {
		if strings.HasPrefix(p.src[p.pos:], `'''`) {
			s := p.src[start:p.pos]
			p.pos += 3
			return s
		}
		p.pos++
	}
	return p.src[start:p.pos]
}

func (p *tomlParser) parseArray() []any {
	p.pos++ // '['
	var items []any
	for !p.eof() {
		p.skipWSAndComments()
		if p.eof() {
			break
		}
		if p.peek() == ']' {
			p.pos++
			break
		}
		v := p.parseValue()
		items = append(items, v)
		p.skipWSAndComments()
		if !p.eof() && p.peek() == ',' {
			p.pos++
			continue
		}
		if !p.eof() && p.peek() == ']' {
			p.pos++
			break
		}
		// Malformed array element; prevent infinite loop.
		if !p.eof() {
			p.pos++
		}
	}
	return items
}

func (p *tomlParser) parseInlineTable() map[string]any {
	p.pos++ // '{'
	tbl := map[string]any{}
	for !p.eof() {
		p.skipWSAndComments()
		if p.eof() {
			break
		}
		if p.peek() == '}' {
			p.pos++
			break
		}
		keys := p.parseKeyPath()
		if len(keys) == 0 {
			p.pos++
			continue
		}
		p.skipWS()
		if !p.eof() && p.peek() == '=' {
			p.pos++
			p.skipWS()
			val := p.parseValue()
			assignKeyPath(tbl, keys, val)
		}
		p.skipWSAndComments()
		if !p.eof() && p.peek() == ',' {
			p.pos++
			continue
		}
		if !p.eof() && p.peek() == '}' {
			p.pos++
			break
		}
	}
	return tbl
}

func (p *tomlParser) parseScalar() any {
	start := p.pos
	for !p.eof() {
		c := p.src[p.pos]
		if c == ',' || c == ']' || c == '}' || c == '#' || c == '\n' || c == '\r' {
			break
		}
		p.pos++
	}
	raw := strings.TrimSpace(p.src[start:p.pos])
	switch raw {
	case "true":
		return true
	case "false":
		return false
	}
	cleanNum := strings.ReplaceAll(raw, "_", "")
	if n, err := strconv.ParseInt(cleanNum, 0, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(cleanNum, 64); err == nil {
		return f
	}
	return raw
}
