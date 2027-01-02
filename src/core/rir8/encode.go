package rir8

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

const imageMagic = "RIR8"

// Image is a decoded RIR8/V2 bytecode image.
type Image struct {
	Name      string
	Version   int
	Entry     int
	Functions []*ImageFunction
	Globals   []*Global
}

// ImageFunction is one function inside a decoded image.
type ImageFunction struct {
	Name       string
	External   bool
	ParamCount int
	FrameSize  int64
	Consts     []Const
	Code       []byte
}

// Encode serializes a structured module into an RIR8/V2 bytecode image. It
// verifies the module and performs short/long branch relaxation.
func Encode(m *Module) ([]byte, error) {
	if err := m.Verify(); err != nil {
		return nil, err
	}
	if len(m.Globals) > 65535 {
		return nil, fmt.Errorf("too many globals (%d)", len(m.Globals))
	}
	var buf bytes.Buffer
	buf.WriteString(imageMagic)
	buf.WriteByte(Version2)
	buf.WriteByte(0) // flags
	entry := uint16(0xffff)
	if m.Entry >= 0 {
		entry = uint16(m.Entry)
	}
	writeU16(&buf, entry)
	writeU16(&buf, uint16(len(m.Functions)))
	writeU16(&buf, uint16(len(m.Globals)))
	writeU16(&buf, 0)
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if len(fn.Name) > 255 {
			return nil, fmt.Errorf("func @%s name exceeds 255 bytes", fn.Name)
		}
		buf.WriteByte(byte(len(fn.Name)))
		buf.WriteString(fn.Name)
		flags := byte(0)
		if fn.External {
			flags |= 1
		}
		buf.WriteByte(flags)
		buf.WriteByte(byte(fn.ParamCount))
		writeU32(&buf, uint32(fn.FrameSize))
		if len(fn.Consts) > 65535 {
			return nil, fmt.Errorf("func @%s too many constants", fn.Name)
		}
		writeU16(&buf, uint16(len(fn.Consts)))
		for _, c := range fn.Consts {
			buf.WriteByte(byte(c.Kind))
			switch c.Kind {
			case ConstInt:
				writeU64(&buf, c.Int)
			case ConstAddr:
				if len(c.Symbol) > 255 {
					return nil, fmt.Errorf("func @%s const symbol too long", fn.Name)
				}
				buf.WriteByte(byte(len(c.Symbol)))
				buf.WriteString(c.Symbol)
				writeU64(&buf, uint64(c.Addend))
			default:
				return nil, fmt.Errorf("func @%s bad const kind %d", fn.Name, c.Kind)
			}
		}
		var code []byte
		if !fn.External {
			var err error
			code, err = encodeFunction(fn)
			if err != nil {
				return nil, fmt.Errorf("func @%s: %w", fn.Name, err)
			}
		}
		writeU32(&buf, uint32(len(code)))
		buf.Write(code)
	}
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		if len(g.Name) > 255 {
			return nil, fmt.Errorf("global @%s name exceeds 255 bytes", g.Name)
		}
		buf.WriteByte(byte(len(g.Name)))
		buf.WriteString(g.Name)
		flags := byte(0)
		if g.External {
			flags |= 1
		}
		buf.WriteByte(flags)
		writeU32(&buf, uint32(g.Size))
		writeU32(&buf, uint32(g.Align))
		buf.Write(g.Data)
		if len(g.Relocs) > 65535 {
			return nil, fmt.Errorf("global @%s too many relocations", g.Name)
		}
		writeU16(&buf, uint16(len(g.Relocs)))
		for _, rel := range g.Relocs {
			if len(rel.Symbol) > 255 {
				return nil, fmt.Errorf("global @%s reloc symbol too long", g.Name)
			}
			writeU32(&buf, uint32(rel.Offset))
			buf.WriteByte(byte(len(rel.Symbol)))
			buf.WriteString(rel.Symbol)
			writeU64(&buf, uint64(rel.Addend))
		}
	}
	return buf.Bytes(), nil
}

func writeU16(b *bytes.Buffer, v uint16) {
	var tmp [2]byte
	binary.LittleEndian.PutUint16(tmp[:], v)
	b.Write(tmp[:])
}

func writeU32(b *bytes.Buffer, v uint32) {
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], v)
	b.Write(tmp[:])
}

func writeU64(b *bytes.Buffer, v uint64) {
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	b.Write(tmp[:])
}

func isBranchOp(op Op) bool {
	switch op {
	case OpJmp, OpJnz, OpJz, OpJmp16, OpJnz16, OpJz16:
		return true
	}
	return false
}

func instrLen(in *Instr, long bool) int {
	n := 1 + len(in.Args)
	if in.Op == OpCmp {
		n++
	}
	if isBranchOp(in.Op) {
		if long {
			return n + 2
		}
		return n + 1
	}
	return n
}

func encodeFunction(fn *Function) ([]byte, error) {
	long := map[*Instr]bool{}
	offsets := make([]int, len(fn.Blocks))
	branchCount := 0
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && isBranchOp(in.Op) {
				branchCount++
				if in.Op == OpJmp16 || in.Op == OpJnz16 || in.Op == OpJz16 {
					long[in] = true
				}
			}
		}
	}
	for iter := 0; iter <= branchCount+1; iter++ {
		pc := 0
		for bi, b := range fn.Blocks {
			offsets[bi] = pc
			for _, in := range b.Instrs {
				pc += instrLen(in, long[in])
			}
		}
		changed := false
		for bi, b := range fn.Blocks {
			cur := offsets[bi]
			for _, in := range b.Instrs {
				l := instrLen(in, long[in])
				if isBranchOp(in.Op) {
					target := offsets[in.Target]
					rel := target - (cur + l)
					if !long[in] {
						if rel < -128 || rel > 127 {
							long[in] = true
							changed = true
						}
					} else if rel < -32768 || rel > 32767 {
						return nil, fmt.Errorf("branch to block %d needs %d bytes; long branch is still 16-bit", in.Target, rel)
					}
				}
				cur += l
			}
		}
		if !changed {
			var code []byte
			for bi, b := range fn.Blocks {
				cur := offsets[bi]
				for _, in := range b.Instrs {
					l := instrLen(in, long[in])
					if isBranchOp(in.Op) {
						rel := offsets[in.Target] - (cur + l)
						op := in.Op
						if long[in] {
							switch op {
							case OpJmp, OpJmp16:
								op = OpJmp16
							case OpJnz, OpJnz16:
								op = OpJnz16
							case OpJz, OpJz16:
								op = OpJz16
							}
						} else if op == OpJmp16 || op == OpJnz16 || op == OpJz16 {
							// Pre-existing long forms stay long via long[in].
							return nil, fmt.Errorf("internal: long branch not marked")
						}
						code = append(code, byte(op))
						code = append(code, in.Args...)
						if long[in] {
							code = append(code, byte(rel), byte(rel>>8))
						} else {
							code = append(code, byte(int8(rel)))
						}
					} else {
						code = append(code, byte(in.Op))
						if in.Op == OpCmp {
							code = append(code, byte(in.Cond))
						}
						code = append(code, in.Args...)
					}
					cur += l
				}
			}
			return code, nil
		}
	}
	return nil, fmt.Errorf("branch relaxation did not converge")
}

// DecodeImage parses an RIR8/V2 bytecode image.
func DecodeImage(data []byte) (*Image, error) {
	if len(data) < 14 {
		return nil, fmt.Errorf("rir8 image too short (%d bytes)", len(data))
	}
	if string(data[:4]) != imageMagic {
		return nil, fmt.Errorf("bad rir8 magic %q", data[:4])
	}
	version := int(data[4])
	if version != Version2 {
		return nil, fmt.Errorf("unsupported RIR8 image version %d (want %d)", version, Version2)
	}
	flags := data[5]
	if flags != 0 {
		return nil, fmt.Errorf("unsupported RIR8 image flags 0x%x", flags)
	}
	pos := 6
	readU16 := func() (uint16, error) {
		if pos+2 > len(data) {
			return 0, fmt.Errorf("truncated image at %d", pos)
		}
		v := binary.LittleEndian.Uint16(data[pos:])
		pos += 2
		return v, nil
	}
	readU32 := func() (uint32, error) {
		if pos+4 > len(data) {
			return 0, fmt.Errorf("truncated image at %d", pos)
		}
		v := binary.LittleEndian.Uint32(data[pos:])
		pos += 4
		return v, nil
	}
	readU64 := func() (uint64, error) {
		if pos+8 > len(data) {
			return 0, fmt.Errorf("truncated image at %d", pos)
		}
		v := binary.LittleEndian.Uint64(data[pos:])
		pos += 8
		return v, nil
	}
	readName := func() (string, error) {
		if pos >= len(data) {
			return "", fmt.Errorf("truncated name at %d", pos)
		}
		n := int(data[pos])
		pos++
		if pos+n > len(data) {
			return "", fmt.Errorf("truncated name bytes at %d", pos)
		}
		s := string(data[pos : pos+n])
		pos += n
		return s, nil
	}
	entryRaw, err := readU16()
	if err != nil {
		return nil, err
	}
	entry := -1
	if entryRaw != 0xffff {
		entry = int(entryRaw)
	}
	funcCount, err := readU16()
	if err != nil {
		return nil, err
	}
	globalCount, err := readU16()
	if err != nil {
		return nil, err
	}
	if _, err := readU16(); err != nil { // reserved
		return nil, err
	}
	img := &Image{Name: "rir8", Version: version, Entry: entry}
	for i := 0; i < int(funcCount); i++ {
		name, err := readName()
		if err != nil {
			return nil, err
		}
		if pos >= len(data) {
			return nil, fmt.Errorf("truncated function flags")
		}
		fflags := data[pos]
		pos++
		if pos >= len(data) {
			return nil, fmt.Errorf("truncated function params")
		}
		pc := int(data[pos])
		pos++
		frame, err := readU32()
		if err != nil {
			return nil, err
		}
		constCount, err := readU16()
		if err != nil {
			return nil, err
		}
		fn := &ImageFunction{
			Name:       name,
			External:   fflags&1 != 0,
			ParamCount: pc,
			FrameSize:  int64(frame),
		}
		if fflags&^byte(1) != 0 {
			return nil, fmt.Errorf("func @%s: unknown flags 0x%x", name, fflags)
		}
		for ci := 0; ci < int(constCount); ci++ {
			if pos >= len(data) {
				return nil, fmt.Errorf("truncated const kind")
			}
			kind := ConstKind(data[pos])
			pos++
			c := Const{Kind: kind}
			switch kind {
			case ConstInt:
				v, err := readU64()
				if err != nil {
					return nil, err
				}
				c.Int = v
			case ConstAddr:
				sym, err := readName()
				if err != nil {
					return nil, err
				}
				add, err := readU64()
				if err != nil {
					return nil, err
				}
				c.Symbol = sym
				c.Addend = int64(add)
			default:
				return nil, fmt.Errorf("func @%s const %d: bad kind %d", name, ci, kind)
			}
			fn.Consts = append(fn.Consts, c)
		}
		codeSize, err := readU32()
		if err != nil {
			return nil, err
		}
		if pos+int(codeSize) > len(data) {
			return nil, fmt.Errorf("func @%s: truncated code (%d bytes at %d)", name, codeSize, pos)
		}
		fn.Code = append([]byte(nil), data[pos:pos+int(codeSize)]...)
		pos += int(codeSize)
		img.Functions = append(img.Functions, fn)
	}
	for i := 0; i < int(globalCount); i++ {
		name, err := readName()
		if err != nil {
			return nil, err
		}
		if pos >= len(data) {
			return nil, fmt.Errorf("truncated global flags")
		}
		gflags := data[pos]
		pos++
		if gflags&^byte(1) != 0 {
			return nil, fmt.Errorf("global @%s: unknown flags 0x%x", name, gflags)
		}
		size, err := readU32()
		if err != nil {
			return nil, err
		}
		align, err := readU32()
		if err != nil {
			return nil, err
		}
		if pos+int(size) > len(data) {
			return nil, fmt.Errorf("global @%s: truncated data", name)
		}
		g := &Global{
			Name:     name,
			External: gflags&1 != 0,
			Size:     int64(size),
			Align:    int(align),
			Data:     append([]byte(nil), data[pos:pos+int(size)]...),
		}
		pos += int(size)
		relCount, err := readU16()
		if err != nil {
			return nil, err
		}
		for ri := 0; ri < int(relCount); ri++ {
			off, err := readU32()
			if err != nil {
				return nil, err
			}
			sym, err := readName()
			if err != nil {
				return nil, err
			}
			add, err := readU64()
			if err != nil {
				return nil, err
			}
			g.Relocs = append(g.Relocs, Reloc{Offset: int64(off), Symbol: sym, Addend: int64(add)})
		}
		img.Globals = append(img.Globals, g)
	}
	if pos != len(data) {
		return nil, fmt.Errorf("trailing %d bytes after RIR8 image", len(data)-pos)
	}
	return img, nil
}

type decodedInstr struct {
	off       int
	end       int
	op        Op
	args      []uint8
	cond      Cond
	rel       int
	targetOff int
	targetPC  int
}

func decodeCode(code []byte) ([]decodedInstr, map[int]int, error) {
	var out []decodedInstr
	pc := 0
	for pc < len(code) {
		start := pc
		op := Op(code[pc])
		pc++
		info, ok := rir8Ops[op]
		if !ok {
			return nil, nil, fmt.Errorf("code offset %d: unknown opcode 0x%02x", start, byte(op))
		}
		var args []uint8
		var cond Cond
		rel := 0
		if op == OpCmp {
			if pc >= len(code) {
				return nil, nil, fmt.Errorf("code offset %d: truncated cmp condition", start)
			}
			cond = Cond(code[pc])
			pc++
		}
		n := info.Operands
		if pc+n > len(code) {
			return nil, nil, fmt.Errorf("code offset %d: %s truncated operands", start, info.Name)
		}
		args = append([]uint8(nil), code[pc:pc+n]...)
		pc += n
		if info.Branch {
			switch op {
			case OpJmp, OpJnz, OpJz:
				if pc >= len(code) {
					return nil, nil, fmt.Errorf("code offset %d: %s truncated offset", start, info.Name)
				}
				rel = int(int8(code[pc]))
				pc++
			case OpJmp16, OpJnz16, OpJz16:
				if pc+2 > len(code) {
					return nil, nil, fmt.Errorf("code offset %d: %s truncated offset16", start, info.Name)
				}
				rel = int(int16(binary.LittleEndian.Uint16(code[pc:])))
				pc += 2
			}
		}
		out = append(out, decodedInstr{off: start, end: pc, op: op, args: args, cond: cond, rel: rel})
	}
	byOff := make(map[int]int, len(out))
	for i, in := range out {
		byOff[in.off] = i
	}
	for i := range out {
		in := &out[i]
		if in.op == OpJmp || in.op == OpJnz || in.op == OpJz ||
			in.op == OpJmp16 || in.op == OpJnz16 || in.op == OpJz16 {
			target := in.end + in.rel
			idx, ok := byOff[target]
			if !ok {
				return nil, nil, fmt.Errorf("code offset %d: branch target %d is not an instruction boundary", in.off, target)
			}
			in.targetOff = target
			in.targetPC = idx
		}
	}
	return out, byOff, nil
}

// VerifyImage structurally verifies a decoded RIR8/V2 image.
func VerifyImage(img *Image) error {
	if img == nil {
		return fmt.Errorf("nil rir8 image")
	}
	if img.Version != Version2 {
		return fmt.Errorf("unsupported RIR8 image version %d", img.Version)
	}
	if len(img.Functions) > MaxFunctionIdx+1 {
		return fmt.Errorf("image has %d functions; 8-bit call indices allow at most %d", len(img.Functions), MaxFunctionIdx+1)
	}
	funcNames := map[string]bool{}
	for i, fn := range img.Functions {
		if fn == nil {
			return fmt.Errorf("image function %d is nil", i)
		}
		if fn.Name == "" {
			return fmt.Errorf("image function %d has empty name", i)
		}
		if funcNames[fn.Name] {
			return fmt.Errorf("duplicate function %q", fn.Name)
		}
		funcNames[fn.Name] = true
	}
	globalNames := map[string]bool{}
	for i, g := range img.Globals {
		if g == nil {
			return fmt.Errorf("image global %d is nil", i)
		}
		if g.Name == "" {
			return fmt.Errorf("image global %d has empty name", i)
		}
		if globalNames[g.Name] {
			return fmt.Errorf("duplicate global %q", g.Name)
		}
		globalNames[g.Name] = true
	}
	for _, g := range img.Globals {
		if g.Size < 0 || int64(len(g.Data)) != g.Size {
			return fmt.Errorf("global @%s: data length %d != size %d", g.Name, len(g.Data), g.Size)
		}
		if g.Align < 1 || g.Align&(g.Align-1) != 0 {
			return fmt.Errorf("global @%s: bad align %d", g.Name, g.Align)
		}
		for ri, rel := range g.Relocs {
			if rel.Offset < 0 || rel.Offset+8 > g.Size {
				return fmt.Errorf("global @%s reloc %d offset %d out of range", g.Name, ri, rel.Offset)
			}
			if !globalNames[rel.Symbol] && !funcNames[rel.Symbol] {
				return fmt.Errorf("global @%s reloc %d unknown symbol %q", g.Name, ri, rel.Symbol)
			}
		}
	}
	if img.Entry != -1 {
		if img.Entry < 0 || img.Entry >= len(img.Functions) {
			return fmt.Errorf("entry function %d out of range", img.Entry)
		}
		if img.Functions[img.Entry].External {
			return fmt.Errorf("entry function @%s is external", img.Functions[img.Entry].Name)
		}
	}
	for fi, fn := range img.Functions {
		if fn.ParamCount < 0 || fn.ParamCount > MaxCallArgs {
			return fmt.Errorf("func @%s: bad param count %d", fn.Name, fn.ParamCount)
		}
		if fn.FrameSize < 0 || fn.FrameSize > 1<<24 {
			return fmt.Errorf("func @%s: bad frame size %d", fn.Name, fn.FrameSize)
		}
		if fn.External {
			if len(fn.Code) != 0 || len(fn.Consts) != 0 || fn.FrameSize != 0 {
				return fmt.Errorf("func @%s: external function carries code/consts/frame", fn.Name)
			}
			continue
		}
		if len(fn.Consts) > MaxConsts {
			return fmt.Errorf("func @%s: %d constants exceed 8-bit limit", fn.Name, len(fn.Consts))
		}
		for ci, c := range fn.Consts {
			if c.Kind == ConstAddr {
				if !globalNames[c.Symbol] && !funcNames[c.Symbol] {
					return fmt.Errorf("func @%s const %d: unknown symbol %q", fn.Name, ci, c.Symbol)
				}
			}
		}
		code, _, err := decodeCode(fn.Code)
		if err != nil {
			return fmt.Errorf("func @%s: %w", fn.Name, err)
		}
		if len(code) == 0 {
			return fmt.Errorf("func @%s: empty code", fn.Name)
		}
		for ii, in := range code {
			info := rir8Ops[in.op]
			where := fmt.Sprintf("func @%s code+%d %s", fn.Name, in.off, info.Name)
			switch in.op {
			case OpLdc:
				if int(in.args[1]) >= len(fn.Consts) {
					return fmt.Errorf("%s: const index %d out of range", where, in.args[1])
				}
			case OpNorm:
				switch in.args[2] {
				case 8, 16, 32, 64:
				default:
					return fmt.Errorf("%s: bad norm width %d", where, in.args[2])
				}
				if in.args[3] > 1 {
					return fmt.Errorf("%s: bad norm signed flag %d", where, in.args[3])
				}
			case OpCmp:
				if in.cond > CondUge {
					return fmt.Errorf("%s: bad cond %d", where, in.cond)
				}
			case OpCall:
				callee := int(in.args[0])
				if callee >= len(img.Functions) {
					return fmt.Errorf("%s: callee %d out of range", where, callee)
				}
				if int(in.args[1])+img.Functions[callee].ParamCount > SlotCount {
					return fmt.Errorf("%s: argument window exceeds slot file", where)
				}
			}
			_ = ii
		}
		last := code[len(code)-1]
		if !rir8Ops[last.op].Terminator {
			return fmt.Errorf("func @%s: code does not end in a terminator", fn.Name)
		}
		_ = fi
	}
	return nil
}

// DisassembleImage renders a decoded image as deterministic textual bytecode
// with offsets and branch-target labels.
func DisassembleImage(img *Image) (string, error) {
	if err := VerifyImage(img); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "rir8/v%d image entry=%d functions=%d globals=%d\n", img.Version, img.Entry, len(img.Functions), len(img.Globals))
	for _, g := range img.Globals {
		kind := "global"
		if g.External {
			kind = "extern_global"
		}
		fmt.Fprintf(&b, "%s @%s size=%d align=%d\n", kind, g.Name, g.Size, g.Align)
	}
	for fi, fn := range img.Functions {
		if fn.External {
			fmt.Fprintf(&b, "extern func #%d @%s params=%d\n", fi, fn.Name, fn.ParamCount)
			continue
		}
		fmt.Fprintf(&b, "func #%d @%s params=%d frame=%d\n", fi, fn.Name, fn.ParamCount, fn.FrameSize)
		for ci, c := range fn.Consts {
			fmt.Fprintf(&b, "  const %d = %s\n", ci, constString(c))
		}
		ins, _, err := decodeCode(fn.Code)
		if err != nil {
			return "", err
		}
		targets := map[int]bool{}
		for _, in := range ins {
			if in.op == OpJmp || in.op == OpJnz || in.op == OpJz ||
				in.op == OpJmp16 || in.op == OpJnz16 || in.op == OpJz16 {
				targets[in.targetOff] = true
			}
		}
		for _, in := range ins {
			if targets[in.off] {
				fmt.Fprintf(&b, ".L%04x:\n", in.off)
			}
			info := rir8Ops[in.op]
			var txt string
			switch {
			case in.op == OpCmp:
				txt = fmt.Sprintf("cmp %s, %d, %d, %d", in.cond, in.args[0], in.args[1], in.args[2])
			case in.op == OpJmp || in.op == OpJmp16:
				txt = fmt.Sprintf("%s .L%04x", info.Name, in.targetOff)
			case in.op == OpJnz || in.op == OpJz || in.op == OpJnz16 || in.op == OpJz16:
				txt = fmt.Sprintf("%s %d, .L%04x", info.Name, in.args[0], in.targetOff)
			default:
				txt = info.Name
				for _, a := range in.args {
					txt += fmt.Sprintf(" %d", a)
				}
				if in.op == OpLdc && int(in.args[1]) < len(fn.Consts) {
					txt += " ; " + constString(fn.Consts[in.args[1]])
				}
			}
			fmt.Fprintf(&b, "  %04x: %s\n", in.off, txt)
		}
	}
	return b.String(), nil
}
