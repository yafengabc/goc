package compiler

import "testing"

func TestAsmLineStats(t *testing.T) {
	asm := "; comment\nsection .text\nglobal f\nf:\n  push rbp\n  mov rax, [rbp-8]\n  jmp .L1\n.L1:\n  ret\nsection .data\ndq 1\n"
	instrs, bytes := asmLineStats(asm)
	if instrs != 4 {
		t.Fatalf("instrs = %d, want 4 (push/mov/jmp/ret)", instrs)
	}
	if bytes != len(asm) {
		t.Fatalf("bytes = %d, want %d", bytes, len(asm))
	}
}
