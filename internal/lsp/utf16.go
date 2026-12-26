package lsp

import (
	"unicode/utf16"
	"unicode/utf8"
)

// UTF16Len returns the number of UTF-16 code units required to encode s.
func UTF16Len(s string) int {
	units := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			units++
		} else {
			n := utf16.RuneLen(r)
			if n < 0 {
				units++
			} else {
				units += n
			}
		}
		i += size
	}
	return units
}

// UTF8OffsetToPosition converts a UTF-8 byte offset within text into a
// zero-based LSP Position (Line, UTF-16 Character). Handles LF, CRLF, and
// standalone CR line endings as well as multi-byte UTF-8 and UTF-16 surrogate
// pairs (emoji / supplementary planes).
func UTF8OffsetToPosition(text string, byteOff int) Position {
	if byteOff <= 0 {
		return Position{Line: 0, Character: 0}
	}
	if byteOff > len(text) {
		byteOff = len(text)
	}

	line := 0
	char := 0
	i := 0
	for i < byteOff {
		b := text[i]
		if b == '\n' {
			line++
			char = 0
			i++
			continue
		}
		if b == '\r' {
			// If byteOff falls directly on '\n' inside a CRLF pair, report the
			// end of the current line rather than starting the next line early.
			if i+1 < len(text) && text[i+1] == '\n' {
				if i+1 >= byteOff {
					return Position{Line: line, Character: char}
				}
				line++
				char = 0
				i += 2
				continue
			}
			line++
			char = 0
			i++
			continue
		}
		if b < utf8.RuneSelf {
			char++
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		// If byteOff points inside a multi-byte rune, snap to the start of that rune.
		if i+size > byteOff {
			return Position{Line: line, Character: char}
		}
		if r == utf8.RuneError && size == 1 {
			char++
		} else {
			n := utf16.RuneLen(r)
			if n < 0 {
				char++
			} else {
				char += n
			}
		}
		i += size
	}
	return Position{Line: line, Character: char}
}

// PositionToUTF8Offset converts a zero-based LSP Position (Line, UTF-16
// Character) into a UTF-8 byte offset within text. Out-of-bounds lines clamp
// to [0, len(text)] and out-of-bounds characters clamp to the end of the line
// (before any line terminator) per the LSP 3.17 specification.
func PositionToUTF8Offset(text string, pos Position) int {
	if pos.Line < 0 {
		return 0
	}

	// Advance to the start of pos.Line.
	line := 0
	i := 0
	for line < pos.Line && i < len(text) {
		b := text[i]
		if b == '\n' {
			line++
			i++
		} else if b == '\r' {
			if i+1 < len(text) && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			line++
		} else {
			i++
		}
	}
	if line < pos.Line {
		return len(text)
	}
	if pos.Character <= 0 {
		return i
	}

	// Walk within the target line up to pos.Character UTF-16 code units.
	u16 := 0
	for i < len(text) && u16 < pos.Character {
		b := text[i]
		if b == '\n' || b == '\r' {
			// Character past end-of-line clamps to end of line content.
			return i
		}
		if b < utf8.RuneSelf {
			u16++
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		units := 1
		if !(r == utf8.RuneError && size == 1) {
			if n := utf16.RuneLen(r); n > 0 {
				units = n
			}
		}
		// Never split a surrogate pair: if target lands mid-pair, clamp to
		// the start of this rune so the returned offset is always valid UTF-8.
		if u16+units > pos.Character {
			return i
		}
		u16 += units
		i += size
	}
	return i
}

// UTF8RangeToLSPRange converts a UTF-8 byte offset span [startByte, endByte]
// into an LSP Range.
func UTF8RangeToLSPRange(text string, startByte, endByte int) Range {
	if endByte < startByte {
		endByte = startByte
	}
	return Range{
		Start: UTF8OffsetToPosition(text, startByte),
		End:   UTF8OffsetToPosition(text, endByte),
	}
}

// LSPRangeToUTF8Offsets converts an LSP Range into UTF-8 byte offsets
// [startByte, endByte] clamped to text bounds.
func LSPRangeToUTF8Offsets(text string, r Range) (startByte, endByte int) {
	startByte = PositionToUTF8Offset(text, r.Start)
	endByte = PositionToUTF8Offset(text, r.End)
	if endByte < startByte {
		endByte = startByte
	}
	return startByte, endByte
}

// ComputeIncrementalChange computes a single minimal incremental
// TextDocumentContentChangeEvent transforming oldText into newText.
func ComputeIncrementalChange(oldText, newText string) TextDocumentContentChangeEvent {
	// Common prefix (respecting UTF-8 rune boundaries and not splitting CRLF).
	prefix := 0
	minLen := len(oldText)
	if len(newText) < minLen {
		minLen = len(newText)
	}
	for prefix < minLen && oldText[prefix] == newText[prefix] {
		prefix++
	}
	// Back up if prefix cut inside a UTF-8 multi-byte rune.
	for prefix > 0 && ((prefix < len(oldText) && !utf8.RuneStart(oldText[prefix])) ||
		(prefix < len(newText) && !utf8.RuneStart(newText[prefix]))) {
		prefix--
	}
	// Back up if prefix split a \r\n sequence.
	if prefix > 0 && oldText[prefix-1] == '\r' && ((prefix < len(oldText) && oldText[prefix] == '\n') || (prefix < len(newText) && newText[prefix] == '\n')) {
		prefix--
	}

	// Common suffix after prefix.
	oldEnd := len(oldText)
	newEnd := len(newText)
	for oldEnd > prefix && newEnd > prefix && oldText[oldEnd-1] == newText[newEnd-1] {
		oldEnd--
		newEnd--
	}
	// Advance suffix start if it cut inside a UTF-8 multi-byte rune.
	for oldEnd < len(oldText) && newEnd < len(newText) &&
		(!utf8.RuneStart(oldText[oldEnd]) || !utf8.RuneStart(newText[newEnd])) {
		oldEnd++
		newEnd++
	}
	// Do not split a \r\n at the suffix boundary.
	if oldEnd < len(oldText) && newEnd < len(newText) &&
		((oldEnd > prefix && oldText[oldEnd-1] == '\r' && oldText[oldEnd] == '\n') ||
			(newEnd > prefix && newText[newEnd-1] == '\r' && newText[newEnd] == '\n')) {
		oldEnd++
		newEnd++
	}

	rng := UTF8RangeToLSPRange(oldText, prefix, oldEnd)
	return TextDocumentContentChangeEvent{
		Range: &rng,
		Text:  newText[prefix:newEnd],
	}
}
