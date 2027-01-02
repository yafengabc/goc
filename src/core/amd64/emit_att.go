package amd64

import (
	"fmt"
	"strconv"
	"strings"

	"goc/core/machine"
)

// intelToATT translates the deterministic Intel/NASM-flavoured text produced
// by this package's GPR emitter into GAS-compatible AT&T syntax. It is a
// focused translation of exactly the instruction/data forms the MIR emitter
// emits (not a general Intel parser): no SIB/segment addressing is generated
// yet, and every unsupported form fails explicitly rather than silently
// producing wrong bytes.
func intelToATT(text string, m *machine.Module) (string, error) {
	exports := map[string]bool{}
	if m != nil {
		for _, fn := range m.Functions {
			if fn == nil || fn.External || fn.Internal {
				continue
			}
			exports[x64Sym(fn.Name)] = true
		}
		for _, g := range m.Globals {
			if g == nil || g.External || g.Internal {
				continue
			}
			exports[x64Sym(g.Name)] = true
		}
	}
	var out strings.Builder
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "extern ") {
			// Undefined symbols are implicit in GAS/AT&T source; object writers
			// record them from relocations.
			continue
		}
		if strings.HasPrefix(line, "section ") {
			sec := strings.TrimSpace(strings.TrimPrefix(line, "section "))
			out.WriteString(".section " + sec + "\n")
			continue
		}
		if strings.HasPrefix(line, "align ") {
			out.WriteString("\t.balign " + strings.TrimSpace(strings.TrimPrefix(line, "align ")) + "\n")
			continue
		}
		// Label: name:
		if strings.HasSuffix(line, ":") && !strings.ContainsAny(line, " \t") {
			label := strings.TrimSuffix(line, ":")
			if exports[label] {
				out.WriteString("\t.globl " + label + "\n")
			}
			out.WriteString(label + ":\n")
			continue
		}
		// BSS reservation: name resb N
		if fields := strings.Fields(line); len(fields) == 3 && fields[1] == "resb" {
			name := fields[0]
			if exports[name] {
				out.WriteString("\t.globl " + name + "\n")
			}
			out.WriteString(name + ":\n")
			out.WriteString("\t.space " + fields[2] + "\n")
			continue
		}
		if strings.HasPrefix(line, "dq ") {
			out.WriteString("\t.quad " + strings.TrimSpace(strings.TrimPrefix(line, "dq ")) + "\n")
			continue
		}
		if strings.HasPrefix(line, "db ") {
			out.WriteString("\t.byte " + strings.TrimSpace(strings.TrimPrefix(line, "db ")) + "\n")
			continue
		}
		att, err := intelInstrToATT(line)
		if err != nil {
			return "", err
		}
		out.WriteString("\t" + att + "\n")
	}
	return out.String(), nil
}

type attOpnd struct {
	kind string // "reg", "imm", "mem", "sym"
	text string // already AT&T formatted
	bits int    // register width or explicit memory size, 0 unknown
}

var attRegBits = func() map[string]int {
	m := map[string]int{}
	for i := 0; i < 16; i++ {
		m[x64RegNames[i]] = 64
		m[x64Reg32Names[i]] = 32
		m[x64Reg16Names[i]] = 16
		m[x64Reg8Names[i]] = 8
	}
	for i := 0; i < 16; i++ {
		m[fmt.Sprintf("xmm%d", i)] = 128
	}
	return m
}()

func attSizeSuffix(bits int) (string, error) {
	switch bits {
	case 8:
		return "b", nil
	case 16:
		return "w", nil
	case 32:
		return "l", nil
	case 64:
		return "q", nil
	}
	return "", fmt.Errorf("unsupported operand width %d", bits)
}

func attParseOperand(tok string) (attOpnd, error) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return attOpnd{}, fmt.Errorf("empty operand")
	}
	// Memory operand with optional size keyword: `qword [rsp+8]`.
	if i := strings.Index(tok, "["); i >= 0 && strings.HasSuffix(tok, "]") {
		sizeBits := 0
		if i > 0 {
			switch strings.TrimSpace(tok[:i]) {
			case "byte":
				sizeBits = 8
			case "word":
				sizeBits = 16
			case "dword":
				sizeBits = 32
			case "qword":
				sizeBits = 64
			default:
				return attOpnd{}, fmt.Errorf("unsupported memory size prefix in %q", tok)
			}
		}
		inner := tok[i+1 : len(tok)-1]
		text, err := attMemoryOperand(inner)
		if err != nil {
			return attOpnd{}, err
		}
		return attOpnd{kind: "mem", text: text, bits: sizeBits}, nil
	}
	if bits, ok := attRegBits[tok]; ok {
		return attOpnd{kind: "reg", text: "%" + tok, bits: bits}, nil
	}
	// Immediates are decimal (possibly negative) or 0x... in our emitter.
	if isAttImmediate(tok) {
		return attOpnd{kind: "imm", text: "$" + tok}, nil
	}
	return attOpnd{kind: "sym", text: tok}, nil
}

func isAttImmediate(s string) bool {
	if s == "" {
		return false
	}
	t := s
	if t[0] == '-' || t[0] == '+' {
		t = t[1:]
	}
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "0x") || strings.HasPrefix(t, "0X") {
		_, err := strconv.ParseUint(t[2:], 16, 64)
		return err == nil
	}
	for i := 0; i < len(t); i++ {
		if t[i] < '0' || t[i] > '9' {
			return false
		}
	}
	return true
}

func attMemoryOperand(inner string) (string, error) {
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return "", fmt.Errorf("empty memory operand")
	}
	// RIP-relative: [rip+sym] or [rip+sym+off].
	if strings.HasPrefix(inner, "rip+") {
		return strings.TrimPrefix(inner, "rip+") + "(%rip)", nil
	}
	type memTerm struct {
		sign byte
		text string
	}
	var terms []memTerm
	sign := byte('+')
	start := 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c != '+' && c != '-' {
			continue
		}
		if i > start {
			terms = append(terms, memTerm{sign: sign, text: strings.TrimSpace(inner[start:i])})
			start = i + 1
			sign = c
		} else if i == 0 {
			sign = c
			start = 1
		}
	}
	if start < len(inner) {
		terms = append(terms, memTerm{sign: sign, text: strings.TrimSpace(inner[start:])})
	}
	base, index, scale, disp := "", "", "", ""
	for _, t := range terms {
		if t.text == "" {
			continue
		}
		if strings.Contains(t.text, "*") {
			if t.sign == '-' {
				return "", fmt.Errorf("unsupported negative index in [%s]", inner)
			}
			parts := strings.SplitN(t.text, "*", 2)
			reg := strings.TrimSpace(parts[0])
			sc := strings.TrimSpace(parts[1])
			if _, ok := attRegBits[reg]; !ok {
				return "", fmt.Errorf("unsupported Intel memory operand [%s] (bad index %q)", inner, reg)
			}
			switch sc {
			case "1", "2", "4", "8":
			default:
				return "", fmt.Errorf("unsupported Intel memory operand [%s] (bad scale %q)", inner, sc)
			}
			if index != "" {
				return "", fmt.Errorf("unsupported Intel memory operand [%s] (multiple index registers)", inner)
			}
			index, scale = reg, sc
			continue
		}
		if _, ok := attRegBits[t.text]; ok {
			if t.sign == '-' {
				return "", fmt.Errorf("unsupported negative register in [%s]", inner)
			}
			if base == "" {
				base = t.text
			} else if index == "" {
				index, scale = t.text, "1"
			} else {
				return "", fmt.Errorf("unsupported Intel memory operand [%s] (too many registers)", inner)
			}
			continue
		}
		if _, err := strconv.ParseInt(t.text, 0, 64); err != nil {
			return "", fmt.Errorf("unsupported Intel memory operand [%s] (term %q)", inner, t.text)
		}
		if disp != "" {
			return "", fmt.Errorf("unsupported Intel memory operand [%s] (multiple displacements)", inner)
		}
		if t.sign == '-' {
			disp = "-" + t.text
		} else {
			disp = t.text
		}
	}
	if base == "" && index == "" {
		return "", fmt.Errorf("unsupported Intel memory operand [%s]", inner)
	}
	var b strings.Builder
	if disp != "" {
		b.WriteString(disp)
	}
	b.WriteByte('(')
	if base != "" {
		b.WriteByte('%')
		b.WriteString(base)
	}
	if index != "" {
		b.WriteByte(',')
		b.WriteByte('%')
		b.WriteString(index)
		if scale != "" && scale != "1" {
			b.WriteByte(',')
			b.WriteString(scale)
		}
	}
	b.WriteByte(')')
	return b.String(), nil
}

func intelOpnds(rest string) ([]attOpnd, error) {
	if strings.TrimSpace(rest) == "" {
		return nil, nil
	}
	// Split on commas outside brackets.
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '[':
			depth++
		case ']':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(rest[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(rest[start:]))
	out := make([]attOpnd, 0, len(parts))
	for _, p := range parts {
		op, err := attParseOperand(p)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

func intelInstrToATT(line string) (string, error) {
	idx := strings.IndexAny(line, " \t")
	mnem, rest := line, ""
	if idx >= 0 {
		mnem = line[:idx]
		rest = strings.TrimSpace(line[idx+1:])
	}
	ops, err := intelOpnds(rest)
	if err != nil {
		return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
	}
	need := func(n int) error {
		if len(ops) != n {
			return fmt.Errorf("AT&T conversion %q: %s expects %d operands, got %d", line, mnem, n, len(ops))
		}
		return nil
	}
	switch mnem {
	case "nop", "ret", "cqo", "cdq", "cwd", "cdqe", "cwde", "ud2", "leave":
		return mnem, nil
	case "mov":
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		bits := dst.bits
		if bits == 0 {
			bits = src.bits
		}
		if bits == 128 {
			return "", fmt.Errorf("AT&T conversion %q: xmm mov not supported yet", line)
		}
		suf, err := attSizeSuffix(bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		// Large 64-bit immediates require movabsq in GAS.
		if dst.kind == "reg" && src.kind == "imm" && bits == 64 {
			v, perr := strconv.ParseInt(strings.TrimPrefix(src.text, "$"), 0, 64)
			if perr == nil && (v < -2147483648 || v > 2147483647) {
				return fmt.Sprintf("movabsq %s, %s", src.text, dst.text), nil
			}
		}
		return fmt.Sprintf("mov%s %s, %s", suf, src.text, dst.text), nil
	case "movsxd":
		if err := need(2); err != nil {
			return "", err
		}
		return fmt.Sprintf("movslq %s, %s", ops[1].text, ops[0].text), nil
	case "movq", "movd":
		if err := need(2); err != nil {
			return "", err
		}
		// The 64/32-bit GP<->XMM moves keep their mnemonic in GAS; only the
		// operand order flips.
		return fmt.Sprintf("%s %s, %s", mnem, ops[1].text, ops[0].text), nil
	case "movsx", "movzx":
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		srcBits := src.bits
		if srcBits == 0 {
			return "", fmt.Errorf("AT&T conversion %q: %s source width unknown", line, mnem)
		}
		if dst.kind != "reg" || dst.bits != 32 && dst.bits != 64 {
			return "", fmt.Errorf("AT&T conversion %q: unsupported %s destination %s", line, mnem, dst.text)
		}
		var srcCh, dstCh string
		switch srcBits {
		case 8:
			srcCh = "b"
		case 16:
			srcCh = "w"
		case 32:
			srcCh = "l"
		default:
			return "", fmt.Errorf("AT&T conversion %q: unsupported %s source width %d", line, mnem, srcBits)
		}
		if dst.bits == 32 {
			dstCh = "l"
		} else {
			dstCh = "q"
		}
		if mnem == "movsx" && srcBits == 32 {
			if dst.bits != 64 {
				return "", fmt.Errorf("AT&T conversion %q: invalid movsx 32->32", line)
			}
			return fmt.Sprintf("movslq %s, %s", src.text, dst.text), nil
		}
		kind := "movz"
		if mnem == "movsx" {
			kind = "movs"
		}
		return fmt.Sprintf("%s%s%s %s, %s", kind, srcCh, dstCh, src.text, dst.text), nil
	case "inc", "dec":
		if err := need(1); err != nil {
			return "", err
		}
		dst := ops[0]
		if dst.kind != "reg" || dst.bits == 0 {
			return "", fmt.Errorf("AT&T conversion %q: %s operands", line, mnem)
		}
		suf, err := attSizeSuffix(dst.bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("%s%s %s", mnem, suf, dst.text), nil
	case "lea":
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		if dst.kind != "reg" || src.kind != "mem" {
			return "", fmt.Errorf("AT&T conversion %q: lea operands", line)
		}
		suf, err := attSizeSuffix(dst.bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("lea%s %s, %s", suf, src.text, dst.text), nil
	case "add", "sub", "imul", "and", "or", "xor":
		if mnem == "imul" && len(ops) == 3 {
			if err := need(3); err != nil {
				return "", err
			}
			dst, src, imm := ops[0], ops[1], ops[2]
			bits := dst.bits
			if bits == 0 {
				bits = src.bits
			}
			suf, err := attSizeSuffix(bits)
			if err != nil {
				return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
			}
			return fmt.Sprintf("imul%s %s, %s, %s", suf, imm.text, src.text, dst.text), nil
		}
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		bits := dst.bits
		if bits == 0 {
			bits = src.bits
		}
		suf, err := attSizeSuffix(bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, src.text, dst.text), nil
	case "shl", "shr", "sar":
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		suf, err := attSizeSuffix(dst.bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, src.text, dst.text), nil
	case "cmp", "test":
		if err := need(2); err != nil {
			return "", err
		}
		left, right := ops[0], ops[1]
		bits := left.bits
		if bits == 0 {
			bits = right.bits
		}
		suf, err := attSizeSuffix(bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		// Intel computes left op right; AT&T writes source (right), dest (left).
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, right.text, left.text), nil
	case "div", "idiv":
		if err := need(1); err != nil {
			return "", err
		}
		bits := ops[0].bits
		if bits == 0 && ops[0].kind == "mem" {
			bits = 64
		}
		suf, err := attSizeSuffix(bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("%s%s %s", mnem, suf, ops[0].text), nil
	case "call", "jmp":
		if err := need(1); err != nil {
			return "", err
		}
		op := ops[0]
		if op.kind == "reg" || op.kind == "mem" {
			return mnem + " *" + op.text, nil
		}
		return mnem + " " + op.text, nil
	case "movsd", "movss", "movaps", "movapd", "movdqa", "movdqu",
		"addsd", "addss", "subsd", "subss", "mulsd", "mulss", "divsd", "divss",
		"sqrtsd", "sqrtss", "minsd", "minss", "maxsd", "maxss",
		"ucomisd", "ucomiss", "comisd", "comiss",
		"cvtss2sd", "cvtsd2ss", "cvtdq2ps", "cvtdq2pd", "cvttpd2dq", "cvtpd2dq",
		"andpd", "andps", "orpd", "orps", "xorpd", "xorps", "andnpd", "andnps",
		"pxor", "pand", "pandn", "por", "movmskpd", "movmskps":
		if err := need(2); err != nil {
			return "", err
		}
		// Scalar/packed SSE instructions use the same mnemonic in GAS; AT&T
		// only reverses the source/destination operand order.
		return fmt.Sprintf("%s %s, %s", mnem, ops[1].text, ops[0].text), nil
	case "cvtsi2sd", "cvtsi2ss":
		if err := need(2); err != nil {
			return "", err
		}
		src := ops[1]
		var suf string
		switch src.bits {
		case 32:
			suf = "l"
		case 64:
			suf = "q"
		default:
			return "", fmt.Errorf("AT&T conversion %q: %s needs 32/64-bit integer source, got %s", line, mnem, src.text)
		}
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, src.text, ops[0].text), nil
	case "cvttsd2si", "cvttss2si", "cvtsd2si", "cvtss2si":
		if err := need(2); err != nil {
			return "", err
		}
		dst := ops[0]
		var suf string
		switch dst.bits {
		case 32:
			suf = "l"
		case 64:
			suf = "q"
		default:
			return "", fmt.Errorf("AT&T conversion %q: %s needs 32/64-bit register destination, got %s", line, mnem, dst.text)
		}
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, ops[1].text, dst.text), nil
	case "push", "pop":
		if err := need(1); err != nil {
			return "", err
		}
		return mnem + "q " + ops[0].text, nil
	}
	// Condition branches and setcc: mnemonic already matches GAS spelling.
	if strings.HasPrefix(mnem, "j") {
		if err := need(1); err != nil {
			return "", err
		}
		return mnem + " " + ops[0].text, nil
	}
	if strings.HasPrefix(mnem, "set") {
		if err := need(1); err != nil {
			return "", err
		}
		return mnem + " " + ops[0].text, nil
	}
	if strings.HasPrefix(mnem, "cmov") {
		if err := need(2); err != nil {
			return "", err
		}
		dst, src := ops[0], ops[1]
		bits := dst.bits
		if bits == 0 {
			bits = src.bits
		}
		suf, err := attSizeSuffix(bits)
		if err != nil {
			return "", fmt.Errorf("AT&T conversion %q: %w", line, err)
		}
		return fmt.Sprintf("%s%s %s, %s", mnem, suf, src.text, dst.text), nil
	}
	return "", fmt.Errorf("AT&T conversion: unsupported instruction %q", line)
}
