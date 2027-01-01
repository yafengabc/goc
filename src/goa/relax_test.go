package goa

import "testing"

func TestAutoRelaxLocalJumps(t *testing.T) {
	src := "section .text\n" +
		"start:\n" +
		"cmp eax, 1\n" +
		"jne .Lskip\n" +
		"jmp .Ldone\n" +
		".Lskip:\n" +
		"nop\n" +
		".Ldone:\n" +
		"ret\n"
	a := NewAssembler()
	a.autoRelax = true
	if err := a.Assemble(src); err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if len(a.fixups) != 2 {
		t.Fatalf("want 2 jump fixups, got %+v", a.fixups)
	}
	for _, f := range a.fixups {
		if !f.short {
			t.Errorf("fixup %+v should have relaxed to rel8", f)
		}
		loc, ok := a.syms[f.sym]
		if !ok {
			t.Fatalf("symbol %q not defined", f.sym)
		}
		if err := applyFixup(a.sections[f.sect], f, loc.off, 0, 0); err != nil {
			t.Fatalf("applyFixup(%+v): %v", f, err)
		}
	}
	want := []byte{0x83, 0xF8, 0x01, 0x75, 0x02, 0xEB, 0x01, 0x90, 0xC3}
	got := append([]byte(nil), a.sections[0].Data...)
	if len(got) != len(want) {
		t.Fatalf("text = % X, want % X", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("text = % X, want % X", got, want)
		}
	}
}

func TestAutoRelaxLeavesFarAndGlobalJumpsLong(t *testing.T) {
	far := "section .text\njmp .Lfar\n"
	for i := 0; i < 200; i++ {
		far += "nop\n"
	}
	far += ".Lfar:\nret\n"
	a := NewAssembler()
	a.autoRelax = true
	if err := a.Assemble(far); err != nil {
		t.Fatalf("assemble far: %v", err)
	}
	if len(a.fixups) != 1 || a.fixups[0].short {
		t.Fatalf("far jump fixup = %+v, want one long rel32 fixup", a.fixups)
	}

	global := "section .text\nglobal start\nstart:\njmp helper\nhelper:\nret\n"
	b := NewAssembler()
	b.autoRelax = true
	if err := b.Assemble(global); err != nil {
		t.Fatalf("assemble global: %v", err)
	}
	if len(b.fixups) != 1 || b.fixups[0].short {
		t.Fatalf("global-target jump fixup = %+v, want one long rel32 fixup", b.fixups)
	}
}
