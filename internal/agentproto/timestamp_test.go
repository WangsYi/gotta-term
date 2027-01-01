package agentproto

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseEntryTimestamp(t *testing.T) {
	want := time.Date(2026, 12, 27, 11, 4, 0, 0, time.UTC)

	if got := parseEntryTimestamp("2026-12-27T11:04:00Z"); !got.Equal(want) {
		t.Fatalf("RFC3339 = %v, want %v", got, want)
	}
	if got := parseEntryTimestamp("2026-12-27T11:04:00.123Z"); got.UnixMilli() != want.UnixMilli()+123 {
		t.Fatalf("RFC3339Nano = %v, want %d ms", got, want.UnixMilli()+123)
	}
	if got := parseEntryTimestamp(float64(want.UnixMilli())); got.UnixMilli() != want.UnixMilli() {
		t.Fatalf("unix ms float64 = %v, want %v", got, want)
	}
	if got := parseEntryTimestamp(float64(want.Unix())); got.Unix() != want.Unix() {
		t.Fatalf("unix s float64 = %v, want %v", got, want)
	}
	if got := parseEntryTimestamp(json.Number("1798369440")); got.Unix() != 1798369440 {
		t.Fatalf("json.Number = %v, want unix 1798369440", got)
	}
	if got := parseEntryTimestamp("not-a-timestamp"); !got.IsZero() {
		t.Fatalf("invalid string = %v, want zero", got)
	}
	if got := parseEntryTimestamp(float64(42)); !got.IsZero() {
		t.Fatalf("tiny number = %v, want zero", got)
	}
}
