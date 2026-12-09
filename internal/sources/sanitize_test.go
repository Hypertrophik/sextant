package sources_test

import (
	"testing"

	"sextant/internal/sources"
)

func TestSanitizeTerminalText(t *testing.T) {
	cases := []struct {
		name          string
		input         string
		allowNewlines bool
		want          string
	}{
		{
			name:          "strips CSI screen clear and color",
			input:         "hello\x1b[2J\x1b[31m world\x1b[0m",
			allowNewlines: false,
			want:          "hello world",
		},
		{
			name:          "strips OSC 52 clipboard BEL sequence",
			input:         "chart\x1b]52;c;SGVsbG8=\x07name",
			allowNewlines: false,
			want:          "chartname",
		},
		{
			name:          "strips OSC 8 hyperlink with ST",
			input:         "\x1b]8;;https://evil.example\x1b\\click\x1b]8;;\x1b\\",
			allowNewlines: false,
			want:          "click",
		},
		{
			name:          "strips C1 CSI and OSC",
			input:         "a\u009b31mb\u009d52;c;YQ==\u009cc",
			allowNewlines: false,
			want:          "abc",
		},
		{
			name:          "strips NUL/CR and collapses newlines when disabled",
			input:         "line1\r\nline2\x00\tcol",
			allowNewlines: false,
			want:          "line1 line2 col",
		},
		{
			name:          "preserves UTF-8, newlines, and tabs when allowed",
			input:         "key: \"café ☕\"\n\t# comment\x1b[31m\x00",
			allowNewlines: true,
			want:          "key: \"café ☕\"\n\t# comment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sources.SanitizeTerminalText(tc.input, tc.allowNewlines); got != tc.want {
				t.Fatalf("SanitizeTerminalText(%q, %v) = %q, want %q", tc.input, tc.allowNewlines, got, tc.want)
			}
		})
	}
}
