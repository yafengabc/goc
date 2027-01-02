package amd64

import (
	"fmt"
	"strings"

	"goc/core/machine"
)

type x64AsmBinding struct {
	full, bare string
}

// emitInlineAsm binds C variables in a raw inline-assembly block to their
// rsp-relative stack slots or rip-relative globals and preserves every GPR
// around the block. C values live in their own memory slots, so saving and
// restoring all GPRs makes the asm block transparent to the register
// allocator (whose live vregs may otherwise sit in arbitrary registers).
func (e *asmEmitter) emitInlineAsm(in *machine.Instr) error {
	if !e.frame.hasAsmSave {
		return fmt.Errorf("inline asm has no frame save area")
	}
	binds := map[string]x64AsmBinding{}
	if len(in.AsmNames) != len(in.Args) {
		return fmt.Errorf("inline asm has %d names for %d bindings", len(in.AsmNames), len(in.Args))
	}
	for i, name := range in.AsmNames {
		op := in.Args[i]
		var b x64AsmBinding
		switch op.Kind {
		case machine.OpndSlot:
			if op.Slot < 0 || op.Slot >= len(e.fn.Slots) || e.fn.Slots[op.Slot] == nil {
				return fmt.Errorf("inline asm binding %q has invalid stack slot %d", name, op.Slot)
			}
			off := e.fn.Slots[op.Slot].Offset + op.Offset
			if off == 0 {
				b = x64AsmBinding{full: "[rsp]", bare: "rsp"}
			} else {
				b.bare = fmt.Sprintf("rsp%+d", off)
				b.full = "[" + b.bare + "]"
			}
		case machine.OpndSym:
			label := x64Sym(op.Sym)
			if op.Offset > 0 {
				label = fmt.Sprintf("%s+%d", label, op.Offset)
			} else if op.Offset < 0 {
				label = fmt.Sprintf("%s%d", label, op.Offset)
			}
			b = x64AsmBinding{full: "[rip+" + label + "]", bare: label}
		default:
			return fmt.Errorf("inline asm binding %q is not a stack slot or global: %s", name, op)
		}
		binds[name] = b
	}
	resolve := func(word string, inBracket bool) (string, bool) {
		b, ok := binds[word]
		if !ok {
			return "", false
		}
		if inBracket {
			return b.bare, true
		}
		return b.full, true
	}
	regs := []int{
		RegRAX, RegRCX, RegRDX, RegRBX, RegRBP, RegRSI, RegRDI,
		RegR8, RegR9, RegR10, RegR11, RegR12, RegR13, RegR14, RegR15,
	}
	base := e.frame.asmSaveOffset
	for i, r := range regs {
		e.emitf("mov %s, %s", regMem(RegRSP, base+int64(i)*8), regName(r))
	}
	for _, ln := range strings.Split(in.Text, "\n") {
		e.b.WriteString(bindX64AsmLine(ln, resolve))
		e.b.WriteByte('\n')
	}
	for i, r := range regs {
		e.emitf("mov %s, %s", regName(r), regMem(RegRSP, base+int64(i)*8))
	}
	return nil
}

// bindX64AsmLine rewrites C identifiers in one raw inline-assembly line,
// leaving strings, comments, label definitions and array-style references
// untouched.
func bindX64AsmLine(ln string, resolve func(string, bool) (string, bool)) string {
	t := strings.TrimLeft(ln, " \t")
	if strings.HasPrefix(t, "#") {
		return ln
	}
	var out strings.Builder
	inBracket := false
	for i := 0; i < len(ln); {
		ch := ln[i]
		if ch == '"' || ch == '\'' {
			j := i + 1
			for j < len(ln) {
				if ln[j] == '\\' && j+1 < len(ln) {
					j += 2
					continue
				}
				if ln[j] == ch {
					j++
					break
				}
				j++
			}
			out.WriteString(ln[i:j])
			i = j
			continue
		}
		if ch == ';' || (ch == '/' && i+1 < len(ln) && ln[i+1] == '/') {
			out.WriteString(ln[i:])
			break
		}
		if ch == '[' {
			inBracket = true
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == ']' {
			inBracket = false
			out.WriteByte(ch)
			i++
			continue
		}
		if isX64AsmIdentStart(ch) || (ch >= '0' && ch <= '9') {
			j := i + 1
			for j < len(ln) && isX64AsmIdentByte(ln[j]) {
				j++
			}
			word := ln[i:j]
			if ch >= '0' && ch <= '9' {
				out.WriteString(word)
				i = j
				continue
			}
			if j < len(ln) && (ln[j] == ':' || ln[j] == '[') {
				out.WriteString(word)
				i = j
				continue
			}
			if i > 0 && (ln[i-1] == '.' || ln[i-1] == '$' || ln[i-1] == '@') {
				out.WriteString(word)
				i = j
				continue
			}
			if rep, ok := resolve(word, inBracket); ok {
				out.WriteString(rep)
			} else {
				out.WriteString(word)
			}
			i = j
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

func isX64AsmIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isX64AsmIdentByte(b byte) bool {
	return isX64AsmIdentStart(b) || (b >= '0' && b <= '9')
}
