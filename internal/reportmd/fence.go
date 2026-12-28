// Package reportmd keeps adjoining Markdown report sections independent.
package reportmd

import "strings"

// UnclosedFence returns the delimiter of a code fence still open at the cut.
// Shorter runs, the other fence character, and closing runs followed by text
// are code content, not closing fences (CommonMark §4.5).
func UnclosedFence(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	fence := ""
	for line := range strings.SplitSeq(s, "\n") {
		indent := 0
		for indent < len(line) && indent < 4 && line[indent] == ' ' {
			indent++
		}
		if indent > 3 {
			continue
		}
		line = line[indent:]
		if len(line) < 3 || (line[0] != '`' && line[0] != '~') {
			continue
		}
		n := 1
		for n < len(line) && line[n] == line[0] {
			n++
		}
		if n < 3 {
			continue
		}
		tail := line[n:]
		if fence == "" {
			// A backtick in the info string makes this an ordinary text line.
			if line[0] == '`' && strings.ContainsRune(tail, '`') {
				continue
			}
			fence = line[:n]
		} else if line[0] == fence[0] && n >= len(fence) && strings.Trim(tail, " \t") == "" {
			fence = ""
		}
	}
	return fence
}
