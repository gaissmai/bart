// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

package value

import (
	"strconv"
	"unicode/utf8"
)

// IsPrintable reports whether b holds only printable characters, as
// defined by strconv.IsPrint, and valid UTF-8. Then AppendEscaped would
// append it unchanged.
func IsPrintable(b []byte) bool {
	for i := 0; i < len(b); {
		if c := b[i]; c >= 0x20 && c < 0x7f {
			i++ // printable ASCII, the common case
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 || !strconv.IsPrint(r) {
			return false
		}
		i += size
	}
	return true
}

// AppendEscaped appends src to dst, every character that is not printable
// written as in a Go string literal: \r, \n, \t, \x1b, \u200b, and a byte
// of invalid UTF-8 as \xff. Printable characters, also outside ASCII, are
// kept as they are, and so are backslash and double quote: the result is
// for reading, a value with a line break or a terminal escape sequence
// stays on its line and can't change the terminal. Fprint and Dump use it
// for the formatted values.
func AppendEscaped(dst, src []byte) []byte {
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRune(src[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			dst = append(dst, `\x`...)
			dst = append(dst, "0123456789abcdef"[src[i]>>4], "0123456789abcdef"[src[i]&0xf])
		case strconv.IsPrint(r):
			dst = append(dst, src[i:i+size]...)
		default:
			// the escape of a Go rune literal, without its quotes
			q := strconv.AppendQuoteRune(nil, r)
			dst = append(dst, q[1:len(q)-1]...)
		}
		i += size
	}
	return dst
}
