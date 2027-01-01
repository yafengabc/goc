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
			// The liveness-driven fixpoint now batches disjoint rewrites per
			// liveness pass and uses bitset transfer sets, so large functions
			// (vfmt/tf128_fmt/double_to_hex) can use the full rule set instead
			// of the local-only subset.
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
	isIdent := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	for i := 0; i < len(s); {
		if !isIdent(s[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(s) && isIdent(s[j]) {
			j++
		}
		if info, ok := gprAlias[s[i:j]]; ok {
			mask |= regBit(info.fam)
		}
		i = j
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
	lines = foldSharedEpilogues(lines)
	lines = foldSharedBranchBodies(lines)
	lines = foldSharedBranchSets(lines)
	lines = foldSetccMovzx(lines)
	lines = foldMovsxdLoad(lines)
	lines = foldRedundantSelfMovs(lines)
	const maxRounds = 500
	for round := 0; round < maxRounds; round++ {
		lines = foldStackReloads(lines)
		liveOut := computeLiveness(lines)
		out := make([]string, 0, len(lines))
		changed := false
		for i := 0; i < len(lines); {
			if remove, repl, ok := matchPeephole(lines, i, liveOut); ok && remove > 0 && i+remove <= len(lines) {
				out = append(out, repl...)
				i += remove
				changed = true
				continue
			}
			out = append(out, lines[i])
			i++
		}
		if !changed {
			lines = out
			break
		}
		lines = out
	}
	return lines
}

var stackSlotRe = regexp.MustCompile(`^\[rbp-\d+\]$`)

func instrWritesMemory(mn string, ops []string) bool {
	if len(ops) == 0 {
		return false
	}
	switch mn {
	case "cmp", "test", "ucomisd", "ucomiss", "comisd", "comiss", "lea":
		return false
	}
	return strings.Contains(ops[0], "[")
}

// foldSharedEpilogues merges repeated framed-function epilogues into one
// out-of-line copy reached by a short jump. Restoring callee-saved registers
// and popping rbp is otherwise emitted at every return site.
func foldSharedEpilogues(lines []string) []string {
	type epiOcc struct {
		start, end int // [start, end)
	}
	isTail := func(line string) bool {
		mn, ops, ok := splitInstr(line)
		if !ok || len(ops) == 0 {
			return false
		}
		switch mn {
		case "pop":
			_, ok := pureReg(ops[0])
			return ok
		case "add":
			return len(ops) == 2 && strings.TrimSpace(ops[0]) == "rsp"
		case "movdqa":
			return len(ops) == 2 && strings.HasPrefix(strings.TrimSpace(ops[0]), "xmm") &&
				strings.Contains(ops[1], "[rbp")
		}
		return false
	}
	groups := map[string][]epiOcc{}
	for i := 2; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "ret" {
			continue
		}
		var s int
		if strings.TrimSpace(lines[i-1]) == "pop rbp" && strings.TrimSpace(lines[i-2]) == "mov rsp, rbp" {
			s = i - 2
			for s > 1 && isTail(lines[s-1]) {
				s--
			}
		} else {
			s = i
			for s > 1 && isTail(lines[s-1]) {
				s--
			}
			// Fold non-rbp epilogues (rsp-frame or frameless) only when the
			// tail has at least two instructions before ret.
			if i-s < 2 {
				continue
			}
		}
		key := strings.Join(lines[s:i+1], "\n")
		groups[key] = append(groups[key], epiOcc{s, i + 1})
	}
	replace := map[int]epiOcc{}
	keepLabel := map[int]string{}
	hasShared := false
	for _, occs := range groups {
		if len(occs) < 2 {
			continue
		}
		last := occs[len(occs)-1]
		name := "epi"
		if len(lines) > 0 {
			if s, ok := topLevelFunctionLabel(lines[0]); ok && s != "" {
				name = s
			}
		}
		lbl := ".Lepi_" + name
		// Avoid colliding with an existing label in this region.
		for _, l := range lines {
			if strings.TrimSpace(l) == lbl+":" {
				lbl += "_x"
			}
		}
		keepLabel[last.start] = lbl + ":"
		hasShared = true
		for _, o := range occs[:len(occs)-1] {
			replace[o.start] = o
		}
	}
	if !hasShared {
		return lines
	}
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if lbl, ok := keepLabel[i]; ok {
			out = append(out, lbl)
		}
		if o, ok := replace[i]; ok {
			name := "epi"
			if len(lines) > 0 {
				if s, ok := topLevelFunctionLabel(lines[0]); ok && s != "" {
					name = s
				}
			}
			lbl := ".Lepi_" + name
			for _, l := range lines {
				if strings.TrimSpace(l) == lbl+":" {
					lbl += "_x"
				}
			}
			_ = o
			out = append(out, "\tjmp "+lbl)
			i = o.end
			continue
		}
		out = append(out, lines[i])
		i++
	}
	return out
}

// foldSharedBranchBodies merges chains of adjacent compare blocks that share
// an identical tail body and branch target. This is common for lowered
// short-circuit tests such as `c=='a' || c=='b' || ...` and for switch-like
// if-chains, where each test re-materializes the same phi/store sequence.
// The first block keeps the body; later tests just branch to a shared label
// and fall through to the next test.
func foldSharedBranchBodies(lines []string) []string {
	type cmpBlock struct {
		start, next int // [start, next) is the block, next is the following label
		label       string
		cmpReg      string
		jneTarget   string
		body        []string // includes the final jmp
		jmpTarget   string
	}
	usedLabels := map[string]bool{}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasSuffix(t, ":") {
			usedLabels[t] = true
		}
	}
	parseAt := func(i int) (cmpBlock, bool) {
		if i+3 >= len(lines) {
			return cmpBlock{}, false
		}
		labLine := lines[i]
		if labLine != strings.TrimSpace(labLine) || !strings.HasSuffix(labLine, ":") {
			return cmpBlock{}, false
		}
		mn, ops, ok := splitInstr(lines[i+1])
		if !ok || mn != "cmp" || len(ops) != 2 {
			return cmpBlock{}, false
		}
		if _, ok := pureReg(ops[0]); !ok {
			return cmpBlock{}, false
		}
		cmpReg := strings.TrimSpace(ops[0])
		mn, ops, ok = splitInstr(lines[i+2])
		if !ok || mn != "jne" || len(ops) != 1 {
			return cmpBlock{}, false
		}
		tgt := ops[0]
		j := i + 3
		for j < len(lines) {
			mn, ops, ok := splitInstr(lines[j])
			if !ok {
				return cmpBlock{}, false // label or comment inside body
			}
			if mn == "jmp" {
				if len(ops) != 1 || j == i+3 {
					return cmpBlock{}, false
				}
				break
			}
			if strings.HasPrefix(mn, "j") || mn == "ret" {
				return cmpBlock{}, false
			}
			j++
		}
		if j+1 >= len(lines) || strings.TrimSpace(lines[j+1]) != tgt+":" {
			return cmpBlock{}, false
		}
		_, jops, _ := splitInstr(lines[j])
		return cmpBlock{
			start:     i,
			next:      j + 1,
			label:     strings.TrimSuffix(labLine, ":"),
			cmpReg:    cmpReg,
			jneTarget: tgt,
			body:      lines[i+3 : j+1],
			jmpTarget: jops[0],
		}, true
	}
	sameBody := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	nextID := 0
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		first, ok := parseAt(i)
		if !ok {
			out = append(out, lines[i])
			i++
			continue
		}
		chain := []cmpBlock{first}
		pos := first.next
		for pos < len(lines) {
			nb, ok := parseAt(pos)
			if !ok || nb.label != chain[len(chain)-1].jneTarget ||
				nb.cmpReg != first.cmpReg || nb.jmpTarget != first.jmpTarget ||
				!sameBody(nb.body, first.body) {
				break
			}
			chain = append(chain, nb)
			pos = nb.next
		}
		if len(chain) < 2 {
			out = append(out, lines[i])
			i++
			continue
		}
		bodyLbl := ""
		for {
			bodyLbl = fmt.Sprintf(".Lshb%d", nextID)
			nextID++
			if !usedLabels[bodyLbl+":"] {
				usedLabels[bodyLbl+":"] = true
				break
			}
		}
		// First block: keep its compare and jne, then share its tail.
		out = append(out, lines[first.start:first.start+3]...)
		out = append(out, bodyLbl+":")
		out = append(out, first.body...)
		// Later blocks: test and jump into the shared tail; the false path
		// falls through to the next label.
		for _, cb := range chain[1:] {
			out = append(out, lines[cb.start], lines[cb.start+1], "\tje "+bodyLbl)
		}
		i = chain[len(chain)-1].next
	}
	return out
}

// flagsFreshAt reports whether the code at/after a label cannot read the
// incoming condition flags without writing them first.
func flagsFreshAt(lines []string, start int) bool {
	for k := start; k < len(lines); k++ {
		t := strings.TrimSpace(lines[k])
		if t == "" || strings.HasPrefix(t, ";") || strings.HasSuffix(t, ":") {
			continue
		}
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
		return true
	}
	return true
}

func bodyIgnoresEntryFlags(body []string) bool {
	return flagsFreshAt(body, 0)
}

// foldSharedBranchSets collapses a run of `cmp R, imm; je shared` tests
// produced by foldSharedBranchBodies into a single range check plus a 64-bit
// membership bit test. It only fires when the constant range fits in one
// 64-bit word, two scratch registers are dead at the chain entry, and the
// shared body does not consume the comparing flags.
func foldSharedBranchSets(lines []string) []string {
	live := computeLiveness(lines)
	refs := map[string]int{}
	for _, ln := range lines {
		mn, ops, ok := splitInstr(ln)
		if !ok || !strings.HasPrefix(mn, "j") || len(ops) != 1 {
			continue
		}
		refs[strings.TrimSpace(ops[0])]++
	}
	scratchOrder := []string{"rax", "rcx", "rdx", "r10", "r11", "r8", "r9",
		"rsi", "rdi", "rbx", "r13", "r14", "r15"}
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if i+5 >= len(lines) {
			out = append(out, lines[i])
			i++
			continue
		}
		lab1 := lines[i]
		if lab1 != strings.TrimSpace(lab1) || !strings.HasSuffix(lab1, ":") {
			out = append(out, lines[i])
			i++
			continue
		}
		mn, cOps, ok := splitInstr(lines[i+1])
		if !ok || mn != "cmp" || len(cOps) != 2 {
			out = append(out, lines[i])
			i++
			continue
		}
		rInfo, ok := pureReg(cOps[0])
		if !ok || (rInfo.bits != 32 && rInfo.bits != 64) {
			out = append(out, lines[i])
			i++
			continue
		}
		v0, ok := parseIntLiteral(cOps[1])
		if !ok {
			out = append(out, lines[i])
			i++
			continue
		}
		mn, jOps, ok := splitInstr(lines[i+2])
		if !ok || mn != "jne" || len(jOps) != 1 {
			out = append(out, lines[i])
			i++
			continue
		}
		jneTarget := strings.TrimSpace(jOps[0])
		bodyLab := lines[i+3]
		if bodyLab != strings.TrimSpace(bodyLab) || !strings.HasSuffix(bodyLab, ":") {
			out = append(out, lines[i])
			i++
			continue
		}
		bodyName := strings.TrimSuffix(bodyLab, ":")
		j := i + 4
		for j < len(lines) {
			bmn, _, bok := splitInstr(lines[j])
			if !bok {
				break
			}
			if bmn == "jmp" {
				break
			}
			if strings.HasPrefix(bmn, "j") || bmn == "ret" {
				break
			}
			j++
		}
		if j >= len(lines) {
			out = append(out, lines[i])
			i++
			continue
		}
		mn, mOps, ok := splitInstr(lines[j])
		if !ok || mn != "jmp" || len(mOps) != 1 {
			out = append(out, lines[i])
			i++
			continue
		}
		body := lines[i+4 : j+1]
		if len(body) < 1 || !bodyIgnoresEntryFlags(body) {
			out = append(out, lines[i])
			i++
			continue
		}
		// The first test's jne must enter the first `cmp; je` test block,
		// which lives right after the shared body.
		if j+1 >= len(lines) || !strings.HasSuffix(lines[j+1], ":") ||
			strings.TrimSuffix(strings.TrimSpace(lines[j+1]), ":") != jneTarget {
			out = append(out, lines[i])
			i++
			continue
		}
		vals := []int64{v0}
		pos := j + 1
		first := true
		okChain := true
		for pos+2 < len(lines) {
			labLine := lines[pos]
			if labLine != strings.TrimSpace(labLine) || !strings.HasSuffix(labLine, ":") {
				break
			}
			lname := strings.TrimSuffix(labLine, ":")
			cmn, cops, cok := splitInstr(lines[pos+1])
			if !cok || cmn != "cmp" || len(cops) != 2 || strings.TrimSpace(cops[0]) != strings.TrimSpace(cOps[0]) {
				break
			}
			emn, eops, eok := splitInstr(lines[pos+2])
			if !eok || emn != "je" || len(eops) != 1 || strings.TrimSpace(eops[0]) != bodyName {
				break
			}
			if first {
				if refs[lname] != 1 {
					okChain = false
					break
				}
			} else if refs[lname] != 0 {
				okChain = false
				break
			}
			v, vok := parseIntLiteral(cops[1])
			if !vok {
				okChain = false
				break
			}
			vals = append(vals, v)
			first = false
			pos += 3
		}
		if !okChain || len(vals) < 4 || pos >= len(lines) ||
			lines[pos] != strings.TrimSpace(lines[pos]) || !strings.HasSuffix(lines[pos], ":") {
			out = append(out, lines[i])
			i++
			continue
		}
		nextLbl := strings.TrimSuffix(strings.TrimSpace(lines[pos]), ":")
		if !flagsFreshAt(lines, pos) {
			out = append(out, lines[i])
			i++
			continue
		}
		min, max := vals[0], vals[0]
		for _, v := range vals[1:] {
			if v < min {
				min = v
			}
			if v > max {
				max = v
			}
		}
		if max-min > 63 || !fitsInt32(min) || !fitsInt32(max) {
			out = append(out, lines[i])
			i++
			continue
		}
		// Need two dead scratch registers, distinct from the compared reg.
		var scratches []string
		deadMask := live[i+1] // live after the first cmp
		for _, fam := range scratchOrder {
			if fam == rInfo.fam || fam == "rsp" || fam == "rbp" {
				continue
			}
			if deadMask&regBit(fam) == 0 {
				scratches = append(scratches, fam)
			}
		}
		if len(scratches) < 2 {
			out = append(out, lines[i])
			i++
			continue
		}
		idxReg, maskReg := scratches[0], scratches[1]
		idxW := widthReg(idxReg, rInfo.bits)
		if rInfo.bits != 32 && rInfo.bits != 64 {
			idxW = idxReg
		}
		// Build membership mask over [min, max].
		var mask uint64
		for _, v := range vals {
			mask |= uint64(1) << uint(v-min)
		}
		out = append(out, lines[i])
		base := rInfo.fam
		if min > 0 {
			out = append(out, fmt.Sprintf("\tlea %s, [%s-%d]", idxW, base, min))
		} else if min < 0 {
			out = append(out, fmt.Sprintf("\tlea %s, [%s+%d]", idxW, base, -min))
		} else {
			out = append(out, fmt.Sprintf("\tlea %s, [%s]", idxW, base))
		}
		out = append(out, fmt.Sprintf("\tcmp %s, %d", idxW, max-min))
		out = append(out, "\tja "+nextLbl)
		if mask <= 0xffffffff {
			out = append(out, fmt.Sprintf("\tmov %s, %d", widthReg(maskReg, 32), mask))
		} else {
			out = append(out, fmt.Sprintf("\tmov %s, %d", maskReg, mask))
		}
		out = append(out, fmt.Sprintf("\tbt %s, %s", maskReg, idxReg))
		out = append(out, "\tjnc "+nextLbl)
		out = append(out, bodyLab)
		out = append(out, body...)
		i = pos
	}
	return out
}

// foldSetccMovzx rewrites `cmp/test X; setcc al; movzx eax, al` into
// `xor eax, eax; cmp/test X; setcc al` when X does not mention the rax
// family. The xor is placed before the flag setter so its flags are still the
// ones setcc reads; it clears the upper 24 bits that movzx was clearing, saving
// one byte per boolean materialization.
func foldSetccMovzx(lines []string) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if i+2 < len(lines) {
			pmn, _, pok := splitInstr(lines[i])
			smn, sops, sok := splitInstr(lines[i+1])
			mmn, mops, mok := splitInstr(lines[i+2])
			if pok && sok && mok && isSimpleFlagSetter(pmn) &&
				len(sops) == 1 && strings.TrimSpace(sops[0]) == "al" &&
				mmn == "movzx" && len(mops) == 2 &&
				strings.TrimSpace(mops[0]) == "eax" && strings.TrimSpace(mops[1]) == "al" &&
				strings.HasPrefix(smn, "set") &&
				regMaskIn(lines[i])&regBit("rax") == 0 {
				out = append(out, "\txor eax, eax")
				out = append(out, lines[i], lines[i+1])
				i += 3
				continue
			}
		}
		out = append(out, lines[i])
		i++
	}
	return out
}

func isSimpleFlagSetter(mn string) bool {
	switch mn {
	case "cmp", "test", "ucomisd", "ucomiss", "comisd", "comiss":
		return true
	}
	return false
}

// foldMovsxdLoad folds `mov R64, [mem]; movsxd R64, R32` into
// `movsxd R64, dword [mem]` (loading 32 bits and sign-extending directly).
func foldMovsxdLoad(lines []string) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if i+1 < len(lines) {
			mn, ops, ok := splitInstr(lines[i])
			mn2, ops2, ok2 := splitInstr(lines[i+1])
			if ok && ok2 && mn == "mov" && len(ops) == 2 && mn2 == "movsxd" && len(ops2) == 2 {
				d1, okd1 := pureReg(ops[0])
				d2, okd2 := pureReg(ops2[0])
				s2, oks2 := pureReg(ops2[1])
				mem := strings.TrimSpace(ops[1])
				if okd1 && okd2 && oks2 && d1.bits == 64 && d2.bits == 64 &&
					s2.bits == 32 && d1.fam == d2.fam && d1.fam == s2.fam &&
					strings.HasPrefix(mem, "[") && strings.HasSuffix(mem, "]") {
					out = append(out, fmt.Sprintf("\tmovsxd %s, dword %s", strings.TrimSpace(ops2[0]), mem))
					i += 2
					continue
				}
			}
		}
		out = append(out, lines[i])
		i++
	}
	return out
}

// foldRedundantSelfMovs removes no-op 64-bit self moves and 32-bit self moves
// whose zero-extension is already guaranteed by the previous writer. It also
// turns `mov R64, S64; mov R32, R32` into `mov R32, S32` and folds a 64-bit
// memory load feeding a later 32-bit self move into a dword load.
func foldRedundantSelfMovs(lines []string) []string {
	lines = foldLoadSelfMovGap(lines)
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		mn, ops, ok := splitInstr(lines[i])
		if ok && mn == "mov" && len(ops) == 2 {
			d, okd := pureReg(ops[0])
			s, oks := pureReg(ops[1])
			if okd && oks && d.fam == s.fam && d.bits == s.bits {
				if d.bits == 64 {
					continue
				}
				if d.bits == 32 && len(out) > 0 {
					pmn, pops, pok := splitInstr(out[len(out)-1])
					if pok && is32BitZeroExtWrite(pmn, pops, d.fam) {
						continue
					}
					if pok && pmn == "mov" && len(pops) == 2 {
						pd, okpd := pureReg(pops[0])
						ps, okps := pureReg(pops[1])
						if okpd && okps && pd.bits == 64 && ps.bits == 64 && pd.fam == d.fam {
							out[len(out)-1] = fmt.Sprintf("\tmov %s, %s", widthReg(d.fam, 32), widthReg(ps.fam, 32))
							continue
						}
					}
				}
			}
		}
		out = append(out, lines[i])
	}
	return out
}

func is32BitZeroExtWrite(mn string, ops []string, fam string) bool {
	if len(ops) == 0 {
		return false
	}
	d, ok := pureReg(ops[0])
	if !ok || d.fam != fam || d.bits != 32 {
		return false
	}
	switch mn {
	case "mov", "lea", "add", "sub", "and", "or", "xor", "imul",
		"shl", "shr", "sar", "inc", "dec", "neg", "not",
		"movzx", "movsx", "movsxd":
		return true
	}
	return false
}

// foldLoadSelfMovGap folds `mov R64, [mem]; ...; mov R32, R32` when the lines
// between neither read nor write R's family: the 64-bit load plus 32-bit
// zero-extension is exactly a dword load into R32.
func foldLoadSelfMovGap(lines []string) []string {
	skip := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		if skip[i] {
			continue
		}
		mn, ops, ok := splitInstr(lines[i])
		if !ok || mn != "mov" || len(ops) != 2 {
			continue
		}
		d, okd := pureReg(ops[0])
		mem := strings.TrimSpace(ops[1])
		if !okd || d.bits != 64 || !strings.HasPrefix(mem, "[") || !strings.HasSuffix(mem, "]") {
			continue
		}
		for k := i + 1; k < len(lines) && k <= i+5; k++ {
			smn, sops, sok := splitInstr(lines[k])
			if !sok {
				break
			}
			if smn == "mov" && len(sops) == 2 {
				sd, okd2 := pureReg(sops[0])
				ss, oks2 := pureReg(sops[1])
				if okd2 && oks2 && sd.bits == 32 && ss.bits == 32 &&
					sd.fam == d.fam && ss.fam == d.fam {
					lines[i] = fmt.Sprintf("\tmov %s, dword %s", widthReg(d.fam, 32), mem)
					skip[k] = true
					break
				}
			}
			if strings.HasPrefix(smn, "j") || smn == "call" || smn == "ret" ||
				smn == "push" || smn == "pop" {
				break
			}
			use, def := classifyInstr(smn, sops, lines[k])
			if (use|def)&regBit(d.fam) != 0 {
				break
			}
		}
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if !skip[i] {
			out = append(out, line)
		}
	}
	return out
}

// foldStackReloads forwards a 64-bit stack-slot store to later loads in the
// same straight-line region: mov [rbp-N],S; ...; mov D,[rbp-N] becomes
// mov D,S (or vanishes when D==S). Any branch, label, call, unknown memory
// write, or write to S ends the tracked value. This targets spill reloads that
// the emitter inserts after the IR peephole has already run.
func foldStackReloads(lines []string) []string {
	out := make([]string, 0, len(lines))
	cache := map[string]string{}
	clearCache := func() {
		if len(cache) != 0 {
			cache = map[string]string{}
		}
	}
	invalidate := func(def uint32) {
		if def == 0 {
			return
		}
		for k, fam := range cache {
			if def&regBit(fam) != 0 {
				delete(cache, k)
			}
		}
	}
	for _, line := range lines {
		mn, ops, ok := splitInstr(line)
		if !ok {
			clearCache()
			out = append(out, line)
			continue
		}
		if mn == "call" || mn == "ret" || mn == "push" || mn == "pop" || strings.HasPrefix(mn, "j") {
			clearCache()
			out = append(out, line)
			continue
		}
		if mn == "mov" && len(ops) == 2 {
			d := strings.TrimSpace(ops[0])
			s := strings.TrimSpace(ops[1])
			if stackSlotRe.MatchString(s) && !strings.Contains(d, "[") {
				if dr, ok := pureReg(d); ok && dr.bits == 64 {
					if sf, hit := cache[s]; hit {
						if sf == dr.fam {
							continue
						}
						invalidate(regBit(dr.fam))
						out = append(out, fmt.Sprintf("\tmov %s, %s", dr.fam, widthReg(sf, 64)))
						continue
					}
					invalidate(regBit(dr.fam))
					out = append(out, line)
					continue
				}
			}
			if stackSlotRe.MatchString(d) {
				if sr, ok := pureReg(s); ok && sr.bits == 64 {
					cache[d] = sr.fam
					out = append(out, line)
					continue
				}
				clearCache()
				out = append(out, line)
				continue
			}
		}
		_, def := classifyInstr(mn, ops, line)
		invalidate(def)
		if instrWritesMemory(mn, ops) {
			clearCache()
		}
		out = append(out, line)
	}
	return out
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
	if remove, repl, ok := matchCopyUseFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchCopyDefineUseFold(lines, i); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchDeadMov(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchStackNoopStore(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchLoadRMWStore(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchStoreRunFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchIndexedStoreFold(lines, i, liveOut); ok {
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
	if remove, repl, ok := matchGepAddRegFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchGepAddMemFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchGepLoadAddMem(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchSelfMovsxByte(lines, i, liveOut); ok {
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
	if remove, repl, ok := matchCopyImmStoreFold(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchBitcastStoreLoad(lines, i); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchDeadLea(lines, i, liveOut); ok {
		return remove, repl, ok
	}
	if remove, repl, ok := matchIncChain(lines, i); ok {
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

// Collapse a run of unrolled indexed byte stores:
//
//	lea T1,[I+1]; movsxd C,Id; mov byte [B+C],c0
//	lea T2,[T1+1]; movsxd C,T1d; mov byte [B+C],c1 ...
//
// into one sign-extension, one final length update and one store per byte
// with a displacement. Only applies when the scratch index C and all
// intermediate index registers are dead after the run.
func matchStoreRunFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	parseTriplet := func(at int, expectPrev string) (next, scratch, base string, imm int64, nextReg gprAliasInfo, ok bool) {
		if at+2 >= len(lines) {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		mn0, ops0, ok0 := splitInstr(lines[at])
		if !ok0 || mn0 != "lea" || len(ops0) != 2 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		t, ok0 := pureReg(ops0[0])
		if !ok0 || t.bits != 32 || t.fam == "rsp" || t.fam == "rbp" {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		mem := strings.TrimSpace(ops0[1])
		if len(mem) < 4 || mem[0] != '[' || mem[len(mem)-1] != ']' {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		inside := strings.TrimSpace(mem[1 : len(mem)-1])
		plus := strings.LastIndexByte(inside, '+')
		if plus < 0 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		breg, ok0 := pureReg(strings.TrimSpace(inside[:plus]))
		if !ok0 || breg.bits != 64 || breg.fam == "rsp" || breg.fam == "rbp" {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		step, ok0 := parseIntLiteral(strings.TrimSpace(inside[plus+1:]))
		if !ok0 || step != 1 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		if expectPrev != "" && breg.fam != expectPrev {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		mn1, ops1, ok1 := splitInstr(lines[at+1])
		if !ok1 || mn1 != "movsxd" || len(ops1) != 2 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		c, ok1 := pureReg(ops1[0])
		if !ok1 || c.bits != 64 || c.fam == "rsp" || c.fam == "rbp" {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		src, ok1 := pureReg(ops1[1])
		if !ok1 || src.bits != 32 || src.fam != breg.fam {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		mn2, ops2, ok2 := splitInstr(lines[at+2])
		if !ok2 || mn2 != "mov" || len(ops2) != 2 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		dst := strings.TrimSpace(ops2[0])
		open := strings.IndexByte(dst, '[')
		closeIdx := strings.LastIndexByte(dst, ']')
		if open < 0 || closeIdx != len(dst)-1 || strings.TrimSpace(dst[:open]) != "byte" {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		inner := strings.TrimSpace(dst[open+1 : closeIdx])
		parts := strings.Split(inner, "+")
		if len(parts) != 2 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		x, ok2 := pureReg(strings.TrimSpace(parts[0]))
		y, ok3 := pureReg(strings.TrimSpace(parts[1]))
		if !ok2 || !ok3 || x.bits != 64 || y.bits != 64 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		var b gprAliasInfo
		switch {
		case x.fam == c.fam:
			b = y
		case y.fam == c.fam:
			b = x
		default:
			return "", "", "", 0, gprAliasInfo{}, false
		}
		if b.fam == c.fam || b.fam == breg.fam || b.fam == t.fam {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		immv, ok2 := parseIntLiteral(strings.TrimSpace(ops2[1]))
		if !ok2 {
			return "", "", "", 0, gprAliasInfo{}, false
		}
		return t.fam, c.fam, b.fam, immv, t, true
	}
	start := i
	firstMn, firstOps, ok := splitInstr(lines[start])
	if !ok || firstMn != "lea" || len(firstOps) != 2 {
		return 0, nil, false
	}
	// Parse the initial index from the first triplet separately.
	mem := strings.TrimSpace(firstOps[1])
	if len(mem) < 4 || mem[0] != '[' || mem[len(mem)-1] != ']' {
		return 0, nil, false
	}
	inside := strings.TrimSpace(mem[1 : len(mem)-1])
	plus := strings.LastIndexByte(inside, '+')
	if plus < 0 {
		return 0, nil, false
	}
	initIdx, ok := pureReg(strings.TrimSpace(inside[:plus]))
	if !ok || initIdx.bits != 64 || initIdx.fam == "rsp" || initIdx.fam == "rbp" {
		return 0, nil, false
	}
	if st, ok := parseIntLiteral(strings.TrimSpace(inside[plus+1:])); !ok || st != 1 {
		return 0, nil, false
	}
	var (
		cu      string
		cb      string
		prev    = initIdx.fam
		immList []int64
		regs    []string
		lastC   string
		lastB   string
	)
	at := start
	for {
		next, scratch, base, imm, _, ok := parseTriplet(at, prev)
		if !ok {
			break
		}
		if at == start {
			cu = scratch
			cb = base
		} else if scratch != cu || base != cb {
			return 0, nil, false
		}
		if scratch == initIdx.fam || base == initIdx.fam || scratch == base {
			return 0, nil, false
		}
		immList = append(immList, imm)
		regs = append(regs, next)
		lastC, lastB = scratch, base
		prev = next
		at += 3
	}
	_ = lastC
	_ = lastB
	k := len(immList)
	if k < 2 {
		return 0, nil, false
	}
	finalReg := regs[k-1]
	if finalReg == cu || finalReg == cb {
		return 0, nil, false
	}
	// The initial index must not be overwritten by an intermediate step.
	for j := 0; j < k-1; j++ {
		if regs[j] == initIdx.fam {
			return 0, nil, false
		}
		if regs[j] != finalReg && !deadAfter(liveOut, at-1, regs[j]) {
			return 0, nil, false
		}
	}
	if !deadAfter(liveOut, at-1, cu) {
		return 0, nil, false
	}
	if regs[k-2] == cu || regs[k-2] == cb {
		return 0, nil, false
	}
	repl := make([]string, 0, 2+k)
	repl = append(repl, fmt.Sprintf("\tmovsxd %s, %s", widthReg(cu, 64), widthReg(initIdx.fam, 32)))
	if !deadAfter(liveOut, at-1, finalReg) {
		repl = append(repl, fmt.Sprintf("\tlea %s, [%s+%d]", widthReg(finalReg, 32), initIdx.fam, k))
	}
	for j, imm := range immList {
		addr := "[" + cb + "+" + cu
		if j != 0 {
			addr += fmt.Sprintf("+%d", j)
		}
		addr += "]"
		repl = append(repl, fmt.Sprintf("\tmov byte %s, %d", addr, imm))
	}
	return at - start, repl, true
}

// mov A,B; movsxd C,idx; add A,C; mov [A],src -> movsxd C,idx; mov [B+C],src
// (A dead, flags dead). This is the address calculation for an unrolled
// store to base[idx].
func matchIndexedStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+3 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam || b.fam == "rsp" || b.fam == "rbp" {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "movsxd" || len(ops1) != 2 {
		return 0, nil, false
	}
	c, ok := pureReg(ops1[0])
	if !ok || c.bits != 64 || c.fam == a.fam || c.fam == b.fam || c.fam == "rsp" || c.fam == "rbp" {
		return 0, nil, false
	}
	x, ok := pureReg(ops1[1])
	if !ok || x.bits != 32 {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "add" || len(ops2) != 2 {
		return 0, nil, false
	}
	ad, ok := pureReg(ops2[0])
	as, ok2 := pureReg(ops2[1])
	if !ok || !ok2 || ad.bits != 64 || ad.fam != a.fam || as.bits != 64 || as.fam != c.fam {
		return 0, nil, false
	}
	mn3, ops3, ok := splitInstr(lines[i+3])
	if !ok || mn3 != "mov" || len(ops3) != 2 {
		return 0, nil, false
	}
	dest := strings.TrimSpace(ops3[0])
	open := strings.IndexByte(dest, '[')
	closeIdx := strings.LastIndexByte(dest, ']')
	if open < 0 || closeIdx != len(dest)-1 || closeIdx <= open {
		return 0, nil, false
	}
	prefix := strings.TrimSpace(dest[:open])
	switch prefix {
	case "", "byte", "word", "dword", "qword":
	default:
		return 0, nil, false
	}
	inside, ok := pureReg(strings.TrimSpace(dest[open+1 : closeIdx]))
	if !ok || inside.bits != 64 || inside.fam != a.fam {
		return 0, nil, false
	}
	if regMaskIn(ops3[1])&regBit(a.fam) != 0 {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+3, a.fam) || !flagsSafeAfter(lines, i+2) {
		return 0, nil, false
	}
	mem := "[" + b.fam + "+" + c.fam + "]"
	if prefix != "" {
		mem = prefix + " " + mem
	}
	return 4, []string{
		lines[i+1],
		fmt.Sprintf("\tmov %s, %s", mem, strings.TrimSpace(ops3[1])),
	}, true
}

// mov A,B; ...next uses A...  ->  ...next uses B...  when A is dead after
// the next instruction, A is not defined by it, and all references to A in
// it use the same register width. This removes allocator/phi copies before
// tests, compares, stores, and simple ALU ops.
func matchCopyUseFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || (a.bits != 32 && a.bits != 64) || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != a.bits || b.fam == "rsp" || b.fam == "rbp" {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+1, a.fam) {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || len(ops1) == 0 {
		return 0, nil, false
	}
	switch mn1 {
	case "mov", "test", "cmp", "add", "sub", "xor", "and", "or", "imul",
		"lea", "push", "movsx", "movzx", "movsxd", "movss", "movsd", "movd", "movq":
	default:
		return 0, nil, false
	}
	_, def1 := classifyInstr(mn1, ops1, lines[i+1])
	if def1&regBit(a.fam) != 0 {
		return 0, nil, false
	}
	aReg := widthReg(a.fam, a.bits)
	line := lines[i+1]
	idxs := gprTokenRe.FindAllStringIndex(line, -1)
	if len(idxs) == 0 {
		return 0, nil, false
	}
	found := false
	type tokRepl struct {
		start, end int
		text       string
	}
	var repls []tokRepl
	for _, ix := range idxs {
		tok := line[ix[0]:ix[1]]
		info, ok := gprAlias[tok]
		if !ok || info.fam != a.fam {
			continue
		}
		// A wider copy preserves every narrower low subregister, so the
		// consumer may read r8d/r8b even when the copy was 64-bit.
		if tok != aReg && tok != widthReg(a.fam, info.bits) {
			return 0, nil, false
		}
		if info.bits > a.bits {
			return 0, nil, false
		}
		found = true
		repls = append(repls, tokRepl{ix[0], ix[1], widthReg(b.fam, info.bits)})
	}
	if !found {
		return 0, nil, false
	}
	var sb strings.Builder
	last := 0
	for _, r := range repls {
		sb.WriteString(line[last:r.start])
		sb.WriteString(r.text)
		last = r.end
	}
	sb.WriteString(line[last:])
	return 2, []string{sb.String()}, true
}

// mov A,B; op A, <expr using A> where op is a fresh-destination instruction
// (mov/movsx/movzx/movsxd/lea) -> op A, <expr using B>. The copy is removed
// because the second instruction overwrites A without reading its old value.
func matchCopyDefineUseFold(lines []string, i int) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || (a.bits != 32 && a.bits != 64) || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != a.bits || b.fam == a.fam || b.fam == "rsp" || b.fam == "rbp" {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || len(ops1) < 2 {
		return 0, nil, false
	}
	switch mn1 {
	case "mov", "movsx", "movzx", "movsxd", "lea":
	default:
		return 0, nil, false
	}
	dst, ok := pureReg(ops1[0])
	if !ok || dst.fam != a.fam || dst.bits != a.bits {
		return 0, nil, false
	}
	aReg := widthReg(a.fam, a.bits)
	changed := false
	for oi := 1; oi < len(ops1); oi++ {
		line := ops1[oi]
		idxs := gprTokenRe.FindAllStringIndex(line, -1)
		var sb strings.Builder
		last := 0
		for _, ix := range idxs {
			tok := line[ix[0]:ix[1]]
			info, ok := gprAlias[tok]
			if !ok || info.fam != a.fam {
				continue
			}
			if info.bits > a.bits {
				return 0, nil, false
			}
			if tok != widthReg(a.fam, info.bits) && tok != aReg {
				return 0, nil, false
			}
			sb.WriteString(line[last:ix[0]])
			sb.WriteString(widthReg(b.fam, info.bits))
			last = ix[1]
			changed = true
		}
		if changed {
			sb.WriteString(line[last:])
			ops1[oi] = sb.String()
		}
	}
	if !changed {
		return 0, nil, false
	}
	return 2, []string{fmt.Sprintf("\t%s %s", mn1, strings.Join(ops1, ", "))}, true
}

// mov A,B where A is immediately dead (flags unaffected) -> remove.
func matchDeadMov(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	mn, ops, ok := splitInstr(lines[i])
	if !ok || mn != "mov" || len(ops) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops[0])
	if !ok || (a.bits != 32 && a.bits != 64) || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	if _, ok := pureReg(ops[1]); !ok {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i, a.fam) {
		return 0, nil, false
	}
	return 1, nil, true
}

// replaceGPRFam rewrites every register token belonging to register family
// `from` to the same-width alias of family `to`.
func replaceGPRFam(s, from, to string) string {
	var b strings.Builder
	isIdent := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	for i := 0; i < len(s); {
		if !isIdent(s[i]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i + 1
		for j < len(s) && isIdent(s[j]) {
			j++
		}
		tok := s[i:j]
		if info, ok := gprAlias[tok]; ok && info.fam == from {
			b.WriteString(widthReg(to, info.bits))
		} else {
			b.WriteString(tok)
		}
		i = j
	}
	return b.String()
}

// mov A,B; mov S,imm; mov byte/word/dword [..A..],S -> mov [..B..],imm
// when A and S are dead after the store.
func matchCopyImmStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam || b.fam == "rsp" || b.fam == "rbp" {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	s, ok := pureReg(ops1[0])
	if !ok || (s.bits != 32 && s.bits != 64) || s.fam == a.fam || s.fam == b.fam {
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
	prefix, memText, ok := splitMemGeneric(ops2[0])
	if !ok || (prefix != "byte" && prefix != "word" && prefix != "dword") {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+2, a.fam) {
		return 0, nil, false
	}
	sDead := deadAfter(liveOut, i+2, s.fam)
	if sDead {
		if prefix == "byte" && (imm < -128 || imm > 255) {
			return 0, nil, false
		}
		if prefix == "word" && (imm < -32768 || imm > 65535) {
			return 0, nil, false
		}
		if prefix == "dword" && imm < -2147483648 {
			return 0, nil, false
		}
	}
	if regMaskIn(memText)&regBit(a.fam) == 0 || regMaskIn(memText)&regBit(s.fam) != 0 {
		return 0, nil, false
	}
	src, ok := pureReg(ops2[1])
	if !ok || src.fam != s.fam {
		return 0, nil, false
	}
	switch prefix {
	case "byte":
		if src.bits != 8 {
			return 0, nil, false
		}
	case "word":
		if src.bits != 16 {
			return 0, nil, false
		}
	case "dword":
		if src.bits != 32 {
			return 0, nil, false
		}
	}
	mem2 := replaceGPRFam(memText, a.fam, b.fam)
	if !sDead {
		return 3, []string{
			fmt.Sprintf("\tmov %s, %s", strings.TrimSpace(ops1[0]), strings.TrimSpace(ops1[1])),
			fmt.Sprintf("\tmov %s %s, %s", prefix, mem2, strings.TrimSpace(ops2[1])),
		}, true
	}
	if prefix == "byte" && imm > 127 {
		imm -= 256
	} else if prefix == "word" && imm > 32767 {
		imm -= 65536
	}
	return 3, []string{
		fmt.Sprintf("\tmov %s %s, %d", prefix, mem2, imm),
	}, true
}

// movsd [R],XMM; mov R,[R] -> movq R,XMM (float bits stored then read back as
// an integer through the same address register).
func matchBitcastStoreLoad(lines []string, i int) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "movsd" || len(ops0) != 2 {
		return 0, nil, false
	}
	prefix0, base0, ok := splitMemOperand(ops0[0])
	if !ok || prefix0 != "" || base0 == "rsp" || base0 == "rbp" {
		return 0, nil, false
	}
	x := strings.TrimSpace(ops0[1])
	if !strings.HasPrefix(x, "xmm") || strings.ContainsAny(x, " []") {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	r, ok := pureReg(ops1[0])
	if !ok || r.bits != 64 || r.fam != base0 {
		return 0, nil, false
	}
	prefix1, base1, ok := splitMemOperand(ops1[1])
	if !ok || (prefix1 != "" && prefix1 != "qword") || base1 != base0 {
		return 0, nil, false
	}
	return 2, []string{
		fmt.Sprintf("\tmovq %s, %s", r.fam, strings.TrimSpace(ops0[1])),
	}, true
}

func matchDeadLea(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	mn, ops, ok := splitInstr(lines[i])
	if !ok || mn != "lea" || len(ops) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops[0])
	if !ok || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i, a.fam) {
		return 0, nil, false
	}
	return 1, nil, true
}

// inc/dec R; inc/dec R; ... -> add/sub R, delta when flags are dead after the
// run. Consecutive 64-bit inc/dec are 3 bytes each, so merging two or more
// saves bytes even for a delta of one.
func matchIncChain(lines []string, i int) (int, []string, bool) {
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || (mn0 != "inc" && mn0 != "dec") || len(ops0) != 1 {
		return 0, nil, false
	}
	r, ok := pureReg(ops0[0])
	if !ok || (r.bits != 32 && r.bits != 64) || r.fam == "rsp" || r.fam == "rbp" {
		return 0, nil, false
	}
	dst := strings.TrimSpace(ops0[0])
	delta := int64(1)
	if mn0 == "dec" {
		delta = -1
	}
	j := i + 1
	for j < len(lines) {
		mn, ops, ok := splitInstr(lines[j])
		if !ok || (mn != "inc" && mn != "dec") || len(ops) != 1 || strings.TrimSpace(ops[0]) != dst {
			break
		}
		if mn == "inc" {
			delta++
		} else {
			delta--
		}
		j++
	}
	count := j - i
	if count < 2 || delta < -127 || delta > 127 {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, j-1) {
		return 0, nil, false
	}
	if delta == 0 {
		return count, nil, true
	}
	if delta > 0 {
		return count, []string{fmt.Sprintf("\tadd %s, %d", dst, delta)}, true
	}
	return count, []string{fmt.Sprintf("\tsub %s, %d", dst, -delta)}, true
}

// mov A,B; op A,x; mov C,A  ->  op C,x (+ mov A,C when A remains live)
// matchStackNoopStore removes a store that writes back the exact value just
// loaded from the same spill slot:
//
//	mov R, [rbp-N]; <independent ops>; mov [rbp-N], R
//
// When the gap does not touch R or memory, the slot still holds the loaded
// value, so the store is redundant. If R is also unused by the gap and dead
// afterwards, the load goes away too.
func matchStackNoopStore(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	r, ok := pureReg(ops0[0])
	if !ok || r.bits != 64 || r.fam == "rsp" || r.fam == "rbp" {
		return 0, nil, false
	}
	mem := strings.TrimSpace(ops0[1])
	if !stackSlotRe.MatchString(mem) {
		return 0, nil, false
	}
	used := false
	limit := i + 5
	if limit >= len(lines) {
		limit = len(lines) - 1
	}
	for j := i + 1; j <= limit; j++ {
		mn, ops, ok := splitInstr(lines[j])
		if !ok {
			return 0, nil, false
		}
		if strings.HasPrefix(mn, "j") || mn == "call" || mn == "ret" || mn == "push" || mn == "pop" {
			return 0, nil, false
		}
		if mn == "mov" && len(ops) == 2 && strings.TrimSpace(ops[0]) == mem {
			s, okS := pureReg(ops[1])
			if !okS || s.fam != r.fam || s.bits != 64 {
				return 0, nil, false
			}
			dead := deadAfter(liveOut, j, r.fam)
			repl := make([]string, 0, j-i)
			if !(dead && !used) {
				repl = append(repl, lines[i])
			}
			repl = append(repl, lines[i+1:j]...)
			return j - i + 1, repl, true
		}
		if strings.Contains(lines[j], "[") {
			return 0, nil, false
		}
		mask := regMaskIn(lines[j])
		if mask&regBit(r.fam) != 0 {
			use, def := classifyInstr(mn, ops, lines[j])
			if def&regBit(r.fam) != 0 {
				return 0, nil, false
			}
			if use&regBit(r.fam) != 0 {
				used = true
			}
		}
	}
	return 0, nil, false
}

// matchLoadRMWStore turns a spilled read-modify-write on a stack slot into a
// single memory-destination instruction:
//
//	mov R, [rbp-N]; inc R; <independent ops>; mov [rbp-N], R
//	-> inc qword [rbp-N]; <independent ops>
//
// The register R must be dead after the store, and the intervening
// instructions must neither touch R nor access memory (so they cannot alias
// the slot). This is common for loop-carried counters that live across calls
// and only have a spill slot available.
func matchLoadRMWStore(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	d, ok := pureReg(ops0[0])
	if !ok || d.bits != 64 || d.fam == "rsp" || d.fam == "rbp" {
		return 0, nil, false
	}
	mem := strings.TrimSpace(ops0[1])
	if !stackSlotRe.MatchString(mem) {
		return 0, nil, false
	}
	opIdx := -1
	var opLine string
	limit := i + 5
	if limit >= len(lines) {
		limit = len(lines) - 1
	}
	for j := i + 1; j <= limit; j++ {
		mn, ops, ok := splitInstr(lines[j])
		if !ok {
			return 0, nil, false
		}
		if strings.HasPrefix(mn, "j") || mn == "call" || mn == "ret" || mn == "push" || mn == "pop" {
			return 0, nil, false
		}
		if mn == "mov" && len(ops) == 2 && strings.TrimSpace(ops[0]) == mem {
			s, okS := pureReg(ops[1])
			if !okS || s.fam != d.fam || s.bits != 64 || opIdx < 0 {
				return 0, nil, false
			}
			if !deadAfter(liveOut, j, d.fam) {
				return 0, nil, false
			}
			repl := make([]string, 0, j-i-1)
			for k := i + 1; k < j; k++ {
				if k == opIdx {
					repl = append(repl, opLine)
				} else {
					repl = append(repl, lines[k])
				}
			}
			return j - i + 1, repl, true
		}
		if strings.Contains(lines[j], "[") {
			return 0, nil, false
		}
		mask := regMaskIn(lines[j])
		if mask&regBit(d.fam) != 0 {
			if opIdx >= 0 {
				return 0, nil, false
			}
			switch mn {
			case "inc", "dec":
				if len(ops) != 1 {
					return 0, nil, false
				}
				t, okT := pureReg(ops[0])
				if !okT || t.fam != d.fam || t.bits != 64 {
					return 0, nil, false
				}
				opIdx = j
				opLine = fmt.Sprintf("\t%s qword %s", mn, mem)
			case "add", "sub":
				if len(ops) != 2 {
					return 0, nil, false
				}
				t, okT := pureReg(ops[0])
				if !okT || t.fam != d.fam || t.bits != 64 {
					return 0, nil, false
				}
				imm := strings.TrimSpace(ops[1])
				if _, okImm := parseIntLiteral(imm); !okImm {
					return 0, nil, false
				}
				opIdx = j
				opLine = fmt.Sprintf("\t%s qword %s, %s", mn, mem, imm)
			default:
				return 0, nil, false
			}
		}
	}
	return 0, nil, false
}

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

// movsx R,Rb; mov byte [..],Rb  ->  mov byte [..],Rb   (R dead after the store)
// The movsx only feeds an 8-bit consumer, which already sees the same low byte.
func matchSelfMovsxByte(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+1 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "movsx" || len(ops0) != 2 {
		return 0, nil, false
	}
	r, ok := pureReg(ops0[0])
	if !ok || r.bits != 64 || r.fam == "rsp" || r.fam == "rbp" {
		return 0, nil, false
	}
	s, ok := pureReg(ops0[1])
	if !ok || s.bits != 8 || s.fam != r.fam {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	prefix, memText, ok := splitMemGeneric(ops1[0])
	if !ok || prefix != "byte" {
		return 0, nil, false
	}
	src, ok := pureReg(ops1[1])
	if !ok || src.bits != 8 || src.fam != r.fam {
		return 0, nil, false
	}
	if regMaskIn(memText)&regBit(r.fam) != 0 {
		return 0, nil, false
	}
	if !deadAfter(liveOut, i+1, r.fam) {
		return 0, nil, false
	}
	return 1, nil, true
}

// Indexed address computation produced by the lowering:
//
//	mov A,B; movsxd X,idx32; add A,X            -> movsxd X,idx32; lea A,[B+X]
//	mov A,B; movsxd X,idx32; add A,X; mov C,A   -> movsxd X,idx32; lea C,[B+X]
//	mov A,B; movsxd X,idx32; add A,X; op [A]    -> movsxd X,idx32; op [B+X]
//
// The latter requires A to be dead after the memory op (unless the op itself
// defines A), and removal of the add must not disturb flags later read.
func matchGepAddRegFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	b, ok := pureReg(ops0[1])
	if !ok || b.bits != 64 || b.fam == a.fam || b.fam == "rsp" || b.fam == "rbp" {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "movsxd" || len(ops1) != 2 {
		return 0, nil, false
	}
	x, ok := pureReg(ops1[0])
	if !ok || x.bits != 64 || x.fam == "rsp" || x.fam == "rbp" {
		return 0, nil, false
	}
	s, ok := pureReg(ops1[1])
	if !ok || s.bits != 32 {
		return 0, nil, false
	}
	if a.fam == x.fam || b.fam == x.fam || a.fam == s.fam {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "add" || len(ops2) != 2 {
		return 0, nil, false
	}
	ad, ok := pureReg(ops2[0])
	as, ok2 := pureReg(ops2[1])
	if !ok || !ok2 || ad.bits != 64 || ad.fam != a.fam || as.bits != 64 || as.fam != x.fam {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i+2) {
		return 0, nil, false
	}
	if i+3 < len(lines) {
		if mn3, ops3, ok3 := splitInstr(lines[i+3]); ok3 {
			// mov C,A -> lea C,[B+X] when the temporary A dies.
			if mn3 == "mov" && len(ops3) == 2 {
				if c, okc := pureReg(ops3[0]); okc && c.bits == 64 && c.fam != a.fam {
					if ca, oka := pureReg(ops3[1]); oka && ca.bits == 64 && ca.fam == a.fam {
						if deadAfter(liveOut, i+3, a.fam) {
							return 4, []string{
								lines[i+1],
								fmt.Sprintf("\tlea %s, [%s+%s]", c.fam, b.fam, x.fam),
							}, true
						}
					}
				}
			}
			// Fold the sum directly into a single memory operand.
			if len(ops3) > 0 {
				newOps := append([]string(nil), ops3...)
				memIdx := -1
				for k := range newOps {
					prefix, memText, okm := splitMemGeneric(newOps[k])
					if !okm {
						continue
					}
					inner, oki := pureReg(strings.TrimSpace(memText[1 : len(memText)-1]))
					if !oki || inner.bits != 64 || inner.fam != a.fam {
						continue
					}
					if memIdx >= 0 {
						return 0, nil, false
					}
					memIdx = k
					mem2 := "[" + b.fam + "+" + x.fam + "]"
					if prefix != "" {
						mem2 = prefix + " " + mem2
					}
					newOps[k] = mem2
				}
				if memIdx >= 0 {
					aInOther := false
					for k := range newOps {
						if k == memIdx {
							continue
						}
						if k == 0 {
							if d, okd := pureReg(ops3[0]); okd && d.fam == a.fam {
								continue
							}
						}
						if regMaskIn(ops3[k])&regBit(a.fam) != 0 {
							aInOther = true
						}
					}
					defA := false
					if d, okd := pureReg(newOps[0]); okd && d.fam == a.fam {
						defA = true
					}
					if !aInOther && (defA || deadAfter(liveOut, i+3, a.fam)) {
						return 4, []string{
							lines[i+1],
							fmt.Sprintf("\t%s %s", mn3, strings.Join(newOps, ", ")),
						}, true
					}
				}
			}
		}
	}
	return 3, []string{
		lines[i+1],
		fmt.Sprintf("\tlea %s, [%s+%s]", a.fam, b.fam, x.fam),
	}, true
}

// foldMemBaseOperand rewrites the single pure-register memory base [A] of an
// instruction to [newInner]. It rejects instructions that also read A in any
// other non-destination operand.
func foldMemBaseOperand(mn string, ops []string, aFam, newInner string) (string, bool) {
	if len(ops) == 0 {
		return "", false
	}
	memIdx := -1
	newOps := append([]string(nil), ops...)
	for k := range newOps {
		prefix, memText, ok := splitMemGeneric(newOps[k])
		if !ok {
			continue
		}
		inner, oki := pureReg(strings.TrimSpace(memText[1 : len(memText)-1]))
		if !oki || inner.bits != 64 || inner.fam != aFam {
			continue
		}
		if memIdx >= 0 {
			return "", false
		}
		memIdx = k
		mem2 := "[" + newInner + "]"
		if prefix != "" {
			mem2 = prefix + " " + mem2
		}
		newOps[k] = mem2
	}
	if memIdx < 0 {
		return "", false
	}
	for k := range newOps {
		if k == memIdx {
			continue
		}
		if k == 0 {
			if d, okd := pureReg(ops[0]); okd && d.fam == aFam {
				continue
			}
		}
		if regMaskIn(ops[k])&regBit(aFam) != 0 {
			return "", false
		}
	}
	return mn + " " + strings.Join(newOps, ", "), true
}

// movsxd X,idx32; add A,X; <mem op using [A]>  ->  movsxd X,idx32; <mem [A+X]>
// or ...; mov C,A -> ...; lea C,[A+X] (A dead either way, flags dead for add).
func matchGepAddMemFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+2 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "movsxd" || len(ops0) != 2 {
		return 0, nil, false
	}
	x, ok := pureReg(ops0[0])
	if !ok || x.bits != 64 || x.fam == "rsp" || x.fam == "rbp" {
		return 0, nil, false
	}
	s, ok := pureReg(ops0[1])
	if !ok || s.bits != 32 {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "add" || len(ops1) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops1[0])
	as, ok2 := pureReg(ops1[1])
	if !ok || !ok2 || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" ||
		as.bits != 64 || as.fam != x.fam || a.fam == x.fam {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i+1) {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok {
		return 0, nil, false
	}
	if mn2 == "mov" && len(ops2) == 2 {
		if c, okc := pureReg(ops2[0]); okc && c.bits == 64 && c.fam != a.fam {
			if ca, oka := pureReg(ops2[1]); oka && ca.bits == 64 && ca.fam == a.fam {
				if deadAfter(liveOut, i+2, a.fam) {
					return 3, []string{
						lines[i],
						fmt.Sprintf("\tlea %s, [%s+%s]", c.fam, a.fam, x.fam),
					}, true
				}
				return 0, nil, false
			}
		}
	}
	line, ok := foldMemBaseOperand(mn2, ops2, a.fam, a.fam+"+"+x.fam)
	if !ok {
		return 0, nil, false
	}
	defA := false
	if d, okd := pureReg(ops2[0]); okd && d.fam == a.fam {
		defA = true
	}
	if !defA && !deadAfter(liveOut, i+2, a.fam) {
		return 0, nil, false
	}
	return 3, []string{lines[i], "\t" + line}, true
}

// mov A,[mem]; movsxd X,idx32; add A,X; <mem op using [A]>
//
//	-> mov A,[mem]; movsxd X,idx32; <mem [A+X]>
func matchGepLoadAddMem(lines []string, i int, liveOut []uint32) (int, []string, bool) {
	if i+3 >= len(lines) {
		return 0, nil, false
	}
	mn0, ops0, ok := splitInstr(lines[i])
	if !ok || mn0 != "mov" || len(ops0) != 2 {
		return 0, nil, false
	}
	a, ok := pureReg(ops0[0])
	if !ok || a.bits != 64 || a.fam == "rsp" || a.fam == "rbp" {
		return 0, nil, false
	}
	if _, srcReg := pureReg(ops0[1]); srcReg {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "movsxd" || len(ops1) != 2 {
		return 0, nil, false
	}
	x, ok := pureReg(ops1[0])
	if !ok || x.bits != 64 || x.fam == "rsp" || x.fam == "rbp" {
		return 0, nil, false
	}
	if _, ok := pureReg(ops1[1]); !ok {
		return 0, nil, false
	}
	mn2, ops2, ok := splitInstr(lines[i+2])
	if !ok || mn2 != "add" || len(ops2) != 2 {
		return 0, nil, false
	}
	ad, ok := pureReg(ops2[0])
	as, ok2 := pureReg(ops2[1])
	if !ok || !ok2 || ad.bits != 64 || ad.fam != a.fam || as.bits != 64 || as.fam != x.fam || a.fam == x.fam {
		return 0, nil, false
	}
	if !flagsSafeAfter(lines, i+2) {
		return 0, nil, false
	}
	mn3, ops3, ok := splitInstr(lines[i+3])
	if !ok {
		return 0, nil, false
	}
	line, ok := foldMemBaseOperand(mn3, ops3, a.fam, a.fam+"+"+x.fam)
	if !ok {
		return 0, nil, false
	}
	defA := false
	if d, okd := pureReg(ops3[0]); okd && d.fam == a.fam {
		defA = true
	}
	if !defA && !deadAfter(liveOut, i+3, a.fam) {
		return 0, nil, false
	}
	return 4, []string{lines[i], lines[i+1], "\t" + line}, true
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

// mov S,imm; mov [mem],S_low -> mov [mem],imm  (S dead)
// S may be a 32- or 64-bit load feeding a byte/word/dword store of its low part.
func matchMovImmStoreFold(lines []string, i int, liveOut []uint32) (int, []string, bool) {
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
	if !ok || imm < -2147483648 || imm > 4294967295 {
		return 0, nil, false
	}
	mn1, ops1, ok := splitInstr(lines[i+1])
	if !ok || mn1 != "mov" || len(ops1) != 2 {
		return 0, nil, false
	}
	prefix, memText, ok := splitMemGeneric(ops1[0])
	if !ok || (prefix != "byte" && prefix != "word" && prefix != "dword") {
		return 0, nil, false
	}
	if prefix == "byte" && (imm < -128 || imm > 255) {
		return 0, nil, false
	}
	if prefix == "word" && (imm < -32768 || imm > 65535) {
		return 0, nil, false
	}
	if imm == 0 {
		return 0, nil, false
	}
	if regMaskIn(memText)&regBit(s.fam) != 0 {
		return 0, nil, false
	}
	src, ok := pureReg(ops1[1])
	if !ok || src.fam != s.fam {
		return 0, nil, false
	}
	switch prefix {
	case "byte":
		if src.bits != 8 {
			return 0, nil, false
		}
	case "word":
		if src.bits != 16 {
			return 0, nil, false
		}
	case "dword":
		if src.bits != 32 {
			return 0, nil, false
		}
	}
	if !deadAfter(liveOut, i+1, s.fam) {
		return 0, nil, false
	}
	if prefix == "byte" && imm > 127 {
		imm -= 256
	} else if prefix == "word" && imm > 32767 {
		imm -= 65536
	}
	return 2, []string{
		fmt.Sprintf("\tmov %s %s, %d", prefix, memText, imm),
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
			if s, ok := pureReg(ops1[1]); ok && s.fam != d.fam && s.bits == t.bits && s.bits >= 32 {
				cmpSize := "dword"
				if s.bits == 64 {
					cmpSize = "qword"
				}
				return 2, []string{
					fmt.Sprintf("\tcmp %s %s, %s", cmpSize, memText, strings.TrimSpace(ops1[1])),
				}, true
			}
			return 0, nil, false
		}
	}
	if mn1 == "test" {
		a, okA := pureReg(ops1[0])
		b, okB := pureReg(ops1[1])
		if !okA || !okB || a.fam != d.fam || b.fam != d.fam || a.bits != b.bits {
			return 0, nil, false
		}
		if a.bits == d.bits {
		} else if d.bits == 64 && a.bits == 32 {
			size = "dword"
		} else {
			return 0, nil, false
		}
		return 2, []string{
			fmt.Sprintf("\tcmp %s %s, 0", size, memText),
		}, true
	}
	if mn1 == "mov" && len(ops1) == 2 {
		dst, okD := pureReg(ops1[0])
		src, okS := pureReg(ops1[1])
		if okD && okS && src.fam == d.fam && src.bits == d.bits && dst.bits == d.bits {
			prefixOut := ""
			if prefix != "" {
				prefixOut = prefix + " "
			}
			return 2, []string{
				fmt.Sprintf("\tmov %s, %s%s", strings.TrimSpace(ops1[0]), prefixOut, memText),
			}, true
		}
		return 0, nil, false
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
