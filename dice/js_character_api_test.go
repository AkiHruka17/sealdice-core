package dice

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeJsCharacterName(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		want      string
		wantError bool
	}{
		{name: "normal", input: "伊德妮·左拉", want: "伊德妮·左拉"},
		{name: "trim and remove line breaks", input: "  伊德妮\r\n·左拉  ", want: "伊德妮·左拉"},
		{name: "empty", input: " \r\n ", wantError: true},
		{name: "nul", input: "A\x00B", wantError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotError := normalizeJsCharacterName(tt.input)
			if tt.wantError {
				if gotError == "" {
					t.Fatalf("expected error, got name %q", got)
				}
				return
			}
			if gotError != "" {
				t.Fatalf("unexpected error: %s", gotError)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizeJsCharacterNameKeepsUTF8AtByteLimit(t *testing.T) {
	input := strings.Repeat("测", 40)
	got, errText := normalizeJsCharacterName(input)
	if errText != "" {
		t.Fatal(errText)
	}
	if len(got) > jsCharacterNameMaxBytes {
		t.Fatalf("got %d bytes, max %d", len(got), jsCharacterNameMaxBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated name is not valid UTF-8")
	}
	if got != strings.Repeat("测", 30) {
		t.Fatalf("unexpected UTF-8 truncation: %q", got)
	}
}
