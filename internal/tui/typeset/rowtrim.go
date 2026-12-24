package typeset

import "strings"

// A selection copies every cell it covers, and the viewport and the panel's join pad each row with
// spaces to the full width, so a copied command came out as "report.*          /etc/...". The
// renderer erases the rest of any row shorter than the screen, so those spaces can go without
// changing what shows. Spaces under a background colour (the status bar, a highlight, the avatar's
// pixels) are seen, and stay.

// TrimRowEnds drops each row's trailing spaces that have no background, keeping its escape codes.
func TrimRowEnds(s string) string {
	if !strings.Contains(s, " \n") && !strings.HasSuffix(s, " ") && !strings.Contains(s, " \x1b") {
		return s
	}
	rows := strings.Split(s, "\n")
	for i, r := range rows {
		rows[i] = trimRowEnd(r)
	}
	return strings.Join(rows, "\n")
}

// trimRowEnd is one row of TrimRowEnds.
func trimRowEnd(row string) string {
	// keep marks, for each byte, whether it survives: everything does but a space that has no
	// background and nothing visible after it.
	cut := -1 // start of the trailing run of plain spaces and escapes, or -1
	var plain []int
	bg := false
	for i := 0; i < len(row); {
		if row[i] == '\x1b' {
			n := escapeLen(row[i:])
			if n >= 3 && row[i+1] == '[' && row[i+n-1] == 'm' {
				bg = sgrBackground(row[i+2:i+n-1], bg)
			}
			if cut < 0 {
				cut = i
			}
			i += n
			continue
		}
		if row[i] == ' ' && !bg {
			if cut < 0 {
				cut = i
			}
			plain = append(plain, i)
			i++
			continue
		}
		cut, plain = -1, plain[:0]
		i++
	}
	if cut < 0 || len(plain) == 0 {
		return row
	}
	var b strings.Builder
	b.Grow(len(row))
	b.WriteString(row[:cut])
	p := 0
	for i := cut; i < len(row); i++ {
		if p < len(plain) && plain[p] == i {
			p++
			continue
		}
		b.WriteByte(row[i])
	}
	return b.String()
}

// escapeLen is the length of the escape sequence s starts with: a CSI (ESC [ ... final byte), an
// OSC or other string (ended by BEL or ESC \), or a two-byte escape.
func escapeLen(s string) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[':
		for j := 2; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
		return len(s)
	case ']', 'P', '_', '^', 'X':
		for j := 2; j < len(s); j++ {
			if s[j] == '\a' {
				return j + 1
			}
			if s[j] == '\x1b' && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	}
	return 2
}

// sgrBackground is whether a background colour is set after an SGR with these parameters.
func sgrBackground(params string, bg bool) bool {
	if params == "" {
		return false // ESC[m is a reset
	}
	ps := strings.FieldsFunc(params, func(r rune) bool { return r == ';' })
	for k := 0; k < len(ps); k++ {
		p := ps[k]
		if c := strings.IndexByte(p, ':'); c >= 0 { // 48:5:n or 48:2::r:g:b, one parameter
			if p[:c] == "48" {
				bg = true
			}
			continue
		}
		switch {
		case p == "0" || p == "00" || p == "49":
			bg = false
		case p == "48":
			bg = true
			if k+1 < len(ps) && ps[k+1] == "5" {
				k += 2
			} else if k+1 < len(ps) && ps[k+1] == "2" {
				k += 4
			}
		case p == "38" || p == "58": // a foreground or underline colour: skip its arguments
			if k+1 < len(ps) && ps[k+1] == "5" {
				k += 2
			} else if k+1 < len(ps) && ps[k+1] == "2" {
				k += 4
			}
		case len(p) == 2 && p[0] == '4' && p[1] >= '0' && p[1] <= '7',
			len(p) == 3 && p[:2] == "10" && p[2] >= '0' && p[2] <= '7':
			bg = true
		case p == "7": // reverse video shows the foreground as a background
			bg = true
		case p == "27":
			// reverse off: a background set explicitly stays, but this can't tell; keep the spaces
		}
	}
	return bg
}
