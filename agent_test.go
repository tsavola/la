// Copyright (c) 2026 Timo Savola
// SPDX-License-Identifier: BSD-3-Clause

package la

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateStdout(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"short", "hello", "hello"},
		{"exact limit", strings.Repeat("a", stdoutLimit), strings.Repeat("a", stdoutLimit)},
		{"ascii", strings.Repeat("a", stdoutLimit) + "b", strings.Repeat("a", stdoutLimit)},
		{"rune starts at limit", strings.Repeat("a", stdoutLimit) + "é", strings.Repeat("a", stdoutLimit)},
		{"rune ends at limit", strings.Repeat("a", stdoutLimit-2) + "éx", strings.Repeat("a", stdoutLimit-2) + "é"},
		{"two-byte rune split", strings.Repeat("a", stdoutLimit-1) + "éx", strings.Repeat("a", stdoutLimit-1) + "é"},
		{"three-byte rune split", strings.Repeat("a", stdoutLimit-1) + "€x", strings.Repeat("a", stdoutLimit-1) + "€"},
		{"four-byte rune split", strings.Repeat("a", stdoutLimit-1) + "😀x", strings.Repeat("a", stdoutLimit-1) + "😀"},
		{"whole final rune retained", strings.Repeat("a", stdoutLimit-1) + "😀", strings.Repeat("a", stdoutLimit-1) + "😀"},
		{"many multibyte runes", strings.Repeat("😀", stdoutLimit), strings.Repeat("😀", stdoutLimit/4)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateStdout(tt.input)
			if got != tt.want {
				t.Errorf("got %q (len %d), want %q (len %d)", got, len(got), tt.want, len(tt.want))
			}
			if !utf8.ValidString(got) {
				t.Error("output is not valid UTF-8")
			}
		})
	}
}
