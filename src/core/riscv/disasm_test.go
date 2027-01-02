package riscv

import (
	"strings"
	"testing"
)

func TestDisassembleListing(t *testing.T) {
	asm := `.text
.globl main
main:
  addi sp, sp, -16
  sw ra, 12(sp)
  addi a0, zero, 42
  lw ra, 12(sp)
  addi sp, sp, 16
  ret
end:
`
	got, err := Disassemble(asm)
	if err != nil {
		t.Fatalf("Disassemble: %v", err)
	}
	want := `; rv32 disassembly: 6 instructions
00000000 <main>:
00000000:  addi     sp, sp, -16
00000004:  sw       ra, 12(sp)
00000008:  addi     a0, zero, 42
0000000c:  lw       ra, 12(sp)
00000010:  addi     sp, sp, 16
00000014:  ret
00000018 <end>:
`
	if got != want {
		t.Fatalf("disassembly mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
	again, err := Disassemble(asm)
	if err != nil || again != got {
		t.Fatalf("disassembly is not deterministic: err=%v equal=%v", err, again == got)
	}
}

func TestDisassembleRejectsBadDirective(t *testing.T) {
	if _, err := Disassemble(".text\n.bogus 1\n"); err == nil || !strings.Contains(err.Error(), "unsupported directive") {
		t.Fatalf("expected unsupported directive error, got %v", err)
	}
}
