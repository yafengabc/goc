package compiler

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"goc/core"
)

// peepholeCoreX64 performs a small set of register-liveness-checked assembly
// peepholes on compiler-generated functions. Functions containing inline
// assembly are left untouched. The rules only rewrite adjacent instructions
// whose semantic equivalence can be checked locally plus per-register CFG
// liveness:
//
//   - mov A,B; op A,x; mov C,A  ->  op C,x (+ mov A,C when A is still live)
//   - mov A,B; add/sub A,imm    ->  lea A,[B+imm]
//   - mov A,B; add A,imm; mov [A],src -> mov [B+imm],src (A dead)
//   - mov D,[mem]; op T,D       ->  op T,size [mem] (D dead)
//   - mov D,[mem]; test D,D     ->  cmp size [mem],0 (D dead)
//   - mov A,B; mov C,A          ->  mov C,B (A dead)
//   - add/sub R,1               ->  inc/dec R (flags dead)
//   - jcc L1; jmp L2; L1:       ->  j!cc L2; L1:
func peepholeCoreX64(asm string, m *core.Module) string {
	eligible := map[string]bool{}
	if m != nil {
		for _, fn := range m.Functions {
			if fn == nil || fn.External {
				continue
			}
			hasInlineAsm := false
			for _, b := range fn.Blocks {
				if b == nil {
					continue
				}
				for _, in := range b.Instrs {
					if in != nil && in.Op == core.OpInlineAsm {
						hasInlineAsm = true
						break
					}
				}
				if hasInlineAsm {
					break
				}
			}
			if !hasInlineAsm {
				eligible[asmIdent(fn.Name)] = true
			}
		}
	}
	if len(eligible) == 0 {
		return asm
	}
	lines := strings.Split(asm, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if name, ok := topLevelFunctionLabel(lines[i]); ok && eligible[name] {
			j := i + 1
			for j < len(lines) && !isTopLevelBoundary(lines[j]) {
				j++
			}
			// Large functions skip the liveness-driven fixpoint below because
			// recomputing CFG liveness after every single rewrite is too costly,
			// but local rules that only inspect adjacent instructions (and local
			// flag safety) remain safe and cheap. Apply them in one left-to-right
			// pass with bounded lookback so e.g. vfmt/tf128_fmt still get
			// mov+add->lea and inc/dec folding.
			if j-i > 500 {
				region := append([]string(nil), lines[i:j]...)
				region = peepholeFuncLocal(region)
				out = append(out, region...)
				i = j
				continue
			}
			region := append([]string(nil), lines[i:j]...)
			region = peepholeFunc(region)
			out = append(out, region...)
			i = j
			continue
		}
		out = append(out, lines[i])
		i++
	}
	return strings.Join(out, "\n")
}

func topLevelFunctionLabel(line string) (string, bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '.' || line[0] == ';' {
		return "", false
	}
	t := strings.TrimSpace(line)
	if !strings.HasSuffix(t, ":") {
		return "", false
	}
	return strings.TrimSuffix(t, ":"), true
}

func isTopLevelBoundary(line string) bool {
	if line == "" {
		return false
	}
	c := line[0]
	return c != ' ' && c != '\t' && c != '.'
}

// ---- register tables ----

var gprOrder = []string{"rax", "rbx", "rcx", "rdx", "rsi", "rdi", "rbp", "rsp",
	"r8", "r9", "r10", "r11", "r12", "r13", "r14", "r15"}

var gprBit = func() map[string]uint32 {
	m := map[string]uint32{}
	for i, r := range gprOrder {
		m[r] = uint32(1) << uint(i)
	}
	return m
}()

func regBit(fam string) uint32 { return gprBit[fam] }

type gprAliasInfo struct {
	fam  string
	bits int
}

var gprAlias = func() map[string]gprAliasInfo {
	m := map[string]gprAliasInfo{}
	add := func(fam string, bits int, names ...string) {
		for _, n := range names {
			m[n] = gprAliasInfo{fam: fam, bits: bits}
		}
	}
	add("rax", 64, "rax")
	add("rax", 32, "eax")
	add("rax", 16, "ax")
	add("rax", 8, "al", "ah")
	add("rbx", 64, "rbx")
	add("rbx", 32, "ebx")
	add("rbx", 16, "bx")
	add("rbx", 8, "bl", "bh")
	add("rcx", 64, "rcx")
	add("rcx", 32, "ecx")
	add("rcx", 16, "cx")
	add("rcx", 8, "cl", "ch")
	add("rdx", 64, "rdx")
	add("rdx", 32, "edx")
	add("rdx", 16, "dx")
	add("rdx", 8, "dl", "dh")
	add("rsi", 64, "rsi")
	add("rsi", 32, "esi")
	add("rsi", 16, "si")
	add("rsi", 8, "sil")
	add("rdi", 64, "rdi")
	add("rdi", 32, "edi")
	add("rdi", 16, "di")
	add("rdi", 8, "dil")
	add("rbp", 64, "rbp")
	add("rbp", 32, "ebp")
	add("rbp", 16, "bp")
	add("rbp", 8, "bpl")
	add("rsp", 64, "rsp")
	add("rsp", 32, "esp")
	add("rsp", 16, "sp")
	add("rsp", 8, "spl")
	for i := 8; i <= 15; i++ {
		fam := fmt.Sprintf("r%d", i)
		add(fam, 64, fam)
		add(fam, 32, fam+"d")
		add(fam, 16, fam+"w")
		add(fam, 8, fam+"b")
	}
	return m
}()

var gprTokenRe = func() *regexp.Regexp {
	keys := make([]string, 0, len(gprAlias))
	for k := range gprAlias {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return regexp.MustCompile(`\b(?:` + strings.Join(keys, "|") + `)\b`)
}()

func regMaskIn(s string) uint32 {
	var mask uint32
	for _, tok := range gprTokenRe.FindAllString(s, -1) {
		if info, ok := gprAlias[tok]; ok {
			mask |= regBit(info.fam)
		}
	}
	return mask
}

func pureReg(op string) (gprAliasInfo, bool) {
	t := strings.TrimSpace(op)
	if t == "" || strings.ContainsAny(t, " []") {
		return gprAliasInfo{}, false
	}
	info, ok := gprAlias[t]
	return info, ok
}

func widthReg(fam string, bits int) string {
	if bits == 64 {
		return fam
	}
	if bits == 32 {
		return gpr32Name(fam)
	}
	return fam
}

func isIntLiteral(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if t[0] == '-' || t[0] == '+' {
		t = t[1:]
	}
	if t == "" {
		return false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseIntLiteral(s string) (int64, bool) {
	t := strings.TrimSpace(s)
	if !isIntLiteral(t) {
		return 0, false
	}
	v, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func fitsInt32(v int64) bool {
	return v >= -2147483648 && v <= 2147483647
}

func formatMemOff(base string, off int64) string {
	if off > 0 {
		return fmt.Sprintf("[%s+%d]", base, off)
	}
	if off < 0 {
		return fmt.Sprintf("[%s-%d]", base, -off)
	}
	return "[" + base + "]"
}

// ---- line parsing ----

func splitInstr(line string) (mn string, ops []string, ok bool) {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, ";") || strings.HasSuffix(t, ":") {
		return "", nil, false
	}
	idx := strings.IndexAny(t, " \t")
	if idx < 0 {
		return strings.ToLower(t), nil, true
	}
	mn = strings.ToLower(t[:idx])
	rest := strings.TrimSpace(t[idx:])
	if rest == "" {
		return mn, nil, true
	}
	depth := 0
	start := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '[':
			depth++
		case ']':
			depth--
		case ',':
			if depth == 0 {
				ops = append(ops, strings.TrimSpace(rest[start:i]))
				start = i + 1
			}
		}
	}
	ops = append(ops, strings.TrimSpace(rest[start:]))
	return mn, ops, true
}

func instrReadsFlags(mn string) bool {
	if mn == "" || mn == "jmp" {
		return false
	}
	if strings.HasPrefix(mn, "j") || strings.HasPrefix(mn, "cmov") || strings.HasPrefix(mn, "set") {
		return true
	}
	switch mn {
	case "adc", "sbb", "rcl", "rcr", "cmc", "lahf":
		return true
	}
	return false
}

func flagsPreservingInstr(mn string) bool {
	if strings.HasPrefix(mn, "mov") || strings.HasPrefix(mn, "lea") || strings.HasPrefix(mn, "cvt") {
		return true
	}
	switch mn {
	case "push", "pop", "nop", "xchg", "not", "cdq", "cqo":
		return true
	}
	return false
}

// flagsSafeAfter reports whether removing a flag-writing instruction at idx
// cannot change any subsequent flag consumer: scanning forward, we must hit
// another flag writer (or control-flow boundary) before any flag reader.
func flagsSafeAfter(lines []string, idx int) bool {
	for k := idx + 1; k < len(lines); k++ {
		mn, _, ok := splitInstr(lines[k])
		if !ok {
			continue
		}
		if instrReadsFlags(mn) {
			return false
		}
		if flagsPreservingInstr(mn) {
			continue
		}
		// Any other instruction writes or clobbers flags (or is a
		// control-flow boundary before a fresh compare).
		return true
	}
	return true
}

// ---- liveness ----

func classifyInstr(mn string, ops []string, line string) (use, def uint32) {
	maskOfOps := func(os []string) uint32 {
		var m uint32
		for _, o := range os {
			m |= regMaskIn(o)
		}
		return m
	}
	if strings.HasPrefix(mn, "mov") || mn == "lea" || strings.HasPrefix(mn, "cvt") {
		if len(ops) == 0 {
			return 0, 0
		}
		use = maskOfOps(ops[1:])
		if info, ok := pureReg(ops[0]); ok {
			def = regBit(info.fam)
		} else {
			use |= regMaskIn(ops[0])
		}
		return use, def
	}
	switch mn {
	case "add", "sub", "xor", "and", "or", "imul", "shl", "shr", "sar",
		"inc", "dec", "neg", "not", "adc", "sbb":
		if len(ops) == 0 {
			return 0, 0
		}
		srcMask := maskOfOps(ops[1:])
		destInfo, destReg := pureReg(ops[0])
		if destReg {
			if len(ops) == 2 && (mn == "xor" || mn == "sub") {
				if srcInfo, ok := pureReg(ops[1]); ok && srcInfo.fam == destInfo.fam &&
					srcInfo.bits == destInfo.bits && (destInfo.bits == 32 || destInfo.bits == 64) {
					return 0, regBit(destInfo.fam)
				}
			}
			return regBit(destInfo.fam) | srcMask, regBit(destInfo.fam)
		}
		return regMaskIn(ops[0]) | srcMask, 0
	case "cmp", "test", "ucomiss", "ucomisd", "comiss", "comisd":
		return maskOfOps(ops), 0
	case "push":
		return maskOfOps(ops), 0
	case "pop":
		if len(ops) > 0 {
			if info, ok := pureReg(ops[0]); ok {
				return 0, regBit(info.fam)
			}
		}
		return 0, 0
	case "call":
		// Win64: integer args in rcx/rdx/r8/r9; rax,rcx,rdx,r8-r11 are
		// caller-saved (clobbered), other GPRs preserved.
		use = regBit("rcx") | regBit("rdx") | regBit("r8") | regBit("r9") | maskOfOps(ops)
		def = regBit("rax") | regBit("rcx") | regBit("rdx") |
			regBit("r8") | regBit("r9") | regBit("r10") | regBit("r11")
		return use, def
	case "ret":
		return regBit("rax"), 0
	case "cdq", "cqo":
		return regBit("rax"), regBit("rdx")
	case "idiv", "div":
		return regBit("rax") | regBit("rdx") | maskOfOps(ops),
			regBit("rax") | regBit("rdx")
	case "xchg":
		m := maskOfOps(ops)
		return m, m
	case "nop", "ud2":
		return 0, 0
	}
	if strings.HasPrefix(mn, "cmov") {
		if len(ops) > 0 {
			if info, ok := pureReg(ops[0]); ok {
				return regBit(info.fam) | maskOfOps(ops[1:]), regBit(info.fam)
			}
		}
		return maskOfOps(ops), 0
	}
	if strings.HasPrefix(mn, "set") {
		if len(ops) > 0 {
			if info, ok := pureReg(ops[0]); ok {
				return regBit(info.fam), 0
			}
		}
		return 0, 0
	}
	if mn != "" && (strings.HasPrefix(mn, "j") || mn == "call" || mn == "ret") {
		return 0, 0
	}
	// Conservative fallback: any mention keeps the register live.
	return regMaskIn(line), 0
}

func computeLiveness(lines []string) []uint32 {
	n := len(lines)
	use := make([]uint32, n)
	def := make([]uint32, n)
	mn := make([]string, n)
	ops := make([][]string, n)
	labels := map[string]int{}
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, ";") {
			continue
		}
		if strings.HasSuffix(t, ":") {
			labels[strings.TrimSuffix(t, ":")] = i
			continue
		}
		m, o, ok := splitInstr(ln)
		if !ok {
			continue
		}
		mn[i], ops[i] = m, o
		use[i], def[i] = classifyInstr(m, o, ln)
	}
	succ := func(i int) []int {
		m := mn[i]
		next := i + 1
		if next >= n {
			next = -1
		}
		switch {
		case m == "jmp":
			if len(ops[i]) > 0 {
				if p, ok := labels[strings.TrimSpace(ops[i][0])]; ok {
					return []int{p}
				}
			}
			return nil
		case m != "" && strings.HasPrefix(m, "j"):
			var s []int
			if next >= 0 {
				s = append(s, next)
			}
			if len(ops[i]) > 0 {
				if p, ok := labels[strings.TrimSpace(ops[i][0])]; ok {
					s = append(s, p)
				}
			}
			return s
		case m == "ret":
			return nil
		default:
			if next >= 0 {
				return []int{next}
			}
			return nil
		}
	}
	succs := make([][]int, n)
	for i := 0; i < n; i++ {
		succs[i] = succ(i)
	}
	liveIn := make([]uint32, n)
	liveOut := make([]uint32, n)
	for {
		changed := false
		for i := n - 1; i >= 0; i-- {
			var out uint32
			for _, s := range succs[i] {
				out |= liveIn[s]
			}
			in := use[i] | (out &^ def[i])
			if in != liveIn[i] || out != liveOut[i] {
				liveIn[i], liveOut[i] = in, out
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return liveOut
}

func deadAfter(liveOut []uint32, idx int, fam string) bool {
	if idx < 0 || idx >= len(liveOut) {
		return false
	}
	return liveOut[idx]&regBit(fam) == 0
}

// ---- rewrite driver ----

func peepholeFunc(lines []string) []string {
	lines = foldAlignPad(lines)
	const maxRounds = 500
	for round := 0; round < maxRounds; round++ {
		liveOut := computeLiveness(lines)
		found := false
		for i := 0; i < len(lines); i++ {
			if remove, repl, ok := matchPeephole(lines, i, liveOut); ok {
				next := make([]string, 0, len(lines)-remove+len(repl))
				next = append(next, lines[:i]...)
				next = append(next, repl...)
				next = append(next, lines[i+remove:]...)
				lines = next
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return lines
}

// peepholeFuncLocal is the bounded-work variant for large functions: it only
// applies rules that do not require CFG liveness, keeping compile time linear
// in the number of instructions.
func peepholeFuncLocal(lines []string) []string {
	lines = foldAlignPad(lines)
	for i := 0; i < len(lines); {
		var remove int
		var repl []string
		var ok bool
		if remove, repl, ok = matchMovAddLea(lines, i); !ok {
			if remove, repl, ok = matchGepBaseFold(lines, i); !ok {
				if remove, repl, ok = matchIncDec(lines, i); !ok {
					remove, repl, ok = matchBranchFold(lines, i)
				}
			}
		}
		if !ok {
			i++
			continue
		}
		next := make([]string, 0, len(lines)-remove+len(repl))
		next = append(next, lines[:i]...)
		next = append(next, repl...)
		next = append(next, lines[i+remove:]...)
		lines = next
		// Step back so a rewrite can expose a match with the preceding line,
		// but avoid re-matching the same spot forever if a rule ever emits a
		// pattern that triggers itself (all local rules strictly shorten).
		if i > 0 {
			i--
		}
	}
	return lines
}

// foldAlignPad turns a frameless function's `push rbp` alignment pad plus
// `sub rsp,N` into a single `sub rsp,N+8` (and reverts the matching epilogue),
// saving the one-byte push and pop. Only applied when rbp appears solely in
// that push/pop pair (so the function never uses a frame pointer or slots).
func foldAlignPad(lines []string) []string {
	pushIdx, popIdx := -1, -1
	rbpCount := 0
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, ";") || strings.HasSuffix(t, ":") {
			continue
		}
		mask := regMaskIn(t)
		if mask&regBit("rbp") == 0 {
			continue
		}
		// Count rbp-family tokens on this line.
		for _, tok := range gprTokenRe.FindAllString(t, -1) {
			if info, ok := gprAlias[tok]; ok && info.fam == "rbp" {
				rbpCount++
			}
		}
		if t == "push rbp" {
			pushIdx = i
		} else if t == "pop rbp" {
			popIdx = i
		}
	}
	if rbpCount != 2 || pushIdx < 0 || popIdx < 0 || pushIdx+1 >= len(lines) || popIdx-1 <= pushIdx {
		return lines
	}
	subMn, subOps, ok := splitInstr(lines[pushIdx+1])
	if !ok || subMn != "sub" || len(subOps) != 2 || strings.TrimSpace(subOps[0]) != "rsp" {
		return lines
	}
	n, ok := parseIntLiteral(subOps[1])
	if !ok || n <= 0 || n%16 != 0 || n+8 >= 4096 {
		return lines
	}
	addMn, addOps, ok := splitInstr(lines[popIdx-1])
	if !ok || addMn != "add" || len(addOps) != 2 || strings.TrimSpace(addOps[0]) != "rsp" {
		return lines
	}
	n2, ok := parseIntLiteral(addOps[1])
	if !ok || n2 != n {
		return lines
	}
	out := make([]string, 0, len(lines)-2)
	for i, ln := range lines {
		switch i {
		case pushIdx, popIdx:
			continue
		case pushIdx + 1:
			out = append(out, fmt.Sprintf("\tsub rsp, %d", n+8))
		case popIdx - 1:
			out = append(out, fmt.Sprintf("\tadd rsp, %d", n+8))
		default:
			out = append(out, ln)
		}
	}
	return out
}

func matchPeephole(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if remove, repl, ok := matchCopyOpCopy(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchStoreAddrFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchLeaStoreFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchLeaImmStoreFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchMovAddLea(lines, i); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchGepBaseFold(lines, i); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchLoadUseFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchMovImmAluFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchMovImmStoreFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchCopyChain(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchIncDec(lines, i); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchBranchFold(lines, i); ok {
		return remove, repl, ok
	}
	return 0, nil, false
}

// mov A,B; op A,x; mov C,A  ->  op C,x (+ mov A,C when A remains live)
func matchCopyOpCopy(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || len(ops1) != 2 {
		return 0, nil, false
	}
	switch mn1 {
	case "add", "sub", "xor", "and", "or", "imul", "shl", "shr", "sar":
	default:
		return 0, nil, false
	}
	d, ok := pureReg(ops1[0])
	if !ok || d.fam != a.fam || (d.bits != 32 && d.bits != 64) {
		return 0, nil, false
	}
	x := strings.TrimSpace(ops1[1])
	xFam := ""
	if xi, ok := pureReg(x); ok {
		xFam = xi.fam
	} else if !isIntLiteral(x) {
		return 0, nil, false
	}
	if xFam == a.fam {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "mov" || len(ops2) != 2 {
		return 0, nil, false
	}
	c, ok := pureReg(ops2[0])
	if !ok || c.bits != 64 || c.fam == a.fam {
		return 0, nil, false
	}
	dst2, ok := pureReg(ops2[1])
	if !ok || dst2.bits != 64 || dst2.fam != a.fam {
		return 0, nil, false
	}
	dead := deadAfter(liveOut, i+2, a.fam)
	if !dead {
		if c.fam != b.fam {
			return 0, nil, false
		}
		return 3, []string{
			fmt.Sprintf("\t%s %s, %s", mn1, widthReg(c.fam, d.bits), x),
			fmt.Sprintf("\tmov %s, %s", a.fam, c.fam),
		}, true
	}
	if c.fam == b.fam {
		return 3, []string{
			fmt.Sprintf("\t%s %s, %s", mn1, widthReg(c.fam, d.bits), x),
		}, true
	}
	if xFam == c.fam {
		return 0, nil, false
	}
	return 3, []string{
		fmt.Sprintf("\tmov %s, %s", c.fam, b.fam),
		fmt.Sprintf("\t%s %s, %s", mn1, widthReg(c.fam, d.bits), x),
	}, true
}

// mov A,B; add/sub A,imm  ->  lea A,[B+imm]
func matchMovAddLea(lines []string, i int) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || (mn1 != "add" && mn1 != "sub") || len(ops1) != 2 {
		return 0, nil, false
	}
	d, ok := pureReg(ops1[0])
	if !ok || d.fam != a.fam || (d.bits != 32 && d.bits != 64) {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops1[1])
	if !ok || imm == 0 {
		return 0, nil, false
	}
	off := imm
	if mn1 == "sub" {
		if imm == -2147483648 {
			return 0, nil, false
		}
		off = -imm
	}
	if !fitsInt32(off) {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i+1) {
		return 0, nil, false
	}
	dst := widthReg(a.fam, d.bits)
	return 2, []string{
		fmt.Sprintf("\tlea %s, %s", dst, formatMemOff(b.fam, off)),
	}, true
}

// mov A,B; add/sub A,imm; mov [A],src  ->  mov [B+imm],src  (A dead)
func matchStoreAddrFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || (mn1 != "add" && mn1 != "sub") || len(ops1) != 2 {
		return 0, nil, false
	}
	d, ok := pureReg(ops1[0])
	if !ok || d.fam != a.fam || d.bits != 64 {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops1[1])
	if !ok || imm == 0 {
		return 0, nil, false
	}
	off := imm
	if mn1 == "sub" {
		if imm == -2147483648 {
			return 0, nil, false
		}
		off = -imm
	}
	if !fitsInt32(off) {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "mov" || len(ops2) != 2 {
		return 0, nil, false
	}
	prefix, base, ok := splitMemOperand(ops2[0])
	if !ok || base != a.fam {
		return 0, nil, false
	}
	if regMaskIn(ops2[1])&regBit(a.fam) != 0 {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+2, a.fam) {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i+2) {
		return 0, nil, false
	}
	mem := formatMemOff(b.fam, off)
	if prefix != "" {
		mem = prefix + " " + mem
	}
	return 3, []string{
		fmt.Sprintf("\tmov %s, %s", mem, strings.TrimSpace(ops2[1])),
	}, true
}

// lea A,[mem]; mov [A],src  ->  mov [mem],src  (A dead)
// mov A,B; mov [A],src      ->  mov [B],src    (A dead)
func matchLeaStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || len(ops0) != 2 {
		return 0, nil, false
	}
	var a gprAliasInfo
	var newMem, prefix string
	switch mn0 {
	case "lea":
		a, ok = pureReg(ops0[0])
		if !ok || a.bits != 64 {
			return 0, nil, false
		}
		memPrefix, memText, ok := splitMemGeneric(ops0[1])
		if !ok || memPrefix != "" || regMaskIn(memText)&regBit(a.fam) != 0 {
			return 0, nil, false
		}
		newMem = memText
	case "mov":
		a, ok = pureReg(ops0[0])
		if !ok || a.bits != 64 {
			return 0, nil, false
		}
		b, ok := pureReg(ops0[1])
		if !ok || b.bits != 64 || b.fam == a.fam {
			return 0, nil, false
		}
		newMem = "[" + b.fam + "]"
	default:
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	prefix, base, ok := splitMemOperand(ops1[0])
	if !ok || base != a.fam {
		return 0, nil, false
	}
	src := strings.TrimSpace(ops1[1])
	if mask := regMaskIn(src); mask&regBit(a.fam) != 0 {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+1, a.fam) {
		return 0, nil, false
	}
	storeOp := newMem
	if prefix != "" {
		storeOp = prefix + " " + newMem
	}
	return 2, []string{
		fmt.Sprintf("\tmov %s, %s", storeOp, src),
	}, true
}

// lea A,[mem]; mov S,imm; mov dword [A],S -> mov dword [mem],imm
// (A and S dead, memory does not depend on A).
func matchLeaImmStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "lea" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 {
		return 0, nil, false
	}
	memPrefix, memText, ok := splitMemGeneric(ops0[1])
	if !ok || memPrefix != "" || regMaskIn(memText)&regBit(a.fam) != 0 {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	s, ok := pureReg(ops1[0])
	if !ok || s.bits != 32 || s.fam == a.fam {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops1[1])
	if !ok || imm < -2147483648 || imm > 4294967295 {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "mov" || len(ops2) != 2 {
		return 0, nil, false
	}
	prefix, base, ok := splitMemOperand(ops2[0])
	if !ok || prefix != "dword" || base != a.fam {
		return 0, nil, false
	}
	src, ok := pureReg(ops2[1])
	if !ok || src.bits != 32 || src.fam != s.fam {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+2, a.fam) || !deadAfter(liveOut, i+2, s.fam) {
		return 0, nil, false
	}
	return 3, []string{
		fmt.Sprintf("\tmov dword %s, %s", memText, strings.TrimSpace(ops1[1])),
	}, true
}

// mov S,imm; mov dword [mem],S -> mov dword [mem],imm  (S dead)
func matchMovImmStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	s, ok := pureReg(ops0[0])
	if !ok || s.bits != 32 {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops0[1])
	if !ok || imm == 0 || imm < -2147483648 || imm > 4294967295 {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	prefix, memText, ok := splitMemGeneric(ops1[0])
	if !ok || prefix != "dword" {
		return 0, nil, false
	}
	if regMaskIn(memText)&regBit(s.fam) != 0 {
		return 0, nil, false
	}
	src, ok := pureReg(ops1[1])
	if !ok || src.bits != 32 || src.fam != s.fam {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+1, s.fam) {
		return 0, nil, false
	}
	return 2, []string{
		fmt.Sprintf("\tmov dword %s, %s", memText, strings.TrimSpace(ops0[1])),
	}, true
}

// mov A,B; movsxd rcx,idx; lea A,[A+rcx*4] -> movsxd rcx,idx; lea A,[B+rcx*4]
// when the middle instruction does not touch A or B.
func matchGepBaseFold(lines []string, i int) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 == "call" || mn1 == "ret" || strings.HasPrefix(mn1, "j") {
		return 0, nil, false
	}
	maskAB := regBit(a.fam) | regBit(b.fam)
	use1, def1 := classifyInstr(mn1, ops1, lines[i+1])
	if (use1|def1)&maskAB != 0 {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "lea" || len(ops2) != 2 {
		return 0, nil, false
	}
	d, ok := pureReg(ops2[0])
	if !ok || d.bits != 64 || d.fam != a.fam {
		return 0, nil, false
	}
	mp, memText, ok := splitMemGeneric(ops2[1])
	if !ok || mp != "" {
		return 0, nil, false
	}
	toks := gprTokenRe.FindAllStringIndex(memText, -1)
	var aOccur []int
	for _, idx := range toks {
		tok := memText[idx[0]:idx[1]]
		if info, ok := gprAlias[tok]; ok && info.fam == a.fam {
			aOccur = append(aOccur, idx[0], idx[1])
		}
	}
	if len(aOccur) != 2 {
		return 0, nil, false
	}
	if memText[aOccur[0]:aOccur[1]] != a.fam {
		return 0, nil, false
	}
	newMem := memText[:aOccur[0]] + b.fam + memText[aOccur[1]:]
	return 3, []string{
		lines[i+1],
		fmt.Sprintf("\tlea %s, %s", a.fam, newMem),
	}, true
}

// splitMemGeneric splits an optional size prefix from a bracketed memory
// operand and returns both the prefix and the full "[...]" text.
func splitMemGeneric(op string) (prefix, mem string, ok bool) {
	t := strings.TrimSpace(op)
	open := strings.IndexByte(t, '[')
	closeIdx := strings.LastIndexByte(t, ']')
	if open < 0 || closeIdx < 0 || closeIdx != len(t)-1 || closeIdx <= open {
		return "", "", false
	}
	prefix = strings.TrimSpace(t[:open])
	switch prefix {
	case "", "byte", "word", "dword", "qword":
	default:
		return "", "", false
	}
	return prefix, t[open:], true
}

// splitMemOperand splits "dword [r8]" / "[r8]" into prefix + inner register,
// accepting only a bare register inside the brackets.
func splitMemOperand(op string) (prefix, base string, ok bool) {
	t := strings.TrimSpace(op)
	open := strings.IndexByte(t, '[')
	closeIdx := strings.LastIndexByte(t, ']')
	if open < 0 || closeIdx < 0 || closeIdx != len(t)-1 || closeIdx <= open {
		return "", "", false
	}
	prefix = strings.TrimSpace(t[:open])
	inside := strings.TrimSpace(t[open+1 : closeIdx])
	info, isReg := pureReg(inside)
	if !isReg {
		return "", "", false
	}
	switch prefix {
	case "", "byte", "word", "dword", "qword":
	default:
		return "", "", false
	}
	return prefix, info.fam, true
}

// mov S,imm; op T,S -> op T,imm when S is dead and the immediate encodes as
// an x86 ALU immediate (imm32 for 32-bit ops, sign-extended imm32 for 64-bit).
func matchMovImmAluFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	s, ok := pureReg(ops0[0])
	if !ok || (s.bits != 32 && s.bits != 64) {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops0[1])
	if !ok {
		return 0, nil, false
	}
	if s.bits == 32 {
		if imm < -2147483648 || imm > 4294967295 {
			return 0, nil, false
		}
	} else if imm < -2147483648 || imm > 2147483647 {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || len(ops1) != 2 {
		return 0, nil, false
	}
	switch mn1 {
	case "add", "sub", "xor", "and", "or", "cmp", "test", "imul":
	default:
		return 0, nil, false
	}
	t, ok := pureReg(ops1[0])
	if !ok || t.fam == s.fam || t.bits != s.bits {
		return 0, nil, false
	}
	src, ok := pureReg(ops1[1])
	if !ok || src.fam != s.fam || src.bits != s.bits {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+1, s.fam) {
		return 0, nil, false
	}
	return 2, []string{
		fmt.Sprintf("\t%s %s, %s", mn1, strings.TrimSpace(ops1[0]), strings.TrimSpace(ops0[1])),
	}, true
}

// mov D,[mem]; op T,D  ->  op T,[mem]  (and test D,D -> cmp [mem],0)
func matchLoadUseFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	d, ok := pureReg(ops0[0])
	if !ok || (d.bits != 32 && d.bits != 64) {
		return 0, nil, false
	}
	prefix, memText, ok := splitMemGeneric(ops0[1])
	if !ok || regMaskIn(memText)&regBit(d.fam) != 0 {
		return 0, nil, false
	}
	if prefix != "" {
		if d.bits == 32 && prefix != "dword" {
			return 0, nil, false
		}
		if d.bits == 64 && prefix != "qword" {
			return 0, nil, false
		}
	}
	if !deadAfter(liveOut, i+1, d.fam) {
		return 0, nil, false
	}
	size := "dword"
	if d.bits == 64 {
		size = "qword"
	}
	if prefix != "" {
		size = prefix
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || len(ops1) != 2 {
		return 0, nil, false
	}
	if mn1 == "cmp" {
		if t, ok := pureReg(ops1[0]); ok && t.fam == d.fam && (t.bits == 32 || t.bits == 64) {
			if d.bits == 32 && t.bits != 32 {
				return 0, nil, false
			}
			if _, ok := parseIntLiteral(ops1[1]); ok {
				cmpSize := "dword"
				if t.bits == 64 {
					cmpSize = "qword"
				}
				return 2, []string{
					fmt.Sprintf("\tcmp %s %s, %s", cmpSize, memText, strings.TrimSpace(ops1[1])),
				}, true
			}
			// mov D,[mem]; cmp D,S -> cmp [mem],S (memory destination form).
			if s, ok := pureReg(ops1[1]); ok && s.fam != d.fam && s.bits == d.bits {
				return 2, []string{
					fmt.Sprintf("\tcmp %s %s, %s", size, memText, strings.TrimSpace(ops1[1])),
				}, true
			}
			return 0, nil, false
		}
	}
	if mn1 == "test" {
		a, okA := pureReg(ops1[0])
		b, okB := pureReg(ops1[1])
		if !okA || !okB || a.fam != d.fam || b.fam != d.fam || a.bits != d.bits || b.bits != d.bits {
			return 0, nil, false
		}
		return 2, []string{
			fmt.Sprintf("\tcmp %s %s, 0", size, memText),
		}, true
	}
	switch mn1 {
	case "add", "sub", "xor", "and", "or", "cmp", "imul":
	default:
		return 0, nil, false
	}
	t, ok := pureReg(ops1[0])
	if !ok || t.fam == d.fam || t.bits != d.bits {
		return 0, nil, false
	}
	src, ok := pureReg(ops1[1])
	if !ok || src.fam != d.fam || src.bits != d.bits {
		return 0, nil, false
	}
	return 2, []string{
		fmt.Sprintf("\t%s %s, %s %s", mn1, strings.TrimSpace(ops1[0]), size, memText),
	}, true
}

// mov A,B; mov C,A  ->  mov C,B when A is dead (also handles a 32-bit
// zero-extending first move followed by a 64-bit copy).
func matchCopyChain(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a0, ok := pureReg(ops0[0])
	if !ok {
		return 0, nil, false
	}
	b0, ok := pureReg(ops0[1])
	if !ok {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	c, ok := pureReg(ops1[0])
	if !ok || c.bits != 64 {
		return 0, nil, false
	}
	src1, ok := pureReg(ops1[1])
	if !ok || src1.bits != 64 || src1.fam != a0.fam {
		return 0, nil, false
	}
	if c.fam == a0.fam || !deadAfter(liveOut, i+1, a0.fam) {
		return 0, nil, false
	}
	if a0.bits == 64 && b0.bits == 64 {
		if a0.fam == b0.fam {
			return 0, nil, false
		}
		if c.fam == b0.fam {
			return 2, nil, true
		}
		return 2, []string{
			fmt.Sprintf("\tmov %s, %s", c.fam, b0.fam),
		}, true
	}
	if a0.bits == 32 && b0.bits == 32 {
		// mov D32,S32 zero-extends D; copying the full 64-bit D afterwards
		// is exactly a 32-bit move into C (which zero-extends C).
		return 2, []string{
			fmt.Sprintf("\tmov %s, %s", widthReg(c.fam, 32), widthReg(b0.fam, 32)),
		}, true
	}
	return 0, nil, false
}

// add/sub R,1 -> inc/dec R when flags are dead.
func matchIncDec(lines []string, i int) (int, []string, bool) {
	mn, ops, ok := splitInstr(lines[i])
	if !ok || (mn != "add" && mn != "sub") || len(ops) != 2 {
		return 0, nil, false
	}
	r, ok := pureReg(ops[0])
	if !ok || (r.bits != 32 && r.bits != 64) {
		return 0, nil, false
	}
	imm, ok := parseIntLiteral(ops[1])
	if !ok {
		return 0, nil, false
	}
	op := ""
	if (mn == "add" && imm == 1) || (mn == "sub" && imm == -1) {
		op = "inc"
	} else if (mn == "sub" && imm == 1) || (mn == "add" && imm == -1) {
		op = "dec"
	} else {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i) {
		return 0, nil, false
	}
	return 1, []string{
		fmt.Sprintf("\t%s %s", op, strings.TrimSpace(ops[0])),
	}, true
}

var jccInvert = map[string]string{
	"je": "jne", "jne": "je",
	"jl": "jge", "jge": "jl",
	"jle": "jg", "jg": "jle",
	"jb": "jae", "jae": "jb",
	"jbe": "ja", "ja": "jbe",
	"jz": "jnz", "jnz": "jz",
	"js": "jns", "jns": "js",
	"jo": "jno", "jno": "jo",
	"jp": "jnp", "jnp": "jp",
	"jc": "jnc", "jnc": "jc",
}

// jcc L1; jmp L2; L1:  ->  j!cc L2; L1:
func matchBranchFold(lines []string, i int) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || len(ops0) != 1 {
		return 0, nil, false
	}
	inv, ok := jccInvert[mn0]
	if !ok {
		return 0, nil, false
	}
	l1 := strings.TrimSpace(ops0[0])
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "jmp" || len(ops1) != 1 {
		return 0, nil, false
	}
	l2 := strings.TrimSpace(ops1[0])
	labelLine := strings.TrimSpace(lines[i+2])
	if labelLine != l1+":" {
		return 0, nil, false
	}
	return 3, []string{
		fmt.Sprintf("\t%s %s", inv, l2),
		lines[i+2],
	}, true
}
