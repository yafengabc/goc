package riscv

import (
	"fmt"
	"sort"
	"strings"
)

// Disassemble turns the restricted RV32IM assembly text produced by
// EmitModule into a deterministic address-annotated disassembly listing.
//
// The RV32 backend currently emits textual GNU-style assembly rather than
// encoded bytes, so this is an assembly-to-listing normaliser: it validates
// the directives/labels with the same parser used by the in-repo interpreter
// and prints one 4-byte-aligned entry per instruction. Labels stay attached to
// their instruction address. This is the first RV32 disassembly text surface;
// a byte-oriented decoder can reuse the same output contract later.
func Disassemble(text string) (string, error) {
	p, err := parseEmuProgram(text)
	if err != nil {
		return "", err
	}
	labelsAt := make(map[int][]string)
	for name, idx := range p.codeLabels {
		labelsAt[idx] = append(labelsAt[idx], name)
	}
	for idx := range labelsAt {
		sort.Strings(labelsAt[idx])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "; rv32 disassembly: %d instructions\n", len(p.code))
	for i, ins := range p.code {
		emitDisasmLabels(&b, labelsAt, i)
		if len(ins.args) > 0 {
			fmt.Fprintf(&b, "%08x:  %-8s %s\n", i*4, ins.op, strings.Join(ins.args, ", "))
		} else {
			fmt.Fprintf(&b, "%08x:  %s\n", i*4, ins.op)
		}
	}
	emitDisasmLabels(&b, labelsAt, len(p.code))
	return b.String(), nil
}

func emitDisasmLabels(b *strings.Builder, labelsAt map[int][]string, idx int) {
	for _, name := range labelsAt[idx] {
		fmt.Fprintf(b, "%08x <%s>:\n", idx*4, name)
	}
}
