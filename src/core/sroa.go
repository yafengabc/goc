package core

import (
	"fmt"
	"sort"
)

const (
	sroaMaxObjectSize = 64
	sroaMaxSlots      = 16
)

// ScalarReplaceAllocas (SROA) rewrites small non-escaping aggregate allocas
// whose memory accesses are provably disjoint scalar fields at constant byte
// offsets into one scalar alloca per accessed field. It is intended to run
// before PromoteAllocas, which then promotes those scalar allocas to SSA.
//
// Conservative eligibility rules:
//   - only struct/array allocas up to 64 bytes
//   - every derived pointer use must be a constant-offset GEP/bitcast feeding
//     a non-volatile scalar load/store
//   - accesses must be non-overlapping unless identical in offset/size/type
//   - no address escape (call/return/store as value/phi/select/dynamic GEP/...)
//   - pointer-typed fields are allowed, but storing the address of a candidate
//     object into memory keeps that source object in memory
func ScalarReplaceAllocas(m *Module) error {
	if m == nil {
		return fmt.Errorf("nil module")
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("sroa input: %w", err)
	}
	ti := m.Target
	if ti == nil {
		ti = X86_64Windows()
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		sroaFunction(fn, ti)
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("sroa output: %w", err)
	}
	return nil
}

type sroaAddr struct {
	alloca  *Instr
	off     int64
	ptrType *Type
}

type sroaAccess struct {
	instr *Instr
	off   int64
	typ   *Type
	size  int64
}

type sroaSlot struct {
	off  int64
	typ  *Type
	size int64
}

func sroaScalarType(t *Type, ti *TargetInfo) bool {
	if t == nil || t.IsVoid() || t.IsAggregate() || t.IsFunc() {
		return false
	}
	if !(t.IsInt() || t.IsFloat() || t.IsPtr()) {
		return false
	}
	sz, err := ti.SizeOf(t)
	return err == nil && sz > 0 && sz <= 8
}

func sroaFunction(fn *Function, ti *TargetInfo) bool {
	// Candidate aggregate allocas in deterministic program order.
	var candidates []*Instr
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpAlloca || in.Result == nil || in.AllocType == nil {
				continue
			}
			if !in.AllocType.IsAggregate() {
				continue
			}
			sz, err := ti.SizeOf(in.AllocType)
			if err != nil || sz <= 0 || sz > sroaMaxObjectSize {
				continue
			}
			candidates = append(candidates, in)
		}
	}
	if len(candidates) == 0 {
		return false
	}

	derived := map[*Value]sroaAddr{}
	for _, ai := range candidates {
		derived[ai.Result] = sroaAddr{alloca: ai, off: 0, ptrType: ai.Result.Type}
	}
	bad := map[*Instr]bool{}

	// Pass 1: propagate constant offsets through GEP and pointer bitcast.
	// Any derivation that cannot be represented keeps its source object in
	// memory; a dynamic GEP is an all-or-nothing escape for that object.
	maxIter := len(fn.Values) + 2
	for iter := 0; iter < maxIter; iter++ {
		changed := false
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Result == nil {
					continue
				}
				switch in.Op {
				case OpGEP:
					if len(in.Args) < 1 || in.Args[0] == nil {
						continue
					}
					base, ok := derived[in.Args[0]]
					if !ok {
						continue
					}
					allConst := true
					for _, a := range in.Args[1:] {
						if a == nil || a.Kind != VConstInt {
							allConst = false
							break
						}
					}
					if !allConst {
						bad[base.alloca] = true
						continue
					}
					off, err := GEPByteOffset(ti, base.ptrType, in.Args[1:])
					if err != nil {
						bad[base.alloca] = true
						continue
					}
					if _, exists := derived[in.Result]; !exists {
						derived[in.Result] = sroaAddr{alloca: base.alloca, off: base.off + off, ptrType: in.Result.Type}
						changed = true
					}
				case OpBitCast:
					if len(in.Args) != 1 || in.Args[0] == nil {
						continue
					}
					base, ok := derived[in.Args[0]]
					if !ok {
						continue
					}
					if in.Result.Type == nil || !in.Result.Type.IsPtr() {
						bad[base.alloca] = true
						continue
					}
					if _, exists := derived[in.Result]; !exists {
						derived[in.Result] = sroaAddr{alloca: base.alloca, off: base.off, ptrType: in.Result.Type}
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}

	accesses := map[*Instr][]sroaAccess{}
	addrOf := func(v *Value) (sroaAddr, bool) {
		if v == nil {
			return sroaAddr{}, false
		}
		a, ok := derived[v]
		return a, ok
	}
	markAddrBad := func(v *Value) {
		if da, ok := addrOf(v); ok {
			bad[da.alloca] = true
		}
	}
	recordAccess := func(obj *Instr, in *Instr, a sroaAddr) {
		if bad[obj] || in == nil {
			bad[obj] = true
			return
		}
		if a.ptrType == nil || !a.ptrType.IsPtr() || a.ptrType.Elem == nil {
			bad[obj] = true
			return
		}
		typ := a.ptrType.Elem
		if !sroaScalarType(typ, ti) {
			bad[obj] = true
			return
		}
		sz, err := ti.SizeOf(typ)
		if err != nil || sz <= 0 {
			bad[obj] = true
			return
		}
		objSize, err := ti.SizeOf(obj.AllocType)
		if err != nil || a.off < 0 || a.off+sz > objSize {
			bad[obj] = true
			return
		}
		align, err := ti.AlignOf(typ)
		if err != nil {
			bad[obj] = true
			return
		}
		if align > 1 && a.off%int64(align) != 0 {
			bad[obj] = true
			return
		}
		accesses[obj] = append(accesses[obj], sroaAccess{instr: in, off: a.off, typ: typ, size: sz})
	}

	// Pass 2: validate every use of every derived pointer. Anything not
	// explicitly recognized as an address-building step or a direct
	// non-volatile scalar load/store is treated as an escape.
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpGEP:
				if len(in.Args) < 1 {
					continue
				}
				if da, ok := addrOf(in.Args[0]); ok {
					// The base is only consumed by this address calculation.
					// If the result was not derived, pass 1 already marked
					// this object bad (dynamic or invalid GEP).
					db, resultDerived := addrOf(in.Result)
					if !resultDerived || db.alloca != da.alloca {
						bad[da.alloca] = true
					}
				}
				for _, a := range in.Args[1:] {
					markAddrBad(a)
				}
			case OpBitCast:
				if len(in.Args) == 1 {
					if da, ok := addrOf(in.Args[0]); ok {
						db, resultDerived := addrOf(in.Result)
						if !resultDerived || db.alloca != da.alloca {
							bad[da.alloca] = true
						}
					}
				} else {
					for _, a := range in.Args {
						markAddrBad(a)
					}
				}
			case OpLoad:
				if len(in.Args) < 1 || in.Args[0] == nil {
					continue
				}
				if da, ok := addrOf(in.Args[0]); ok {
					if in.Volatile || len(in.Args) != 1 || in.Result == nil {
						bad[da.alloca] = true
					} else {
						recordAccess(da.alloca, in, da)
					}
				}
				for _, a := range in.Args[1:] {
					markAddrBad(a)
				}
			case OpStore:
				if len(in.Args) != 2 {
					for _, a := range in.Args {
						markAddrBad(a)
					}
					continue
				}
				if da, ok := addrOf(in.Args[0]); ok {
					if in.Volatile {
						bad[da.alloca] = true
					} else {
						recordAccess(da.alloca, in, da)
					}
				}
				// Storing an object address as a value escapes that object.
				markAddrBad(in.Args[1])
			default:
				for _, a := range in.Args {
					markAddrBad(a)
				}
				markAddrBad(in.Indirect)
				for _, inc := range in.Incoming {
					markAddrBad(inc.Value)
				}
			}
		}
	}

	// Pass 3: build non-overlapping scalar slots and rewrite pointer operands.
	newBefore := map[*Instr][]*Instr{}
	rewrite := map[*Instr]*Value{}
	changed := false
	for _, ai := range candidates {
		if bad[ai] || len(accesses[ai]) == 0 {
			continue
		}
		var slots []*sroaSlot
		ok := true
		for _, ac := range accesses[ai] {
			matched := false
			for _, sl := range slots {
				overlap := ac.off < sl.off+sl.size && sl.off < ac.off+ac.size
				if overlap {
					if ac.off == sl.off && ac.size == sl.size && ac.typ.Equal(sl.typ) {
						matched = true
					} else {
						ok = false
					}
					break
				}
			}
			if !ok {
				break
			}
			if matched {
				continue
			}
			if len(slots) >= sroaMaxSlots {
				ok = false
				break
			}
			slots = append(slots, &sroaSlot{off: ac.off, typ: ac.typ, size: ac.size})
		}
		if !ok || len(slots) == 0 {
			continue
		}
		sort.Slice(slots, func(i, j int) bool {
			if slots[i].off != slots[j].off {
				return slots[i].off < slots[j].off
			}
			return slots[i].size < slots[j].size
		})
		blk := ai.Result.Block
		if blk == nil {
			continue
		}
		slotVals := make([]*Value, len(slots))
		adds := make([]*Instr, len(slots))
		for i, sl := range slots {
			nv := fn.newValue(VReg, PtrTo(sl.typ), "")
			ni := &Instr{Op: OpAlloca, AllocType: sl.typ, Result: nv}
			nv.Def = ni
			nv.Block = blk
			slotVals[i] = nv
			adds[i] = ni
		}
		newBefore[ai] = append(newBefore[ai], adds...)
		for _, ac := range accesses[ai] {
			for i, sl := range slots {
				if ac.off == sl.off && ac.size == sl.size && ac.typ.Equal(sl.typ) {
					rewrite[ac.instr] = slotVals[i]
					break
				}
			}
		}
		changed = true
	}
	if !changed {
		return false
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		out := make([]*Instr, 0, len(b.Instrs)+4)
		for _, in := range b.Instrs {
			if add := newBefore[in]; len(add) > 0 {
				out = append(out, add...)
			}
			if repl, ok := rewrite[in]; ok {
				in.Args[0] = repl
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	return true
}
