package compiler

import (
	"strings"
	"testing"
)

func branchFixture(lines ...string) []Inst {
	out := make([]Inst, 0, len(lines))
	for _, ln := range lines {
		switch {
		case ln == "":
			continue
		case strings.HasSuffix(ln, ":"):
			out = append(out, Inst{Kind: instLabel, Text: ln})
		case strings.HasPrefix(ln, "RAW "):
			out = append(out, Inst{Kind: instRaw, Text: strings.TrimPrefix(ln, "RAW ")})
		default:
			out = append(out, Inst{Kind: instInstr, Text: "\t" + ln})
		}
	}
	return out
}

func branchTexts(insts []Inst) []string {
	out := make([]string, 0, len(insts))
	for _, in := range insts {
		out = append(out, strings.TrimSpace(in.Text))
	}
	return out
}

func branchWant(t *testing.T, insts []Inst, want ...string) {
	t.Helper()
	got := branchTexts(insts)
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

// jcc L; jmp M; L: is the shape codegen emits for an if/else or continue
// test. The unconditional jump folds into the inverted condition.
func TestBranchOptimizeInvertCondOverJmp(t *testing.T) {
	got := branchOptimize(branchFixture(
		"f:",
		"cmp rax, 0",
		"jne .Lelse1",
		"jmp .Lcont2",
		".Lelse1:",
		"mov rax, 1",
		".Lcont2:",
		"ret",
	))
	branchWant(t, got,
		"f:",
		"cmp rax, 0",
		"je .Lcont2",
		"mov rax, 1",
		".Lcont2:",
		"ret",
	)
}

func TestBranchOptimizeJumpChainAndDeadBlocks(t *testing.T) {
	got := branchOptimize(branchFixture(
		"f:",
		"jmp .L1",
		".L1:",
		"jmp .L2",
		"mov rax, 1",
		".L2:",
		"ret",
	))
	// The chain resolves, the trampoline and the dead mov are unreachable,
	// then jmp to the following label falls through.
	branchWant(t, got, "f:", "ret")
}

func TestBranchOptimizeJccAndJmpSameTarget(t *testing.T) {
	got := branchOptimize(branchFixture(
		"f:",
		"je .Lsame",
		"jmp .Lsame",
		".Lsame:",
		"ret",
	))
	branchWant(t, got, "f:", "ret")
}

func TestBranchOptimizeUnreachableAfterRetAndSelfLoop(t *testing.T) {
	got := branchOptimize(branchFixture(
		"f:",
		"cmp rax, 0",
		"je .Lloop",
		"ret",
		"mov rax, 9",
		".Lloop:",
		"jmp .Lloop",
	))
	branchWant(t, got,
		"f:",
		"cmp rax, 0",
		"je .Lloop",
		"ret",
		".Lloop:",
		"jmp .Lloop",
	)
}

func TestBranchOptimizeSkipsInlineAsm(t *testing.T) {
	in := branchFixture(
		"f:",
		"je .L1",
		"jmp .L2",
		".L1:",
		"RAW nop",
		"ret",
		".L2:",
		"ret",
	)
	got := branchOptimize(in)
	branchWant(t, got, branchTexts(in)...)
}

// loop decrements rcx; even when its destination is the fallthrough label it
// cannot be dropped.
func TestBranchOptimizeKeepsLoopInstruction(t *testing.T) {
	in := branchFixture(
		"f:",
		"loop .L1",
		".L1:",
		"ret",
	)
	got := branchOptimize(in)
	branchWant(t, got, "f:", "loop .L1", ".L1:", "ret")
}

func TestBranchOptimizeSwitchSkipFlag(t *testing.T) {
	old := branchOptSkip
	defer func() { branchOptSkip = old }()
	src := `int f(int a, int b) {
		int s = 0;
		if (a < b) s = 1;
		for (int i = 0; i < 4; i++) {
			if (i == 2) continue;
			s += i;
		}
		return s + b;
	}
	int main(void) { return f(1, 2); }`
	branchOptSkip = true
	off := genAsmOpt(t, src, 3)
	branchOptSkip = false
	on := genAsmOpt(t, src, 3)
	if off == on {
		t.Fatal("branch optimisation produced no code change")
	}
	countJmp := func(asm string) int {
		n := 0
		for _, ln := range strings.Split(asm, "\n") {
			s := strings.TrimSpace(ln)
			if strings.HasPrefix(s, "jmp ") {
				n++
			}
		}
		return n
	}
	if countJmp(on) >= countJmp(off) {
		t.Fatalf("branch optimisation did not reduce jmp count: off=%d on=%d", countJmp(off), countJmp(on))
	}
}
