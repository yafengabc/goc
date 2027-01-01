package compiler

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"goc/core"
	"goc/core/interp"
	"goc/core/machine"
	"goc/core/riscv"
)

func normalizeNewlines(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func runInterpObserved(t *testing.T, src string, target *core.TargetInfo, optimize bool, externGlobals map[string][]byte) (int64, []byte, *interp.VM) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, target, "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if optimize {
		if err := optimizeCoreForMIR(mod); err != nil {
			t.Fatalf("optimizeCoreForMIR: %v", err)
		}
	}
	var out bytes.Buffer
	host := map[string]interp.HostFunc{
		"puts": func(vm *interp.VM, args []interp.Value) (any, error) {
			if len(args) != 1 {
				return nil, fmt.Errorf("puts expects 1 arg, got %d", len(args))
			}
			s, err := vm.ReadCString(args[0].Uint64(), 1<<12)
			if err != nil {
				return nil, err
			}
			out.WriteString(s)
			out.WriteByte('\n')
			return int32(len(s) + 1), nil
		},
	}
	vm, err := interp.New(mod, interp.Options{StackSize: 1 << 18, Host: host, ExternGlobals: externGlobals})
	if err != nil {
		t.Fatalf("interp.New: %v", err)
	}
	got, err := vm.Main()
	if err != nil {
		t.Fatalf("interp main: %v\n%s", err, mod.String())
	}
	return got, normalizeNewlines(out.Bytes()), vm
}

func runRV32Observed(t *testing.T, src string, optimize bool, externGlobals map[string][]byte) (uint32, []byte, *riscv.EmuResult) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.RV32(), "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if optimize {
		if err := optimizeCoreForMIR(mod); err != nil {
			t.Fatalf("optimizeCoreForMIR: %v", err)
		}
	}
	mir, err := riscv.LowerModule(mod)
	if err != nil {
		t.Fatalf("LowerModule: %v", err)
	}
	for _, fn := range mir.Functions {
		if fn != nil && !fn.External {
			machine.Optimize(fn)
		}
	}
	asm, err := riscv.EmitModule(mir)
	if err != nil {
		t.Fatalf("EmitModule: %v", err)
	}
	var out bytes.Buffer
	host := map[string]riscv.HostCall{
		"puts": func(state *riscv.EmuState, args [8]uint32) (uint32, error) {
			s, err := state.ReadCString(args[0], 1<<12)
			if err != nil {
				return 0, err
			}
			out.WriteString(s)
			out.WriteByte('\n')
			return uint32(len(s) + 1), nil
		},
	}
	res, err := riscv.RunAssemblyWithOptions(asm, "main", nil, riscv.EmuOptions{Host: host, Globals: externGlobals})
	if err != nil {
		t.Fatalf("RunAssemblyWithOptions: %v\n%s", err, asm)
	}
	return res.Return, normalizeNewlines(out.Bytes()), res
}

func readInterpGlobal(t *testing.T, vm *interp.VM, name string, n int) []byte {
	t.Helper()
	addr, ok := vm.GlobalAddr(name)
	if !ok {
		t.Fatalf("GlobalAddr(%s) missing", name)
	}
	b, err := vm.ReadMemory(addr, n)
	if err != nil {
		t.Fatalf("ReadMemory(%s): %v", name, err)
	}
	return b
}

func TestInterpreterMatchesStdoutAndMemorySentinels(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("x64 native execution requires Windows")
	}
	src := `
extern int puts(const char *s), msvcrt;
char hexbuf[9];
void puthex(unsigned x) {
    int i;
    for (i = 7; i >= 0; i--) {
        unsigned d = x & 15u;
        hexbuf[i] = (char)(d < 10u ? '0' + d : 'A' + (d - 10u));
        x >>= 4;
    }
    hexbuf[8] = 0;
    puts(hexbuf);
}
int arr[5] = {287454020, 0, 0, 0, 1432778632};
int main(void) {
    int i;
    arr[1] = arr[0] ^ 252645135;
    arr[2] = arr[1] * 3 + 7;
    arr[3] = arr[2] - arr[1];
    for (i = 0; i < 5; i++) puthex((unsigned)arr[i]);
    puts("sentinel-ok");
    return 17;
}`

	nativeExit, nativeOut := assembleAndRunIO(t, coreAsmFor(t, src))
	nativeOut = normalizeNewlines(nativeOut)
	ix, ixOut, ixVM := runInterpObserved(t, src, core.X86_64Windows(), false, nil)
	ixOpt, ixOptOut, _ := runInterpObserved(t, src, core.X86_64Windows(), true, nil)
	iv, ivOut, ivVM := runInterpObserved(t, src, core.RV32(), false, nil)
	rv, rvOut, rvRes := runRV32Observed(t, src, true, nil)

	if nativeExit != 17 || ix != 17 || ixOpt != 17 || iv != 17 || rv != 17 {
		t.Fatalf("exits: native=%d interp-x64=%d/%d interp-rv32=%d rv32=%d, want 17",
			nativeExit, ix, ixOpt, iv, rv)
	}
	for name, got := range map[string][]byte{
		"native":    nativeOut,
		"interp":    ixOut,
		"interpOpt": ixOptOut,
		"interpRV":  ivOut,
		"rv32":      rvOut,
	} {
		if !bytes.Equal(got, nativeOut) {
			t.Errorf("%s stdout = %q, want %q", name, got, nativeOut)
		}
	}

	ixMem := readInterpGlobal(t, ixVM, "arr", 20)
	ivMem := readInterpGlobal(t, ivVM, "arr", 20)
	rvMem, err := rvRes.GlobalBytes("arr", 20)
	if err != nil {
		t.Fatalf("RV32 GlobalBytes(arr): %v", err)
	}
	if !bytes.Equal(ixMem, ivMem) || !bytes.Equal(ixMem, rvMem) {
		t.Fatalf("arr memory differs: interp-x64=%v interp-rv32=%v rv32=%v", ixMem, ivMem, rvMem)
	}
	if got := binary.LittleEndian.Uint32(ixMem[0:]); got != 0x11223344 {
		t.Fatalf("head sentinel = 0x%08x, want 0x11223344", got)
	}
	if got := binary.LittleEndian.Uint32(ixMem[16:]); got != 0x55667788 {
		t.Fatalf("tail sentinel = 0x%08x, want 0x55667788", got)
	}
	var wantOut strings.Builder
	for i := 0; i < 5; i++ {
		fmt.Fprintf(&wantOut, "%08X\n", binary.LittleEndian.Uint32(ixMem[i*4:]))
	}
	wantOut.WriteString("sentinel-ok\n")
	if string(nativeOut) != wantOut.String() {
		t.Fatalf("stdout = %q, want %q", nativeOut, wantOut.String())
	}
}

func TestInterpreterMatchesExternalDataSymbol(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("x64 native execution requires Windows")
	}
	mainSrc := `
extern int puts(const char *s), msvcrt;
extern int ext[4];
char hexbuf[9];
void puthex(unsigned x) {
    int i;
    for (i = 7; i >= 0; i--) {
        unsigned d = x & 15u;
        hexbuf[i] = (char)(d < 10u ? '0' + d : 'A' + (d - 10u));
        x >>= 4;
    }
    hexbuf[8] = 0;
    puts(hexbuf);
}
int main(void) {
    int i;
    int sum = 0;
    for (i = 0; i < 4; i++) {
        ext[i] = ext[i] + (i + 1) * 10;
        sum = sum + ext[i];
    }
    for (i = 0; i < 4; i++) puthex((unsigned)ext[i]);
    return sum;
}`
	dataSrc := `
int ext[4] = {10, 20, 30, 40};`

	init := make([]byte, 16)
	for i, v := range []uint32{10, 20, 30, 40} {
		binary.LittleEndian.PutUint32(init[i*4:], v)
	}
	wantAfter := make([]byte, 16)
	for i, v := range []uint32{20, 40, 60, 80} {
		binary.LittleEndian.PutUint32(wantAfter[i*4:], v)
	}
	const wantStdout = "00000014\n00000028\n0000003C\n00000050\n"

	nativeExit, nativeOut := linkCoreObjectsWithUnitsArgsIO(t, false, nil, mainSrc, dataSrc)
	nativeOut = normalizeNewlines(nativeOut)
	if nativeExit != 200 || string(nativeOut) != wantStdout {
		t.Fatalf("native: exit=%d stdout=%q, want 200 and %q", nativeExit, nativeOut, wantStdout)
	}

	ix, ixOut, ixVM := runInterpObserved(t, mainSrc, core.X86_64Windows(), false, map[string][]byte{"ext": init})
	ixOpt, ixOptOut, _ := runInterpObserved(t, mainSrc, core.X86_64Windows(), true, map[string][]byte{"ext": init})
	iv, ivOut, ivVM := runInterpObserved(t, mainSrc, core.RV32(), false, map[string][]byte{"ext": init})
	rv, rvOut, rvRes := runRV32Observed(t, mainSrc, true, map[string][]byte{"ext": init})
	if ix != 200 || ixOpt != 200 || iv != 200 || rv != 200 {
		t.Fatalf("exits: interp=%d/%d interp-rv32=%d rv32=%d, want 200", ix, ixOpt, iv, rv)
	}
	for name, got := range map[string][]byte{
		"interp":    ixOut,
		"interpOpt": ixOptOut,
		"interpRV":  ivOut,
		"rv32":      rvOut,
	} {
		if string(got) != wantStdout {
			t.Errorf("%s stdout = %q, want %q", name, got, wantStdout)
		}
	}

	ixMem := readInterpGlobal(t, ixVM, "ext", 16)
	ivMem := readInterpGlobal(t, ivVM, "ext", 16)
	rvMem, err := rvRes.GlobalBytes("ext", 16)
	if err != nil {
		t.Fatalf("RV32 GlobalBytes(ext): %v", err)
	}
	if !bytes.Equal(ixMem, wantAfter) || !bytes.Equal(ivMem, wantAfter) || !bytes.Equal(rvMem, wantAfter) {
		t.Fatalf("ext after run: interp-x64=%v interp-rv32=%v rv32=%v, want %v",
			ixMem, ivMem, rvMem, wantAfter)
	}
}
