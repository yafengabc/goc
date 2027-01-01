package compiler

import "strings"

// asmLineStats counts textual instruction lines and bytes in the legacy x64
// NASM-flavoured assembly. Labels, comments, section/directive lines and data
// definitions (db/dw/dd/dq/resb/times) are not counted as instructions. This is
// a diagnostic metric, not a replacement for measuring PE/ELF .text bytes.
func asmLineStats(asm string) (instrs, bytes int) {
	bytes = len(asm)
	for _, line := range strings.Split(asm, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#") ||
			strings.HasPrefix(t, ".") || strings.HasSuffix(t, ":") {
			continue
		}
		first := t
		if i := strings.IndexAny(first, " \t"); i >= 0 {
			first = first[:i]
		}
		switch strings.ToLower(first) {
		case "section", "global", "extern", "db", "dw", "dd", "dq", "resb", "resw", "resd", "resq", "times":
			continue
		}
		instrs++
	}
	return instrs, bytes
}
