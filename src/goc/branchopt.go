package compiler

import "strings"

// branchOptSkip bypasses T2.4 branch optimisation so tests can compare the
// generated code with and without the pass (the plan's independent switch).
var branchOptSkip bool

// branchOptimize performs the T2.4 local-window branch cleanup:
//   - jump-chain elimination (a label whose block is only an unconditional
//     jump is bypassed to the final target),
//   - conditional/unconditional merge (jcc L; jmp M; L: -> !jcc M; L:, and
//     jcc L; jmp L -> jmp L),
//   - adjacent block merge (jmp/jcc to the very next label falls through),
//   - unreachable block deletion and unreferenced compiler-label removal.
//
// The pass never touches a function containing raw (inline asm) lines: their
// branch/label semantics belong to the source author. Transformations only
// remove or retarget branch instructions; no flag- or register-writing
// instruction is reordered, so flags and side effects are preserved.
func branchOptimize(insts []Inst) []Inst {
	for _, in := range insts {
		if in.Kind == instRaw {
			return insts
		}
	}
	// The legacy body stream holds every function of the translation unit in
	// sequence. Function symbols are the non-.L labels; optimise each function
	// separately so reachability never crosses a function boundary and local
	// label scopes stay independent.
	out := make([]Inst, 0, len(insts))
	for start := 0; start < len(insts); {
		end := start + 1
		for end < len(insts) {
			if name, ok := branchLabelName(insts[end]); ok && !strings.HasPrefix(name, ".L") {
				break
			}
			end++
		}
		out = append(out, branchOptimizeSegment(insts[start:end])...)
		start = end
	}
	return out
}

func branchOptimizeSegment(insts []Inst) []Inst {
	for iter := 0; iter < 16; iter++ {
		changed := false
		var c bool
		insts, c = branchResolveChains(insts)
		changed = changed || c
		insts, c = branchMergePatterns(insts)
		changed = changed || c
		insts, c = branchPruneUnreachable(insts)
		changed = changed || c
		insts, c = branchPruneLabels(insts)
		changed = changed || c
		if !changed {
			break
		}
	}
	return insts
}

func branchLabelName(in Inst) (string, bool) {
	if in.Kind != instLabel {
		return "", false
	}
	s := strings.TrimSpace(in.Text)
	if !strings.HasSuffix(s, ":") {
		return "", false
	}
	return strings.TrimSuffix(s, ":"), true
}

// parseControlInst parses an instruction line for branch analysis. Unlike
// parseBodyLine it also accepts operand-less instructions such as "ret".
func parseControlInst(in Inst) (string, []string, bool) {
	if in.Kind != instInstr {
		return "", nil, false
	}
	s := strings.TrimSpace(in.Text)
	if s == "" || strings.ContainsAny(s, ":;#") {
		return "", nil, false
	}
	sp := strings.IndexAny(s, " \t")
	if sp < 0 {
		return s, nil, true
	}
	op := s[:sp]
	rest := strings.TrimSpace(s[sp+1:])
	if rest == "" {
		return op, nil, true
	}
	ops := strings.Split(rest, ",")
	for i := range ops {
		ops[i] = strings.TrimSpace(ops[i])
	}
	return op, ops, true
}

func branchIsCondOp(op string) bool {
	if _, ok := ccInverse[op]; ok {
		return true
	}
	switch op {
	case "jrcxz", "jecxz", "loop", "loope", "loopne":
		return true
	}
	return false
}

func branchIsNoFallthrough(op string) bool {
	switch op {
	case "ret", "retq", "retn", "ud2", "hlt", "iret", "iretq":
		return true
	}
	return false
}

func branchEndsBlock(op string, ops []string) bool {
	if op == "jmp" {
		return true
	}
	if branchIsCondOp(op) && len(ops) == 1 {
		return true
	}
	return branchIsNoFallthrough(op)
}

func branchDirectJmpTarget(in Inst) (string, bool) {
	op, ops, ok := parseControlInst(in)
	if !ok || op != "jmp" || len(ops) != 1 {
		return "", false
	}
	return ops[0], true
}

func branchNextLabelsContain(insts []Inst, start int, target string) bool {
	found := false
	for j := start; j < len(insts); j++ {
		name, ok := branchLabelName(insts[j])
		if !ok {
			break
		}
		if name == target {
			found = true
		}
	}
	return found
}

// branchResolveChains redirects branches aimed at a label whose block is just
// an unconditional jump to that jump's final target. Chains are resolved
// transitively; a cycle leaves the branch unchanged.
func branchResolveChains(insts []Inst) ([]Inst, bool) {
	labels := map[string]bool{}
	for _, in := range insts {
		if n, ok := branchLabelName(in); ok {
			labels[n] = true
		}
	}
	if len(labels) == 0 {
		return insts, false
	}
	tramp := map[string]string{}
	for i := 0; i < len(insts); {
		if _, ok := branchLabelName(insts[i]); !ok {
			i++
			continue
		}
		var names []string
		j := i
		for j < len(insts) {
			name, ok := branchLabelName(insts[j])
			if !ok {
				break
			}
			names = append(names, name)
			j++
		}
		if j < len(insts) {
			op, ops, ok := parseControlInst(insts[j])
			if ok && op == "jmp" && len(ops) == 1 && labels[ops[0]] {
				tgt := ops[0]
				for _, name := range names {
					if name != tgt {
						tramp[name] = tgt
					}
				}
			}
		}
		i = j
	}
	resolve := func(start string) string {
		cur := start
		seen := map[string]bool{start: true}
		for {
			next, ok := tramp[cur]
			if !ok || next == cur {
				return cur
			}
			if seen[next] {
				return start
			}
			seen[next] = true
			cur = next
		}
	}
	var out []Inst
	changed := false
	for idx, in := range insts {
		if in.Kind != instInstr {
			continue
		}
		op, ops, ok := parseControlInst(in)
		if !ok || len(ops) != 1 || (op != "jmp" && !branchIsCondOp(op)) {
			continue
		}
		tgt := ops[0]
		if !labels[tgt] {
			continue
		}
		final := resolve(tgt)
		if final == tgt {
			continue
		}
		if !changed {
			out = append([]Inst(nil), insts...)
			changed = true
		}
		out[idx] = Inst{Kind: instInstr, Text: "\t" + op + " " + final}
	}
	if !changed {
		return insts, false
	}
	return out, true
}

// branchMergePatterns folds branch pairs that only route control:
// jcc L; jmp L -> jmp L, jcc L; jmp M; L: -> !jcc M; L:, and branches whose
// destination is the immediately following label fall through.
func branchMergePatterns(insts []Inst) ([]Inst, bool) {
	labels := map[string]bool{}
	for _, in := range insts {
		if n, ok := branchLabelName(in); ok {
			labels[n] = true
		}
	}
	out := make([]Inst, 0, len(insts))
	changed := false
	for i := 0; i < len(insts); {
		in := insts[i]
		op, ops, ok := parseControlInst(in)
		if !ok || len(ops) != 1 || !labels[ops[0]] {
			out = append(out, in)
			i++
			continue
		}
		target := ops[0]
		inv := ccInverse[op]
		// jcc L; jmp L: both outcomes land at L, so the conditional is dead.
		if inv != "" && i+1 < len(insts) {
			if jt, ok2 := branchDirectJmpTarget(insts[i+1]); ok2 && jt == target && labels[jt] {
				out = append(out, insts[i+1])
				changed = true
				i += 2
				continue
			}
		}
		// jcc L; jmp M; L: invert the condition and fall through to L.
		if inv != "" && i+2 < len(insts) {
			if jt, ok2 := branchDirectJmpTarget(insts[i+1]); ok2 && labels[jt] {
				if lbl, ok3 := branchLabelName(insts[i+2]); ok3 && lbl == target {
					out = append(out, Inst{Kind: instInstr, Text: "\t" + inv + " " + jt})
					changed = true
					i += 2 // keep the label at i+2 for the next iteration
					continue
				}
			}
		}
		// Conditional branch to its own fallthrough block: no side effect
		// (loop* decrements rcx, so those stay).
		if branchIsCondOp(op) && op != "loop" && op != "loope" && op != "loopne" {
			if branchNextLabelsContain(insts, i+1, target) {
				changed = true
				i++
				continue
			}
		}
		// Unconditional branch to the next block: fall through instead.
		if op == "jmp" && branchNextLabelsContain(insts, i+1, target) {
			changed = true
			i++
			continue
		}
		out = append(out, in)
		i++
	}
	if !changed {
		return insts, false
	}
	return out, true
}

type branchBlock struct {
	start    int
	end      int
	labels   []string
	hasInstr bool
}

func branchSplitBlocks(insts []Inst) []branchBlock {
	var blocks []branchBlock
	var cur *branchBlock
	flush := func() {
		if cur != nil {
			blocks = append(blocks, *cur)
			cur = nil
		}
	}
	for i, in := range insts {
		switch in.Kind {
		case instLabel:
			name, _ := branchLabelName(in)
			if cur != nil && cur.hasInstr {
				flush()
			}
			if cur == nil {
				cur = &branchBlock{start: i, end: i + 1, labels: []string{name}}
			} else {
				cur.labels = append(cur.labels, name)
				cur.end = i + 1
			}
		case instInstr:
			if cur == nil {
				cur = &branchBlock{start: i, end: i + 1}
			}
			cur.end = i + 1
			cur.hasInstr = true
			if op, ops, ok := parseControlInst(in); ok && branchEndsBlock(op, ops) {
				flush()
			}
		default:
			if cur == nil {
				cur = &branchBlock{start: i, end: i + 1}
			}
			cur.end = i + 1
			cur.hasInstr = true
		}
	}
	flush()
	return blocks
}

func branchPruneUnreachable(insts []Inst) ([]Inst, bool) {
	blocks := branchSplitBlocks(insts)
	if len(blocks) <= 1 {
		return insts, false
	}
	labelBlock := map[string]int{}
	for bi, b := range blocks {
		for _, name := range b.labels {
			labelBlock[name] = bi
		}
	}
	succ := make([][]int, len(blocks))
	for bi, b := range blocks {
		if !b.hasInstr {
			if bi+1 < len(blocks) {
				succ[bi] = append(succ[bi], bi+1)
			}
			continue
		}
		last := insts[b.end-1]
		op, ops, ok := parseControlInst(last)
		if !ok {
			if bi+1 < len(blocks) {
				succ[bi] = append(succ[bi], bi+1)
			}
			continue
		}
		switch {
		case op == "jmp":
			if len(ops) == 1 {
				if tb, ok := labelBlock[ops[0]]; ok {
					succ[bi] = append(succ[bi], tb)
				}
			}
		case branchIsCondOp(op) && len(ops) == 1:
			if tb, ok := labelBlock[ops[0]]; ok {
				succ[bi] = append(succ[bi], tb)
			}
			if bi+1 < len(blocks) {
				succ[bi] = append(succ[bi], bi+1)
			}
		case branchIsNoFallthrough(op):
			// no successors
		default:
			if bi+1 < len(blocks) {
				succ[bi] = append(succ[bi], bi+1)
			}
		}
	}
	reach := make([]bool, len(blocks))
	reach[0] = true
	stack := []int{0}
	// A non-branch instruction that mentions a defined label (for example an
	// address computation) pins that block as reachable too.
	for _, in := range insts {
		if in.Kind != instInstr {
			continue
		}
		op, _, ok := parseControlInst(in)
		if ok && (op == "jmp" || branchIsCondOp(op)) {
			continue
		}
		for name, bi := range labelBlock {
			if !reach[bi] && strings.Contains(in.Text, name) {
				reach[bi] = true
				stack = append(stack, bi)
			}
		}
	}
	for len(stack) > 0 {
		bi := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, nb := range succ[bi] {
			if !reach[nb] {
				reach[nb] = true
				stack = append(stack, nb)
			}
		}
	}
	removed := false
	for _, r := range reach {
		if !r {
			removed = true
			break
		}
	}
	if !removed {
		return insts, false
	}
	out := make([]Inst, 0, len(insts))
	for bi, b := range blocks {
		if reach[bi] {
			out = append(out, insts[b.start:b.end]...)
		}
	}
	return out, true
}

// branchPruneLabels drops unreferenced compiler-generated .L labels. Function
// labels and non-.L symbols are always preserved.
func branchPruneLabels(insts []Inst) ([]Inst, bool) {
	labels := map[string]bool{}
	firstLabel := ""
	for _, in := range insts {
		if name, ok := branchLabelName(in); ok {
			labels[name] = true
			if firstLabel == "" {
				firstLabel = name
			}
		}
	}
	if len(labels) == 0 {
		return insts, false
	}
	referenced := map[string]bool{}
	for _, in := range insts {
		if in.Kind != instInstr {
			continue
		}
		for name := range labels {
			if !referenced[name] && strings.Contains(in.Text, name) {
				referenced[name] = true
			}
		}
	}
	out := make([]Inst, 0, len(insts))
	changed := false
	for _, in := range insts {
		if name, ok := branchLabelName(in); ok &&
			name != firstLabel && strings.HasPrefix(name, ".L") && !referenced[name] {
			changed = true
			continue
		}
		out = append(out, in)
	}
	if !changed {
		return insts, false
	}
	return out, true
}
