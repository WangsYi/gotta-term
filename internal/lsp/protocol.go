package lsp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// DocumentURI is an alias for string representing an LSP document URI.
type DocumentURI = string

// PathToURI converts a filesystem path (Windows drive path, UNC path, or POSIX
// path) into a canonical RFC 8089 file:// URI (e.g. "file:///E:/work/main.go").
func PathToURI(path string) string {
	if path == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(path), "file://") {
		return path
	}

	// Normalize separators without altering UNC prefix detection.
	cleaned := strings.ReplaceAll(path, "\\", "/")
	isUNC := strings.HasPrefix(cleaned, "//") && !strings.HasPrefix(cleaned, "///")
	if isUNC {
		rest := strings.TrimPrefix(cleaned, "//")
		host, sharePath, _ := strings.Cut(rest, "/")
		return "file://" + host + "/" + encodeURIPath(sharePath, false)
	}

	// Clean path segments while keeping drive letters intact.
	if isWindowsDrivePath(cleaned) {
		drive := strings.ToUpper(cleaned[:1])
		tail := cleaned[2:]
		if tail == "" {
			tail = "/"
		} else if !strings.HasPrefix(tail, "/") {
			tail = "/" + tail
		}
		tail = cleanSlashPath(tail)
		return "file:///" + drive + ":" + encodeURIPath(tail, true)
	}

	if !strings.HasPrefix(cleaned, "/") {
		if abs, err := filepath.Abs(path); err == nil {
			return PathToURI(abs)
		}
		cleaned = "/" + cleaned
	}
	cleaned = cleanSlashPath(cleaned)
	return "file://" + encodeURIPath(cleaned, true)
}

// ParseURI parses a file:// URI into a local filesystem path, cleanly handling
// Windows drive letters (both "file:///E:/..." and "file:///e%3A/..."), UNC
// shares ("file://server/share/..."), and percent-encoded characters.
func ParseURI(uri string) (string, error) {
	if uri == "" {
		return "", nil
	}
	if !strings.Contains(uri, "://") {
		return filepath.Clean(uri), nil
	}
	u, err := url.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("lsp: invalid uri %q: %w", uri, err)
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return "", fmt.Errorf("lsp: unsupported uri scheme %q", u.Scheme)
	}

	// Decode path segment-by-segment; url.Parse already populates u.Path,
	// which unescapes %3A -> ':' and %20 -> ' '.
	p := u.Path
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		// UNC path: file://server/share/dir/file
		unc := "//" + u.Host + p
		if runtime.GOOS == "windows" {
			return strings.ReplaceAll(unc, "/", "\\"), nil
		}
		return unc, nil
	}

	// Strip leading '/' before Windows drive letter: "/E:/foo" -> "E:/foo"
	if len(p) >= 3 && p[0] == '/' && isASCIILetter(p[1]) && p[2] == ':' {
		p = strings.ToUpper(p[1:2]) + p[2:]
		if runtime.GOOS == "windows" {
			return filepath.Clean(strings.ReplaceAll(p, "/", "\\")), nil
		}
		return cleanSlashPath(p), nil
	}
	// Handle rare "file://E:/foo" where url.Parse placed "E:" in Host.
	if len(u.Host) == 2 && isASCIILetter(u.Host[0]) && u.Host[1] == ':' {
		p = strings.ToUpper(u.Host[:1]) + ":" + p
		if runtime.GOOS == "windows" {
			return filepath.Clean(strings.ReplaceAll(p, "/", "\\")), nil
		}
		return cleanSlashPath(p), nil
	}

	if runtime.GOOS == "windows" {
		return filepath.FromSlash(p), nil
	}
	return cleanSlashPath(p), nil
}

// URIToPath converts a file:// URI to a local filesystem path, falling back to
// the original string if parsing fails.
func URIToPath(uri string) string {
	p, err := ParseURI(uri)
	if err != nil {
		return uri
	}
	return p
}

// NormalizeURI returns a canonical representation of a file URI for reliable
// map lookups (especially across Windows servers that vary drive-letter case or
// percent-encode ':').
func NormalizeURI(uri string) string {
	p, err := ParseURI(uri)
	if err != nil || p == "" {
		return uri
	}
	canon := PathToURI(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(canon)
	}
	return canon
}

// NormalizePath returns a canonical filesystem key for map lookups.
func NormalizePath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDrivePath(s string) bool {
	return len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':'
}

func cleanSlashPath(p string) string {
	if p == "" {
		return ""
	}
	// Preserve Windows drive prefix if present.
	drive := ""
	if isWindowsDrivePath(p) {
		drive = p[:2]
		p = p[2:]
	}
	leading := strings.HasPrefix(p, "/")
	parts := strings.Split(p, "/")
	stack := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(stack) > 0 && stack[len(stack)-1] != ".." {
				stack = stack[:len(stack)-1]
			} else if !leading {
				stack = append(stack, "..")
			}
			continue
		}
		stack = append(stack, part)
	}
	res := strings.Join(stack, "/")
	if leading {
		res = "/" + res
	}
	return drive + res
}

func encodeURIPath(p string, leadingSlash bool) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		if seg == "" {
			continue
		}
		parts[i] = encodeURISegment(seg)
	}
	res := strings.Join(parts, "/")
	if leadingSlash && !strings.HasPrefix(res, "/") {
		res = "/" + res
	}
	return res
}

func encodeURISegment(seg string) string {
	var b strings.Builder
	b.Grow(len(seg))
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if isURIUnreserved(c) || c == ':' || c == '@' || c == '&' || c == '=' || c == '+' || c == '$' || c == ',' || c == ';' || c == '!' || c == '\'' || c == '(' || c == ')' || c == '*' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isURIUnreserved(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

// ---------------------------------------------------------------------------
// Core LSP 3.17 Position / Range / Location / Document types
// ---------------------------------------------------------------------------

// Position is a zero-based line and UTF-16 character offset in a text document.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Compare returns -1 if p < other, 0 if equal, +1 if p > other.
func (p Position) Compare(other Position) int {
	if p.Line != other.Line {
		if p.Line < other.Line {
			return -1
		}
		return 1
	}
	if p.Character != other.Character {
		if p.Character < other.Character {
			return -1
		}
		return 1
	}
	return 0
}

// Range is a half-open [Start, End) span in a text document.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Location is a range inside a document identified by URI.
type Location struct {
	URI   DocumentURI `json:"uri"`
	Range Range       `json:"range"`
}

// LocationLink represents a link between a source range and a target location.
type LocationLink struct {
	OriginSelectionRange *Range      `json:"originSelectionRange,omitempty"`
	TargetURI            DocumentURI `json:"targetUri"`
	TargetRange          Range       `json:"targetRange"`
	TargetSelectionRange Range       `json:"targetSelectionRange"`
}

// TextDocumentIdentifier identifies a text document by URI.
type TextDocumentIdentifier struct {
	URI DocumentURI `json:"uri"`
}

// VersionedTextDocumentIdentifier identifies a specific version of a document.
type VersionedTextDocumentIdentifier struct {
	URI     DocumentURI `json:"uri"`
	Version int         `json:"version"`
}

// OptionalVersionedTextDocumentIdentifier identifies a document with an optional version.
type OptionalVersionedTextDocumentIdentifier struct {
	URI     DocumentURI `json:"uri"`
	Version *int        `json:"version"`
}

// TextDocumentItem transfers a text document from client to server on didOpen.
type TextDocumentItem struct {
	URI        DocumentURI `json:"uri"`
	LanguageID string      `json:"languageId"`
	Version    int         `json:"version"`
	Text       string      `json:"text"`
}

// TextDocumentPositionParams specifies a document and cursor position.
type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

// TextDocumentContentChangeEvent describes a full or incremental change.
type TextDocumentContentChangeEvent struct {
	Range       *Range `json:"range,omitempty"`
	RangeLength *int   `json:"rangeLength,omitempty"`
	Text        string `json:"text"`
}

// DidOpenTextDocumentParams is sent for textDocument/didOpen.
type DidOpenTextDocumentParams struct {
	TextDocument TextDocumentItem `json:"textDocument"`
}

// DidChangeTextDocumentParams is sent for textDocument/didChange.
type DidChangeTextDocumentParams struct {
	TextDocument   VersionedTextDocumentIdentifier  `json:"textDocument"`
	ContentChanges []TextDocumentContentChangeEvent `json:"contentChanges"`
}

// DidSaveTextDocumentParams is sent for textDocument/didSave.
type DidSaveTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Text         *string                `json:"text,omitempty"`
}

// DidCloseTextDocumentParams is sent for textDocument/didClose.
type DidCloseTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// ---------------------------------------------------------------------------
// Markup, TextEdit, WorkspaceEdit, Command
// ---------------------------------------------------------------------------

const (
	MarkupPlainText = "plaintext"
	MarkupMarkdown  = "markdown"
)

// MarkupContent is a string formatted as plaintext or markdown.
type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// TextEdit is a textual replacement applied to a document range.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// TextDocumentEdit applies a sequence of TextEdits to one document.
type TextDocumentEdit struct {
	TextDocument OptionalVersionedTextDocumentIdentifier `json:"textDocument"`
	Edits        []TextEdit                              `json:"edits"`
}

// CreateFileOptions configures a CreateFile resource operation.
type CreateFileOptions struct {
	Overwrite      bool `json:"overwrite,omitempty"`
	IgnoreIfExists bool `json:"ignoreIfExists,omitempty"`
}

// CreateFile is a resource creation operation inside WorkspaceEdit.DocumentChanges.
type CreateFile struct {
	Kind    string             `json:"kind"` // "create"
	URI     DocumentURI        `json:"uri"`
	Options *CreateFileOptions `json:"options,omitempty"`
}

// RenameFileOptions configures a RenameFile resource operation.
type RenameFileOptions struct {
	Overwrite      bool `json:"overwrite,omitempty"`
	IgnoreIfExists bool `json:"ignoreIfExists,omitempty"`
}

// RenameFile is a resource rename operation inside WorkspaceEdit.DocumentChanges.
type RenameFile struct {
	Kind    string             `json:"kind"` // "rename"
	OldURI  DocumentURI        `json:"oldUri"`
	NewURI  DocumentURI        `json:"newUri"`
	Options *RenameFileOptions `json:"options,omitempty"`
}

// DeleteFileOptions configures a DeleteFile resource operation.
type DeleteFileOptions struct {
	Recursive         bool `json:"recursive,omitempty"`
	IgnoreIfNotExists bool `json:"ignoreIfNotExists,omitempty"`
}

// DeleteFile is a resource deletion operation inside WorkspaceEdit.DocumentChanges.
type DeleteFile struct {
	Kind    string             `json:"kind"` // "delete"
	URI     DocumentURI        `json:"uri"`
	Options *DeleteFileOptions `json:"options,omitempty"`
}

// DocumentChange represents one entry of WorkspaceEdit.DocumentChanges:
// either a TextDocumentEdit or a resource operation (CreateFile/RenameFile/DeleteFile).
type DocumentChange struct {
	TextDocumentEdit *TextDocumentEdit
	CreateFile       *CreateFile
	RenameFile       *RenameFile
	DeleteFile       *DeleteFile
}

// UnmarshalJSON decodes any of the four LSP DocumentChange union members.
func (dc *DocumentChange) UnmarshalJSON(data []byte) error {
	var probe struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	switch probe.Kind {
	case "create":
		var cf CreateFile
		if err := json.Unmarshal(data, &cf); err != nil {
			return err
		}
		dc.CreateFile = &cf
	case "rename":
		var rf RenameFile
		if err := json.Unmarshal(data, &rf); err != nil {
			return err
		}
		dc.RenameFile = &rf
	case "delete":
		var df DeleteFile
		if err := json.Unmarshal(data, &df); err != nil {
			return err
		}
		dc.DeleteFile = &df
	default:
		var tde TextDocumentEdit
		if err := json.Unmarshal(data, &tde); err != nil {
			return err
		}
		dc.TextDocumentEdit = &tde
	}
	return nil
}

// MarshalJSON encodes the populated DocumentChange variant.
func (dc DocumentChange) MarshalJSON() ([]byte, error) {
	switch {
	case dc.TextDocumentEdit != nil:
		return json.Marshal(dc.TextDocumentEdit)
	case dc.CreateFile != nil:
		cf := *dc.CreateFile
		if cf.Kind == "" {
			cf.Kind = "create"
		}
		return json.Marshal(cf)
	case dc.RenameFile != nil:
		rf := *dc.RenameFile
		if rf.Kind == "" {
			rf.Kind = "rename"
		}
		return json.Marshal(rf)
	case dc.DeleteFile != nil:
		df := *dc.DeleteFile
		if df.Kind == "" {
			df.Kind = "delete"
		}
		return json.Marshal(df)
	default:
		return []byte("null"), nil
	}
}

// WorkspaceEdit describes edits across multiple workspace files.
type WorkspaceEdit struct {
	Changes         map[DocumentURI][]TextEdit `json:"changes,omitempty"`
	DocumentChanges []DocumentChange           `json:"documentChanges,omitempty"`
}

// Command represents a reference to a server- or client-executable command.
type Command struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments,omitempty"`
}

// ExecuteCommandParams is sent for workspace/executeCommand.
type ExecuteCommandParams struct {
	Command   string `json:"command"`
	Arguments []any  `json:"arguments,omitempty"`
}

// ---------------------------------------------------------------------------
// Diagnostics (Push & LSP 3.17 Pull)
// ---------------------------------------------------------------------------

// DiagnosticSeverity classifies a diagnostic message.
type DiagnosticSeverity int

const (
	SeverityError       DiagnosticSeverity = 1
	SeverityWarning     DiagnosticSeverity = 2
	SeverityInformation DiagnosticSeverity = 3
	SeverityHint        DiagnosticSeverity = 4
)

func (s DiagnosticSeverity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityInformation:
		return "info"
	case SeverityHint:
		return "hint"
	default:
		return "unknown"
	}
}

// DiagnosticTag adds extra metadata to a diagnostic.
type DiagnosticTag int

const (
	DiagTagUnnecessary DiagnosticTag = 1
	DiagTagDeprecated  DiagnosticTag = 2
)

// CodeDescription links a diagnostic code to documentation.
type CodeDescription struct {
	Href string `json:"href"`
}

// DiagnosticRelatedInformation links a diagnostic to a related code location.
type DiagnosticRelatedInformation struct {
	Location Location `json:"location"`
	Message  string   `json:"message"`
}

// Diagnostic represents a compiler error, warning, or hint.
type Diagnostic struct {
	Range              Range                          `json:"range"`
	Severity           DiagnosticSeverity             `json:"severity,omitempty"`
	Code               any                            `json:"code,omitempty"`
	CodeDescription    *CodeDescription               `json:"codeDescription,omitempty"`
	Source             string                         `json:"source,omitempty"`
	Message            string                         `json:"message"`
	Tags               []DiagnosticTag                `json:"tags,omitempty"`
	RelatedInformation []DiagnosticRelatedInformation `json:"relatedInformation,omitempty"`
	Data               json.RawMessage                `json:"data,omitempty"`
}

// CodeString formats Code (which LSP allows as string or number) cleanly.
func (d Diagnostic) CodeString() string {
	switch v := d.Code.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprint(v)
	}
}

// PublishDiagnosticsParams is received on textDocument/publishDiagnostics.
type PublishDiagnosticsParams struct {
	URI         DocumentURI  `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// DocumentDiagnosticParams is sent for LSP 3.17 textDocument/diagnostic (pull).
type DocumentDiagnosticParams struct {
	TextDocument     TextDocumentIdentifier `json:"textDocument"`
	Identifier       string                 `json:"identifier,omitempty"`
	PreviousResultID string                 `json:"previousResultId,omitempty"`
}

const (
	DiagnosticReportFull      = "full"
	DiagnosticReportUnchanged = "unchanged"
)

// DocumentDiagnosticReport is returned by LSP 3.17 textDocument/diagnostic.
type DocumentDiagnosticReport struct {
	Kind             string                              `json:"kind"` // "full" or "unchanged"
	ResultID         string                              `json:"resultId,omitempty"`
	Items            []Diagnostic                        `json:"items,omitempty"`
	RelatedDocuments map[string]DocumentDiagnosticReport `json:"relatedDocuments,omitempty"`
}

// ---------------------------------------------------------------------------
// Completion
// ---------------------------------------------------------------------------

// CompletionTriggerKind explains how completion was invoked.
type CompletionTriggerKind int

const (
	TriggerInvoked          CompletionTriggerKind = 1
	TriggerTriggerCharacter CompletionTriggerKind = 2
	TriggerIncomplete       CompletionTriggerKind = 3
)

// CompletionContext carries trigger details for textDocument/completion.
type CompletionContext struct {
	TriggerKind      CompletionTriggerKind `json:"triggerKind"`
	TriggerCharacter string                `json:"triggerCharacter,omitempty"`
}

// CompletionParams is sent for textDocument/completion.
type CompletionParams struct {
	TextDocumentPositionParams
	Context *CompletionContext `json:"context,omitempty"`
}

// InsertTextFormat indicates whether InsertText / TextEdit.NewText is plain text or a snippet.
type InsertTextFormat int

const (
	InsertTextFormatPlainText InsertTextFormat = 1
	InsertTextFormatSnippet   InsertTextFormat = 2
)

// CompletionItemKind identifies the kind of completion entry.
type CompletionItemKind int

const (
	CompletionKindText          CompletionItemKind = 1
	CompletionKindMethod        CompletionItemKind = 2
	CompletionKindFunction      CompletionItemKind = 3
	CompletionKindConstructor   CompletionItemKind = 4
	CompletionKindField         CompletionItemKind = 5
	CompletionKindVariable      CompletionItemKind = 6
	CompletionKindClass         CompletionItemKind = 7
	CompletionKindInterface     CompletionItemKind = 8
	CompletionKindModule        CompletionItemKind = 9
	CompletionKindProperty      CompletionItemKind = 10
	CompletionKindUnit          CompletionItemKind = 11
	CompletionKindValue         CompletionItemKind = 12
	CompletionKindEnum          CompletionItemKind = 13
	CompletionKindKeyword       CompletionItemKind = 14
	CompletionKindSnippet       CompletionItemKind = 15
	CompletionKindColor         CompletionItemKind = 16
	CompletionKindFile          CompletionItemKind = 17
	CompletionKindReference     CompletionItemKind = 18
	CompletionKindFolder        CompletionItemKind = 19
	CompletionKindEnumMember    CompletionItemKind = 20
	CompletionKindConstant      CompletionItemKind = 21
	CompletionKindStruct        CompletionItemKind = 22
	CompletionKindEvent         CompletionItemKind = 23
	CompletionKindOperator      CompletionItemKind = 24
	CompletionKindTypeParameter CompletionItemKind = 25
)

// CompletionItemLabelDetails provides optional extra label metadata.
type CompletionItemLabelDetails struct {
	Detail      string `json:"detail,omitempty"`
	Description string `json:"description,omitempty"`
}

// CompletionItem is one suggestion in a CompletionList.
type CompletionItem struct {
	Label               string                      `json:"label"`
	LabelDetails        *CompletionItemLabelDetails `json:"labelDetails,omitempty"`
	Kind                CompletionItemKind          `json:"kind,omitempty"`
	Tags                []int                       `json:"tags,omitempty"`
	Detail              string                      `json:"detail,omitempty"`
	Documentation       any                         `json:"documentation,omitempty"`
	Deprecated          bool                        `json:"deprecated,omitempty"`
	Preselect           bool                        `json:"preselect,omitempty"`
	SortText            string                      `json:"sortText,omitempty"`
	FilterText          string                      `json:"filterText,omitempty"`
	InsertText          string                      `json:"insertText,omitempty"`
	InsertTextFormat    InsertTextFormat            `json:"insertTextFormat,omitempty"`
	TextEdit            *TextEdit                   `json:"textEdit,omitempty"`
	AdditionalTextEdits []TextEdit                  `json:"additionalTextEdits,omitempty"`
	CommitCharacters    []string                    `json:"commitCharacters,omitempty"`
	Command             *Command                    `json:"command,omitempty"`
	Data                json.RawMessage             `json:"data,omitempty"`
}

// DocumentationText extracts plain or markdown text from Documentation (which
// LSP allows as string or MarkupContent).
func (ci CompletionItem) DocumentationText() string {
	return extractMarkupOrString(ci.Documentation)
}

// CompletionList is returned by textDocument/completion.
type CompletionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []CompletionItem `json:"items"`
}

// ---------------------------------------------------------------------------
// Hover
// ---------------------------------------------------------------------------

// Hover is returned by textDocument/hover. Contents is normalized to
// MarkupContent regardless of whether the server sent MarkupContent,
// MarkedString, or []MarkedString.
type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
}

// UnmarshalJSON normalizes all LSP Hover.contents wire shapes into MarkupContent.
func (h *Hover) UnmarshalJSON(data []byte) error {
	var raw struct {
		Contents json.RawMessage `json:"contents"`
		Range    *Range          `json:"range,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	h.Range = raw.Range
	h.Contents = parseHoverContents(raw.Contents)
	return nil
}

func parseHoverContents(raw json.RawMessage) MarkupContent {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return MarkupContent{}
	}
	// Case 1: plain string (MarkedString)
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return MarkupContent{Kind: MarkupMarkdown, Value: s}
		}
	}
	// Case 2: array of MarkedString
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err == nil {
			parts := make([]string, 0, len(items))
			for _, it := range items {
				mc := parseHoverContents(it)
				if strings.TrimSpace(mc.Value) != "" {
					parts = append(parts, mc.Value)
				}
			}
			return MarkupContent{Kind: MarkupMarkdown, Value: strings.Join(parts, "\n\n")}
		}
	}
	// Case 3: MarkupContent {kind, value} or MarkedString {language, value}
	if trimmed[0] == '{' {
		var obj struct {
			Kind     string `json:"kind"`
			Language string `json:"language"`
			Value    string `json:"value"`
		}
		if err := json.Unmarshal(raw, &obj); err == nil {
			if obj.Kind != "" {
				return MarkupContent{Kind: obj.Kind, Value: obj.Value}
			}
			if obj.Language != "" {
				return MarkupContent{
					Kind:  MarkupMarkdown,
					Value: "```" + obj.Language + "\n" + obj.Value + "\n```",
				}
			}
			return MarkupContent{Kind: MarkupPlainText, Value: obj.Value}
		}
	}
	return MarkupContent{}
}

func extractMarkupOrString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case MarkupContent:
		return x.Value
	case *MarkupContent:
		if x == nil {
			return ""
		}
		return x.Value
	case map[string]any:
		if val, ok := x["value"].(string); ok {
			return val
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Symbols
// ---------------------------------------------------------------------------

// SymbolKind classifies a document or workspace symbol.
type SymbolKind int

const (
	SymbolFile          SymbolKind = 1
	SymbolModule        SymbolKind = 2
	SymbolNamespace     SymbolKind = 3
	SymbolPackage       SymbolKind = 4
	SymbolClass         SymbolKind = 5
	SymbolMethod        SymbolKind = 6
	SymbolProperty      SymbolKind = 7
	SymbolField         SymbolKind = 8
	SymbolConstructor   SymbolKind = 9
	SymbolEnum          SymbolKind = 10
	SymbolInterface     SymbolKind = 11
	SymbolFunction      SymbolKind = 12
	SymbolVariable      SymbolKind = 13
	SymbolConstant      SymbolKind = 14
	SymbolString        SymbolKind = 15
	SymbolNumber        SymbolKind = 16
	SymbolBoolean       SymbolKind = 17
	SymbolArray         SymbolKind = 18
	SymbolObject        SymbolKind = 19
	SymbolKey           SymbolKind = 20
	SymbolNull          SymbolKind = 21
	SymbolEnumMember    SymbolKind = 22
	SymbolStruct        SymbolKind = 23
	SymbolEvent         SymbolKind = 24
	SymbolOperator      SymbolKind = 25
	SymbolTypeParameter SymbolKind = 26
)

func (k SymbolKind) String() string {
	names := [...]string{
		"", "File", "Module", "Namespace", "Package", "Class", "Method",
		"Property", "Field", "Constructor", "Enum", "Interface", "Function",
		"Variable", "Constant", "String", "Number", "Boolean", "Array",
		"Object", "Key", "Null", "EnumMember", "Struct", "Event",
		"Operator", "TypeParameter",
	}
	if int(k) >= 1 && int(k) < len(names) {
		return names[k]
	}
	return "Symbol"
}

// DocumentSymbol is a hierarchical symbol inside a text document.
type DocumentSymbol struct {
	Name           string           `json:"name"`
	Detail         string           `json:"detail,omitempty"`
	Kind           SymbolKind       `json:"kind"`
	Tags           []int            `json:"tags,omitempty"`
	Deprecated     bool             `json:"deprecated,omitempty"`
	Range          Range            `json:"range"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []DocumentSymbol `json:"children,omitempty"`
}

// SymbolInformation is a flat symbol entry (returned by workspace/symbol or
// legacy textDocument/documentSymbol servers).
type SymbolInformation struct {
	Name          string     `json:"name"`
	Kind          SymbolKind `json:"kind"`
	Tags          []int      `json:"tags,omitempty"`
	Deprecated    bool       `json:"deprecated,omitempty"`
	Location      Location   `json:"location"`
	ContainerName string     `json:"containerName,omitempty"`
}

// DocumentSymbolParams is sent for textDocument/documentSymbol.
type DocumentSymbolParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// WorkspaceSymbolParams is sent for workspace/symbol.
type WorkspaceSymbolParams struct {
	Query string `json:"query"`
}

// ---------------------------------------------------------------------------
// SignatureHelp, References, Rename
// ---------------------------------------------------------------------------

// SignatureHelpTriggerKind explains how signature help was triggered.
type SignatureHelpTriggerKind int

const (
	SignatureTriggerInvoked          SignatureHelpTriggerKind = 1
	SignatureTriggerTriggerCharacter SignatureHelpTriggerKind = 2
	SignatureTriggerContentChange    SignatureHelpTriggerKind = 3
)

// SignatureHelpContext carries trigger details for textDocument/signatureHelp.
type SignatureHelpContext struct {
	TriggerKind         SignatureHelpTriggerKind `json:"triggerKind"`
	TriggerCharacter    string                   `json:"triggerCharacter,omitempty"`
	IsRetrigger         bool                     `json:"isRetrigger"`
	ActiveSignatureHelp *SignatureHelp           `json:"activeSignatureHelp,omitempty"`
}

// SignatureHelpParams is sent for textDocument/signatureHelp.
type SignatureHelpParams struct {
	TextDocumentPositionParams
	Context *SignatureHelpContext `json:"context,omitempty"`
}

// ParameterInformation represents one parameter of a callable signature.
type ParameterInformation struct {
	Label         any `json:"label"` // string or [uint, uint]
	Documentation any `json:"documentation,omitempty"`
}

// DocumentationText extracts plain/markdown documentation text.
func (p ParameterInformation) DocumentationText() string {
	return extractMarkupOrString(p.Documentation)
}

// SignatureInformation represents one callable overload signature.
type SignatureInformation struct {
	Label           string                 `json:"label"`
	Documentation   any                    `json:"documentation,omitempty"`
	Parameters      []ParameterInformation `json:"parameters,omitempty"`
	ActiveParameter *int                   `json:"activeParameter,omitempty"`
}

// DocumentationText extracts plain/markdown documentation text.
func (s SignatureInformation) DocumentationText() string {
	return extractMarkupOrString(s.Documentation)
}

// SignatureHelp is returned by textDocument/signatureHelp.
type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature,omitempty"`
	ActiveParameter int                    `json:"activeParameter,omitempty"`
}

// ReferenceContext configures textDocument/references.
type ReferenceContext struct {
	IncludeDeclaration bool `json:"includeDeclaration"`
}

// ReferenceParams is sent for textDocument/references.
type ReferenceParams struct {
	TextDocumentPositionParams
	Context ReferenceContext `json:"context"`
}

// PrepareRenameResult normalizes all LSP prepareRename return shapes.
type PrepareRenameResult struct {
	Range           Range  `json:"range"`
	Placeholder     string `json:"placeholder,omitempty"`
	DefaultBehavior bool   `json:"defaultBehavior,omitempty"`
}

// RenameParams is sent for textDocument/rename.
type RenameParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
	NewName      string                 `json:"newName"`
}

// ---------------------------------------------------------------------------
// CodeAction, Formatting, InlayHint, FoldingRange
// ---------------------------------------------------------------------------

const (
	CodeActionQuickFix              = "quickfix"
	CodeActionRefactor              = "refactor"
	CodeActionRefactorExtract       = "refactor.extract"
	CodeActionRefactorInline        = "refactor.inline"
	CodeActionRefactorRewrite       = "refactor.rewrite"
	CodeActionSource                = "source"
	CodeActionSourceOrganizeImports = "source.organizeImports"
	CodeActionSourceFixAll          = "source.fixAll"
)

// CodeActionContext carries diagnostics and filter kinds for code actions.
type CodeActionContext struct {
	Diagnostics []Diagnostic `json:"diagnostics"`
	Only        []string     `json:"only,omitempty"`
	TriggerKind int          `json:"triggerKind,omitempty"`
}

// CodeActionParams is sent for textDocument/codeAction.
type CodeActionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Range        Range                  `json:"range"`
	Context      CodeActionContext      `json:"context"`
}

// CodeActionDisabled explains why a code action is currently disabled.
type CodeActionDisabled struct {
	Reason string `json:"reason"`
}

// CodeAction represents a quick fix or refactoring action.
type CodeAction struct {
	Title       string              `json:"title"`
	Kind        string              `json:"kind,omitempty"`
	Diagnostics []Diagnostic        `json:"diagnostics,omitempty"`
	IsPreferred bool                `json:"isPreferred,omitempty"`
	Disabled    *CodeActionDisabled `json:"disabled,omitempty"`
	Edit        *WorkspaceEdit      `json:"edit,omitempty"`
	Command     *Command            `json:"command,omitempty"`
	Data        json.RawMessage     `json:"data,omitempty"`
}

// FormattingOptions configures document formatting requests.
type FormattingOptions struct {
	TabSize                int  `json:"tabSize"`
	InsertSpaces           bool `json:"insertSpaces"`
	TrimTrailingWhitespace bool `json:"trimTrailingWhitespace,omitempty"`
	InsertFinalNewline     bool `json:"insertFinalNewline,omitempty"`
	TrimFinalNewlines      bool `json:"trimFinalNewlines,omitempty"`
}

// DocumentFormattingParams is sent for textDocument/formatting.
type DocumentFormattingParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Options      FormattingOptions      `json:"options"`
}

// DocumentRangeFormattingParams is sent for textDocument/rangeFormatting.
type DocumentRangeFormattingParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Range        Range                  `json:"range"`
	Options      FormattingOptions      `json:"options"`
}

// InlayHintKind classifies an inlay hint.
type InlayHintKind int

const (
	InlayHintType      InlayHintKind = 1
	InlayHintParameter InlayHintKind = 2
)

// InlayHintLabelPart is one segment of a structured inlay hint label.
type InlayHintLabelPart struct {
	Value    string    `json:"value"`
	Tooltip  any       `json:"tooltip,omitempty"`
	Location *Location `json:"location,omitempty"`
	Command  *Command  `json:"command,omitempty"`
}

// InlayHint represents an inline type or parameter annotation.
type InlayHint struct {
	Position     Position        `json:"position"`
	Label        any             `json:"label"` // string or []InlayHintLabelPart
	Kind         InlayHintKind   `json:"kind,omitempty"`
	TextEdits    []TextEdit      `json:"textEdits,omitempty"`
	Tooltip      any             `json:"tooltip,omitempty"`
	PaddingLeft  bool            `json:"paddingLeft,omitempty"`
	PaddingRight bool            `json:"paddingRight,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}

// LabelText flattens InlayHint.Label (whether string or []InlayHintLabelPart)
// into a displayable string.
func (ih InlayHint) LabelText() string {
	switch v := ih.Label.(type) {
	case string:
		return v
	case []InlayHintLabelPart:
		var b strings.Builder
		for _, p := range v {
			b.WriteString(p.Value)
		}
		return b.String()
	case []any:
		var b strings.Builder
		for _, elem := range v {
			if m, ok := elem.(map[string]any); ok {
				if val, ok := m["value"].(string); ok {
					b.WriteString(val)
				}
			}
		}
		return b.String()
	}
	return ""
}

// InlayHintParams is sent for textDocument/inlayHint.
type InlayHintParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Range        Range                  `json:"range"`
}

// FoldingRange represents a collapsible region in a document.
type FoldingRange struct {
	StartLine      int    `json:"startLine"`
	StartCharacter *int   `json:"startCharacter,omitempty"`
	EndLine        int    `json:"endLine"`
	EndCharacter   *int   `json:"endCharacter,omitempty"`
	Kind           string `json:"kind,omitempty"` // "comment", "imports", "region"
	CollapsedText  string `json:"collapsedText,omitempty"`
}

// FoldingRangeParams is sent for textDocument/foldingRange.
type FoldingRangeParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

// ---------------------------------------------------------------------------
// Workspace, Window, Progress, Registration
// ---------------------------------------------------------------------------

// FileChangeType classifies a watched-file event.
type FileChangeType int

const (
	FileCreated FileChangeType = 1
	FileChanged FileChangeType = 2
	FileDeleted FileChangeType = 3
)

// FileEvent represents a filesystem change notification.
type FileEvent struct {
	URI  DocumentURI    `json:"uri"`
	Type FileChangeType `json:"type"`
}

// DidChangeWatchedFilesParams is sent for workspace/didChangeWatchedFiles.
type DidChangeWatchedFilesParams struct {
	Changes []FileEvent `json:"changes"`
}

// DidChangeConfigurationParams is sent for workspace/didChangeConfiguration.
type DidChangeConfigurationParams struct {
	Settings any `json:"settings"`
}

// WorkspaceFolder identifies a root folder in a workspace.
type WorkspaceFolder struct {
	URI  DocumentURI `json:"uri"`
	Name string      `json:"name"`
}

// MessageType classifies window/showMessage and window/logMessage levels.
type MessageType int

const (
	MessageError   MessageType = 1
	MessageWarning MessageType = 2
	MessageInfo    MessageType = 3
	MessageLog     MessageType = 4
)

func (m MessageType) String() string {
	switch m {
	case MessageError:
		return "error"
	case MessageWarning:
		return "warning"
	case MessageInfo:
		return "info"
	case MessageLog:
		return "log"
	default:
		return "log"
	}
}

// ShowMessageParams is received on window/showMessage.
type ShowMessageParams struct {
	Type    MessageType `json:"type"`
	Message string      `json:"message"`
}

// LogMessageParams is received on window/logMessage.
type LogMessageParams struct {
	Type    MessageType `json:"type"`
	Message string      `json:"message"`
}

// WorkDoneProgressCreateParams is received on window/workDoneProgress/create.
type WorkDoneProgressCreateParams struct {
	Token any `json:"token"`
}

// ProgressParams is received on $/progress.
type ProgressParams struct {
	Token any             `json:"token"`
	Value json.RawMessage `json:"value"`
}

// WorkDoneProgressValue decodes $/progress begin/report/end payloads.
type WorkDoneProgressValue struct {
	Kind        string `json:"kind"` // "begin", "report", "end"
	Title       string `json:"title,omitempty"`
	Cancellable *bool  `json:"cancellable,omitempty"`
	Message     string `json:"message,omitempty"`
	Percentage  *int   `json:"percentage,omitempty"`
}

// Registration describes a dynamically registered server capability.
type Registration struct {
	ID              string          `json:"id"`
	Method          string          `json:"method"`
	RegisterOptions json.RawMessage `json:"registerOptions,omitempty"`
}

// RegistrationParams is received on client/registerCapability.
type RegistrationParams struct {
	Registrations []Registration `json:"registrations"`
}

// Unregistration removes a previously registered server capability.
type Unregistration struct {
	ID     string `json:"id"`
	Method string `json:"method"`
}

// UnregistrationParams is received on client/unregisterCapability.
type UnregistrationParams struct {
	Unregistrations []Unregistration `json:"unregisterations"`
}

// ConfigurationItem requests a configuration section in workspace/configuration.
type ConfigurationItem struct {
	ScopeURI DocumentURI `json:"scopeUri,omitempty"`
	Section  string      `json:"section,omitempty"`
}

// ConfigurationParams is received on workspace/configuration.
type ConfigurationParams struct {
	Items []ConfigurationItem `json:"items"`
}

// ApplyWorkspaceEditParams is received on workspace/applyEdit.
type ApplyWorkspaceEditParams struct {
	Label string        `json:"label,omitempty"`
	Edit  WorkspaceEdit `json:"edit"`
}

// ApplyWorkspaceEditResult is returned for workspace/applyEdit.
type ApplyWorkspaceEditResult struct {
	Applied       bool   `json:"applied"`
	FailureReason string `json:"failureReason,omitempty"`
}

// ---------------------------------------------------------------------------
// Initialization & Server Capabilities
// ---------------------------------------------------------------------------

// TextDocumentSyncKind indicates how the server wants document changes synced.
type TextDocumentSyncKind int

const (
	SyncNone        TextDocumentSyncKind = 0
	SyncFull        TextDocumentSyncKind = 1
	SyncIncremental TextDocumentSyncKind = 2
)

// SaveOptions configures textDocument/didSave inclusion.
type SaveOptions struct {
	IncludeText bool `json:"includeText,omitempty"`
}

// TextDocumentSyncOptions normalizes either an integer TextDocumentSyncKind or
// an LSP TextDocumentSyncOptions object.
type TextDocumentSyncOptions struct {
	OpenClose bool                 `json:"openClose,omitempty"`
	Change    TextDocumentSyncKind `json:"change,omitempty"`
	Save      *SaveOptions         `json:"save,omitempty"`
}

// UnmarshalJSON accepts either a TextDocumentSyncKind integer or an object.
func (o *TextDocumentSyncOptions) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if trimmed[0] >= '0' && trimmed[0] <= '9' {
		var kind TextDocumentSyncKind
		if err := json.Unmarshal(data, &kind); err != nil {
			return err
		}
		o.OpenClose = kind != SyncNone
		o.Change = kind
		return nil
	}
	var raw struct {
		OpenClose bool                 `json:"openClose"`
		Change    TextDocumentSyncKind `json:"change"`
		Save      json.RawMessage      `json:"save"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	o.OpenClose = raw.OpenClose
	o.Change = raw.Change
	if len(raw.Save) > 0 {
		st := strings.TrimSpace(string(raw.Save))
		if st == "true" {
			o.Save = &SaveOptions{}
		} else if len(st) > 0 && st[0] == '{' {
			var so SaveOptions
			if err := json.Unmarshal(raw.Save, &so); err == nil {
				o.Save = &so
			}
		}
	}
	return nil
}

// CapabilityFlag decodes LSP capabilities that may be either boolean or an
// options object.
type CapabilityFlag struct {
	Enabled bool
	Raw     json.RawMessage
}

// UnmarshalJSON accepts bool or JSON object.
func (c *CapabilityFlag) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || trimmed == "false" {
		c.Enabled = false
		c.Raw = nil
		return nil
	}
	if trimmed == "true" {
		c.Enabled = true
		c.Raw = append([]byte(nil), data...)
		return nil
	}
	if trimmed[0] == '{' {
		c.Enabled = true
		c.Raw = append([]byte(nil), data...)
		return nil
	}
	return nil
}

// MarshalJSON writes Raw if object, else boolean.
func (c CapabilityFlag) MarshalJSON() ([]byte, error) {
	if !c.Enabled {
		return []byte("false"), nil
	}
	if len(c.Raw) > 0 {
		return c.Raw, nil
	}
	return []byte("true"), nil
}

// CompletionOptions describes server completion capabilities.
type CompletionOptions struct {
	TriggerCharacters []string `json:"triggerCharacters,omitempty"`
	ResolveProvider   bool     `json:"resolveProvider,omitempty"`
}

// SignatureHelpOptions describes server signature help capabilities.
type SignatureHelpOptions struct {
	TriggerCharacters   []string `json:"triggerCharacters,omitempty"`
	RetriggerCharacters []string `json:"retriggerCharacters,omitempty"`
}

// RenameOptions describes server rename capabilities (bool or object).
type RenameOptions struct {
	Enabled         bool
	PrepareProvider bool `json:"prepareProvider,omitempty"`
}

// UnmarshalJSON accepts bool or RenameOptions object.
func (r *RenameOptions) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" || trimmed == "false" {
		r.Enabled = false
		r.PrepareProvider = false
		return nil
	}
	if trimmed == "true" {
		r.Enabled = true
		return nil
	}
	var obj struct {
		PrepareProvider bool `json:"prepareProvider"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	r.Enabled = true
	r.PrepareProvider = obj.PrepareProvider
	return nil
}

// MarshalJSON encodes RenameOptions cleanly.
func (r RenameOptions) MarshalJSON() ([]byte, error) {
	if !r.Enabled {
		return []byte("false"), nil
	}
	if r.PrepareProvider {
		return json.Marshal(struct {
			PrepareProvider bool `json:"prepareProvider"`
		}{PrepareProvider: true})
	}
	return []byte("true"), nil
}

// DocumentHighlightKind classifies a textDocument/documentHighlight hit.
type DocumentHighlightKind int

const (
	HighlightText  DocumentHighlightKind = 1
	HighlightRead  DocumentHighlightKind = 2
	HighlightWrite DocumentHighlightKind = 3
)

// DocumentHighlight marks one occurrence of the symbol at the cursor.
type DocumentHighlight struct {
	Range Range                 `json:"range"`
	Kind  DocumentHighlightKind `json:"kind,omitempty"`
}

// CallHierarchyItem describes a callable symbol in callHierarchy/*.
type CallHierarchyItem struct {
	Name           string          `json:"name"`
	Kind           SymbolKind      `json:"kind"`
	Tags           []int           `json:"tags,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	URI            DocumentURI     `json:"uri"`
	Range          Range           `json:"range"`
	SelectionRange Range           `json:"selectionRange"`
	Data           json.RawMessage `json:"data,omitempty"`
}

// CallHierarchyIncomingCallsParams requests callers of Item.
type CallHierarchyIncomingCallsParams struct {
	Item CallHierarchyItem `json:"item"`
}

// CallHierarchyIncomingCall represents a caller and its call-site ranges.
type CallHierarchyIncomingCall struct {
	From       CallHierarchyItem `json:"from"`
	FromRanges []Range           `json:"fromRanges"`
}

// CallHierarchyOutgoingCallsParams requests callees invoked by Item.
type CallHierarchyOutgoingCallsParams struct {
	Item CallHierarchyItem `json:"item"`
}

// CallHierarchyOutgoingCall represents a callee and the ranges invoking it.
type CallHierarchyOutgoingCall struct {
	To         CallHierarchyItem `json:"to"`
	FromRanges []Range           `json:"fromRanges"`
}

// TypeHierarchyItem describes a class/interface/struct in typeHierarchy/*.
type TypeHierarchyItem struct {
	Name           string          `json:"name"`
	Kind           SymbolKind      `json:"kind"`
	Tags           []int           `json:"tags,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	URI            DocumentURI     `json:"uri"`
	Range          Range           `json:"range"`
	SelectionRange Range           `json:"selectionRange"`
	Data           json.RawMessage `json:"data,omitempty"`
}

// TypeHierarchySupertypesParams requests supertypes of Item.
type TypeHierarchySupertypesParams struct {
	Item TypeHierarchyItem `json:"item"`
}

// TypeHierarchySubtypesParams requests subtypes of Item.
type TypeHierarchySubtypesParams struct {
	Item TypeHierarchyItem `json:"item"`
}

// DiagnosticOptions describes LSP 3.17 pull diagnostic capabilities.
type DiagnosticOptions struct {
	Identifier            string `json:"identifier,omitempty"`
	InterFileDependencies bool   `json:"interFileDependencies,omitempty"`
	WorkspaceDiagnostics  bool   `json:"workspaceDiagnostics,omitempty"`
}

// ExecuteCommandOptions describes supported workspace/executeCommand names.
type ExecuteCommandOptions struct {
	Commands []string `json:"commands,omitempty"`
}

// ServerCapabilities captures the capabilities returned by initialize.
type ServerCapabilities struct {
	PositionEncoding                string                   `json:"positionEncoding,omitempty"`
	TextDocumentSync                *TextDocumentSyncOptions `json:"textDocumentSync,omitempty"`
	CompletionProvider              *CompletionOptions       `json:"completionProvider,omitempty"`
	HoverProvider                   CapabilityFlag           `json:"hoverProvider,omitempty"`
	SignatureHelpProvider           *SignatureHelpOptions    `json:"signatureHelpProvider,omitempty"`
	DefinitionProvider              CapabilityFlag           `json:"definitionProvider,omitempty"`
	TypeDefinitionProvider          CapabilityFlag           `json:"typeDefinitionProvider,omitempty"`
	ImplementationProvider          CapabilityFlag           `json:"implementationProvider,omitempty"`
	ReferencesProvider              CapabilityFlag           `json:"referencesProvider,omitempty"`
	DocumentHighlightProvider       CapabilityFlag           `json:"documentHighlightProvider,omitempty"`
	DocumentSymbolProvider          CapabilityFlag           `json:"documentSymbolProvider,omitempty"`
	WorkspaceSymbolProvider         CapabilityFlag           `json:"workspaceSymbolProvider,omitempty"`
	CodeActionProvider              CapabilityFlag           `json:"codeActionProvider,omitempty"`
	DocumentFormattingProvider      CapabilityFlag           `json:"documentFormattingProvider,omitempty"`
	DocumentRangeFormattingProvider CapabilityFlag           `json:"documentRangeFormattingProvider,omitempty"`
	RenameProvider                  RenameOptions            `json:"renameProvider,omitempty"`
	FoldingRangeProvider            CapabilityFlag           `json:"foldingRangeProvider,omitempty"`
	CallHierarchyProvider           CapabilityFlag           `json:"callHierarchyProvider,omitempty"`
	TypeHierarchyProvider           CapabilityFlag           `json:"typeHierarchyProvider,omitempty"`
	InlayHintProvider               CapabilityFlag           `json:"inlayHintProvider,omitempty"`
	DiagnosticProvider              *DiagnosticOptions       `json:"diagnosticProvider,omitempty"`
	ExecuteCommandProvider          *ExecuteCommandOptions   `json:"executeCommandProvider,omitempty"`
}

// SyncKind returns the server's preferred document sync mode (defaulting to
// SyncFull if unspecified).
func (sc ServerCapabilities) SyncKind() TextDocumentSyncKind {
	if sc.TextDocumentSync == nil {
		return SyncFull
	}
	return sc.TextDocumentSync.Change
}

// SupportsPullDiagnostics reports whether the server advertises LSP 3.17
// textDocument/diagnostic pull support.
func (sc ServerCapabilities) SupportsPullDiagnostics() bool {
	return sc.DiagnosticProvider != nil
}

// CompletionTriggerCharacters returns the server's completion trigger chars.
func (sc ServerCapabilities) CompletionTriggerCharacters() []string {
	if sc.CompletionProvider == nil {
		return nil
	}
	return sc.CompletionProvider.TriggerCharacters
}

// SignatureTriggerCharacters returns the server's signature help trigger chars.
func (sc ServerCapabilities) SignatureTriggerCharacters() []string {
	if sc.SignatureHelpProvider == nil {
		return nil
	}
	return sc.SignatureHelpProvider.TriggerCharacters
}

// ClientInfo identifies Gotta to LSP servers during initialize.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// ServerInfo identifies the connected LSP server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// InitializeParams is sent for the initialize request.
type InitializeParams struct {
	ProcessID             *int              `json:"processId"`
	ClientInfo            *ClientInfo       `json:"clientInfo,omitempty"`
	RootPath              string            `json:"rootPath,omitempty"`
	RootURI               DocumentURI       `json:"rootUri"`
	InitializationOptions any               `json:"initializationOptions,omitempty"`
	Capabilities          map[string]any    `json:"capabilities"`
	WorkspaceFolders      []WorkspaceFolder `json:"workspaceFolders,omitempty"`
}

// InitializeResult is returned by initialize.
type InitializeResult struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	ServerInfo   *ServerInfo        `json:"serverInfo,omitempty"`
}

// DefaultClientCapabilities constructs Gotta's advertised LSP 3.17 client
// capabilities so servers enable snippets, markdown hover, hierarchical
// symbols, pull diagnostics, inlay hints, workDoneProgress, and workspace edits.
func DefaultClientCapabilities() map[string]any {
	return map[string]any{
		"general": map[string]any{
			"positionEncodings": []string{"utf-16"},
		},
		"window": map[string]any{
			"workDoneProgress": true,
			"showMessage":      map[string]any{},
		},
		"workspace": map[string]any{
			"applyEdit":        true,
			"configuration":    true,
			"workspaceFolders": true,
			"workspaceEdit": map[string]any{
				"documentChanges":    true,
				"resourceOperations": []string{"create", "rename", "delete"},
			},
			"didChangeConfiguration": map[string]any{
				"dynamicRegistration": true,
			},
			"didChangeWatchedFiles": map[string]any{
				"dynamicRegistration": true,
			},
			"symbol": map[string]any{
				"dynamicRegistration": false,
			},
			"inlayHint": map[string]any{
				"refreshSupport": false,
			},
			"diagnostics": map[string]any{
				"refreshSupport": false,
			},
		},
		"textDocument": map[string]any{
			"synchronization": map[string]any{
				"dynamicRegistration": false,
				"willSave":            false,
				"willSaveWaitUntil":   false,
				"didSave":             true,
			},
			"completion": map[string]any{
				"dynamicRegistration": false,
				"contextSupport":      true,
				"completionItem": map[string]any{
					"snippetSupport":          true,
					"commitCharactersSupport": true,
					"documentationFormat":     []string{MarkupMarkdown, MarkupPlainText},
					"deprecatedSupport":       true,
					"preselectSupport":        true,
					"labelDetailsSupport":     true,
					"resolveSupport": map[string]any{
						"properties": []string{"documentation", "detail", "additionalTextEdits"},
					},
				},
			},
			"hover": map[string]any{
				"dynamicRegistration": false,
				"contentFormat":       []string{MarkupMarkdown, MarkupPlainText},
			},
			"signatureHelp": map[string]any{
				"dynamicRegistration": false,
				"contextSupport":      true,
				"signatureInformation": map[string]any{
					"documentationFormat": []string{MarkupMarkdown, MarkupPlainText},
					"parameterInformation": map[string]any{
						"labelOffsetSupport": true,
					},
					"activeParameterSupport": true,
				},
			},
			"definition": map[string]any{
				"dynamicRegistration": false,
				"linkSupport":         true,
			},
			"typeDefinition": map[string]any{
				"dynamicRegistration": false,
				"linkSupport":         true,
			},
			"implementation": map[string]any{
				"dynamicRegistration": false,
				"linkSupport":         true,
			},
			"references": map[string]any{
				"dynamicRegistration": false,
			},
			"documentHighlight": map[string]any{
				"dynamicRegistration": false,
			},
			"documentSymbol": map[string]any{
				"dynamicRegistration":               false,
				"hierarchicalDocumentSymbolSupport": true,
			},
			"callHierarchy": map[string]any{
				"dynamicRegistration": false,
			},
			"typeHierarchy": map[string]any{
				"dynamicRegistration": false,
			},
			"codeAction": map[string]any{
				"dynamicRegistration": false,
				"isPreferredSupport":  true,
				"disabledSupport":     true,
				"dataSupport":         true,
				"codeActionLiteralSupport": map[string]any{
					"codeActionKind": map[string]any{
						"valueSet": []string{
							"",
							CodeActionQuickFix,
							CodeActionRefactor,
							CodeActionRefactorExtract,
							CodeActionRefactorInline,
							CodeActionRefactorRewrite,
							CodeActionSource,
							CodeActionSourceOrganizeImports,
							CodeActionSourceFixAll,
						},
					},
				},
			},
			"formatting": map[string]any{
				"dynamicRegistration": false,
			},
			"rangeFormatting": map[string]any{
				"dynamicRegistration": false,
			},
			"rename": map[string]any{
				"dynamicRegistration": false,
				"prepareSupport":      true,
			},
			"foldingRange": map[string]any{
				"dynamicRegistration": false,
			},
			"inlayHint": map[string]any{
				"dynamicRegistration": false,
			},
			"publishDiagnostics": map[string]any{
				"relatedInformation":     true,
				"versionSupport":         true,
				"codeDescriptionSupport": true,
				"dataSupport":            true,
				"tagSupport": map[string]any{
					"valueSet": []DiagnosticTag{DiagTagUnnecessary, DiagTagDeprecated},
				},
			},
			"diagnostic": map[string]any{
				"dynamicRegistration":    true,
				"relatedDocumentSupport": false,
			},
		},
	}
}
