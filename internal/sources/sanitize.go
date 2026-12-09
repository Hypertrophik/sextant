package sources

import (
	"strings"
	"unicode/utf8"
)

// SanitizeTerminalText strips ANSI/OSC/DCS/C1 escape sequences and unsafe control
// characters from untrusted text before printing to a terminal or TUI viewport.
// When allowNewlines is true, '\n' and '\t' are preserved; otherwise whitespace
// controls are collapsed to spaces.
func SanitizeTerminalText(s string, allowNewlines bool) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b { // ESC
			i = skipEscapeSequence(s, i)
			continue
		}
		if c < 0x20 || c == 0x7f {
			switch c {
			case '\n', '\t':
				if allowNewlines {
					b.WriteByte(c)
				} else {
					b.WriteByte(' ')
				}
			}
			i++
			continue
		}
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}

		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		// Strip C1 control characters (U+0080..U+009F), including single-byte CSI/OSC forms.
		if r >= 0x80 && r <= 0x9f {
			switch r {
			case 0x9b: // C1 CSI
				i = skipCSIParams(s, i+size)
			case 0x9d, 0x90, 0x98, 0x9e, 0x9f: // C1 OSC / DCS / SOS / PM / APC
				i = skipStringTerminated(s, i+size)
			default:
				i += size
			}
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

func skipEscapeSequence(s string, start int) int {
	n := len(s)
	i := start + 1
	if i >= n {
		return n
	}
	switch s[i] {
	case '[': // CSI: ESC [ ... final byte 0x40..0x7E
		return skipCSIParams(s, i+1)
	case ']', 'P', 'X', '^', '_': // OSC / DCS / SOS / PM / APC terminated by BEL or ST (ESC \)
		return skipStringTerminated(s, i+1)
	default:
		// 2-byte (or intermediate + final) ESC sequence: skip intermediate bytes 0x20..0x2F and one final byte
		for i < n && s[i] >= 0x20 && s[i] <= 0x2f {
			i++
		}
		if i < n {
			i++
		}
		return i
	}
}

func skipCSIParams(s string, i int) int {
	n := len(s)
	for i < n {
		b := s[i]
		i++
		if b >= 0x40 && b <= 0x7e {
			return i
		}
	}
	return n
}

func skipStringTerminated(s string, i int) int {
	n := len(s)
	for i < n {
		b := s[i]
		if b == 0x07 { // BEL
			return i + 1
		}
		if b == 0x1b && i+1 < n && s[i+1] == '\\' { // ST (ESC \)
			return i + 2
		}
		if b == 0xc2 && i+1 < n && s[i+1] == 0x9c { // UTF-8 C1 ST (U+009C)
			return i + 2
		}
		i++
	}
	return n
}
