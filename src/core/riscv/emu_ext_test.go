package riscv

import (
	"strings"
	"testing"
)

func TestEmulatorHostCallAndGlobals(t *testing.T) {
	asm := `
.data
msg:
.byte 104, 105, 0
.text
main:
  la a0, msg
  call puts
  mv t0, a0
  la t1, ext
  lw t2, 0(t1)
  add a0, t0, t2
  ret
`
	var out strings.Builder
	res, err := RunAssemblyWithOptions(asm, "main", nil, EmuOptions{
		Host: map[string]HostCall{
			"puts": func(state *EmuState, args [8]uint32) (uint32, error) {
				s, err := state.ReadCString(args[0], 64)
				if err != nil {
					return 0, err
				}
				out.WriteString(s)
				out.WriteByte('\n')
				return uint32(len(s) + 1), nil
			},
		},
		Globals: map[string][]byte{"ext": {41, 0, 0, 0}},
	})
	if err != nil {
		t.Fatalf("RunAssemblyWithOptions: %v", err)
	}
	if res.Return != 44 {
		t.Fatalf("return = %d, want 44", res.Return)
	}
	if out.String() != "hi\n" {
		t.Fatalf("host output = %q, want %q", out.String(), "hi\n")
	}
	if res.Steps == 0 {
		t.Fatal("Steps = 0")
	}
	got, err := res.GlobalBytes("ext", 4)
	if err != nil {
		t.Fatalf("GlobalBytes: %v", err)
	}
	if want := []byte{41, 0, 0, 0}; string(got) != string(want) {
		t.Fatalf("ext bytes = %v, want %v", got, want)
	}
	if _, ok := res.GlobalAddr("missing"); ok {
		t.Fatal("GlobalAddr(missing) unexpectedly succeeded")
	}
}

func TestEmulatorHostGlobalsRejectDuplicates(t *testing.T) {
	asm := `
.data
msg:
.byte 1, 0
.text
main:
  ret
`
	for _, globals := range []map[string][]byte{
		{"msg": {2, 0}},
		{"": {1}},
	} {
		if _, err := RunAssemblyWithOptions(asm, "main", nil, EmuOptions{Globals: globals}); err == nil {
			t.Fatalf("RunAssemblyWithOptions accepted globals %v", globals)
		}
	}
}
