// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package value

import "testing"

func TestAppendEscaped(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in, want string
	}{
		{"", ""},
		{"plain 10.0.0.1", "plain 10.0.0.1"},
		{"a\r\nb", `a\r\nb`},
		{"tab\there", `tab\there`},
		{"\x1b[31mred\x1b[0m", `\x1b[31mred\x1b[0m`},
		{"zero\u200bwidth", `zero\u200bwidth`},
		{"nul\x00", `nul\x00`},
		{"bad \xff utf8", `bad \xff utf8`},
		{"äöü → ✓", "äöü → ✓"},
		{`back\slash "quote"`, `back\slash "quote"`},
	}
	for _, tt := range tests {
		got := string(AppendEscaped([]byte("> "), []byte(tt.in)))
		if got != "> "+tt.want {
			t.Errorf("AppendEscaped(%q) = %q, want %q", tt.in, got, "> "+tt.want)
		}
		if printable := IsPrintable([]byte(tt.in)); printable != (tt.in == tt.want) {
			t.Errorf("IsPrintable(%q) = %v, want %v", tt.in, printable, tt.in == tt.want)
		}
	}
}
