package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func formatDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds() + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// dim returns a-b floored at 1, so view dimensions derived from the
// terminal size stay positive on very small terminals.
func dim(a, b int) int {
	if v := a - b; v > 0 {
		return v
	}
	return 1
}

const (
	barFill rune = '█'
	barRest rune = '░'
)

func renderBar(width int, pct float64) string {
	if width < 6 {
		width = 6
	}
	if width > 80 {
		width = 80
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	inner := width - 2
	filled := int(pct*float64(inner) + 0.5)
	if filled < 0 {
		filled = 0
	}
	if filled > inner {
		filled = inner
	}
	return "[" + strings.Repeat(string(barFill), filled) + strings.Repeat(string(barRest), inner-filled) + "]"
}

// sanitizeDisplay strips terminal control bytes from untrusted text
// (media titles, languages, filenames, ffmpeg stderr) before it is
// drawn: a crafted tag or filename could otherwise smuggle escape
// sequences to the terminal — OSC 52 clipboard writes, OSC 8 hyperlinks,
// cursor spoofing. C0 controls (except tab), DEL and C1 controls are
// dropped, and ESC sequences are consumed whole (CSI … final byte,
// OSC … terminated by BEL or ST, and any other two-byte escape). The
// app's own styling is applied after this runs, so nothing legitimate
// is lost.
// sanitizeMultiline applies sanitizeDisplay per line, preserving the
// line breaks of multi-line error strings (probe failures carry a
// second stderr line) while still stripping escape sequences from
// each line's untrusted content.
func sanitizeMultiline(s string) string {
	if !strings.Contains(s, "\n") {
		return sanitizeDisplay(s)
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = sanitizeDisplay(l)
	}
	return strings.Join(lines, "\n")
}

func sanitizeDisplay(s string) string {
	if !utf8.ValidString(s) || (strings.ContainsAny(s, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x0b\x0c\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f\r\n") || hasC1(s)) {
		// fall through to the slow path below
	} else {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == 0x1b: // ESC: consume the whole sequence
			if i+1 >= len(r) {
				i = len(r)
				break
			}
			i++
			switch r[i] {
			case '[': // CSI: until a final byte in @..~
				for i++; i < len(r); i++ {
					if r[i] >= 0x40 && r[i] <= 0x7e {
						break
					}
				}
			case ']': // OSC: until BEL or ST (ESC \)
				for ; i < len(r); i++ {
					if r[i] == 0x07 {
						break
					}
					if r[i] == 0x1b && i+1 < len(r) && r[i+1] == '\\' {
						i++
						break
					}
				}
			default: // other escapes: optional intermediate bytes (0x20-0x2F, e.g. '(' in ESC ( B) then one final byte
				j := i
				intermediates := 0
				for ; j < len(r) && r[j] >= 0x20 && r[j] <= 0x2f; j++ {
					intermediates++
				}
				if intermediates > 0 && j < len(r) && r[j] >= 0x30 && r[j] <= 0x7e {
					i = j // sit on the final byte; the loop's i++ moves past it
				}
				// With no intermediates this was a two-byte escape and
				// i already sits on its final byte.
			}
		case c == '\t':
			b.WriteRune(c)
		case c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f):
			// drop other C0/C1 controls (including CR/LF: one log
			// line or track title stays one terminal line)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func hasC1(s string) bool {
	for _, c := range s {
		if c >= 0x80 && c <= 0x9f {
			return true
		}
	}
	return false
}

func parseProbeSeconds(v string) (time.Duration, bool) {
	secs, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || secs <= 0 {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}
