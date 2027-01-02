package alias

import "testing"

func objLoc(kind ObjectKind, name string, off, size, align int64, escaped bool) Location {
	return Location{
		Object:      Object{Kind: kind, Name: name},
		Offset:      off,
		OffsetKnown: true,
		Size:        size,
		Align:       int(align),
		Escaped:     escaped,
	}
}

func TestAliasConcreteRoots(t *testing.T) {
	a := NewAnalyzer()
	g1 := objLoc(GlobalObject, "g1", 0, 4, 4, true)
	g2 := objLoc(GlobalObject, "g2", 0, 4, 4, true)
	al1 := objLoc(AllocaObject, "1", 0, 4, 4, false)
	al2 := objLoc(AllocaObject, "2", 0, 4, 4, false)
	unknown := objLoc(UnknownObject, "", 0, 0, 0, false)

	cases := []struct {
		name string
		x, y Location
		want AliasResult
	}{
		{"distinct globals", g1, g2, NoAlias},
		{"distinct allocas", al1, al2, NoAlias},
		{"same exact global", g1, g1, MustAlias},
		{"same exact alloca", al1, al1, MustAlias},
		{"unknown vs global", unknown, g1, MayAlias},
		{"unknown vs unescaped alloca", unknown, al1, NoAlias},
		{"unknown vs escaped alloca", unknown, al1.WithEscaped(true), MayAlias},
		{"unknown vs private stack slot", unknown, objLoc(StackSlotObject, "s", 0, 4, 4, false), NoAlias},
		{"unknown vs escaped stack slot", unknown, objLoc(StackSlotObject, "s", 0, 4, 4, true), MayAlias},
		{"null vs global", objLoc(NullObject, "null", 0, 4, 4, true), g1, NoAlias},
	}
	for _, tc := range cases {
		if got := a.Alias(tc.x, tc.y); got != tc.want {
			t.Errorf("%s: Alias = %v, want %v", tc.name, got, tc.want)
		}
		if got := a.Alias(tc.y, tc.x); got != tc.want {
			t.Errorf("%s reversed: Alias = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAliasRangesAlignmentAndUnknownOffsets(t *testing.T) {
	a := NewAnalyzer()
	base := objLoc(AllocaObject, "a", 0, 4, 4, false)
	cases := []struct {
		name string
		x, y Location
		want AliasResult
	}{
		{
			"disjoint byte ranges in same object",
			objLoc(AllocaObject, "a", 0, 4, 4, false),
			objLoc(AllocaObject, "a", 4, 4, 4, false),
			NoAlias,
		},
		{
			"partial overlap",
			objLoc(AllocaObject, "a", 0, 8, 4, false),
			objLoc(AllocaObject, "a", 4, 4, 4, false),
			MayAlias,
		},
		{
			"unknown offset same root",
			Location{Object: base.Object, OffsetKnown: false, Size: 4, Align: 4},
			base,
			MayAlias,
		},
		{
			"unknown size same root",
			objLoc(AllocaObject, "a", 0, 0, 4, false),
			base,
			MayAlias,
		},
		{
			"unspecified alignment still exact",
			Location{Object: base.Object, OffsetKnown: true, Size: 4, Align: 0},
			base,
			MustAlias,
		},
		{
			"misaligned access conservative",
			objLoc(AllocaObject, "a", 2, 4, 4, false),
			objLoc(AllocaObject, "a", 64, 4, 4, false),
			MayAlias,
		},
		{
			"non power of two alignment conservative",
			objLoc(AllocaObject, "a", 0, 4, 3, false),
			base,
			MayAlias,
		},
		{
			"overflowing range conservative",
			objLoc(AllocaObject, "a", int64(^uint64(0)>>1)-1, 4, 1, false),
			objLoc(AllocaObject, "a", 0, 4, 1, false),
			MayAlias,
		},
		{
			"misaligned access still distinct root",
			objLoc(AllocaObject, "a", 2, 4, 4, false),
			objLoc(AllocaObject, "b", 2, 4, 4, false),
			NoAlias,
		},
	}
	for _, tc := range cases {
		if got := a.Alias(tc.x, tc.y); got != tc.want {
			t.Errorf("%s: Alias = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMemoryEffectsBarriersAndPrivacy(t *testing.T) {
	a := NewAnalyzer()
	g := objLoc(GlobalObject, "g", 0, 4, 4, true)
	private := objLoc(AllocaObject, "a", 0, 4, 4, false)
	escaped := private.WithEscaped(true)
	slot := objLoc(StackSlotObject, "s", 0, 4, 4, false)
	escapedSlot := slot.WithEscaped(true)

	store := StoreEffect(g, 4, false, false)
	if !a.MayClobber(store, g) || a.MayClobber(store, objLoc(GlobalObject, "h", 0, 4, 4, true)) {
		t.Fatalf("regular store clobber query is wrong")
	}
	if a.MayRead(store, g) {
		t.Fatalf("write-only store must not MayRead")
	}
	load := LoadEffect(g, 4, false, false)
	if !a.MayRead(load, g) || a.MayClobber(load, g) {
		t.Fatalf("regular load query is wrong")
	}

	for _, tc := range []struct {
		name string
		eff  Effect
	}{
		{"volatile load", LoadEffect(g, 4, true, false)},
		{"volatile store", StoreEffect(g, 4, true, false)},
		{"atomic load", LoadEffect(g, 4, false, true)},
		{"atomic store", StoreEffect(g, 4, false, true)},
		{"call", CallEffect()},
		{"inline asm", InlineAsmEffect()},
		{"unknown", UnknownEffect()},
	} {
		if !a.IsBarrier(tc.eff) {
			t.Errorf("%s: IsBarrier = false", tc.name)
		}
	}

	if !a.MayRead(LoadEffect(g, 4, true, false), private) || a.MayClobber(LoadEffect(g, 4, true, false), private) {
		t.Errorf("volatile load must conservatively MayRead every location and stay read-only")
	}
	if !a.MayClobber(StoreEffect(g, 4, false, true), private) || a.MayRead(StoreEffect(g, 4, false, true), private) {
		t.Errorf("atomic store must conservatively MayClobber every location and stay write-only")
	}

	call := CallEffect()
	if !a.MayRead(call, g) || !a.MayClobber(call, g) {
		t.Errorf("call must clobber globals")
	}
	if !a.MayClobber(call, escaped) || !a.MayClobber(call, escapedSlot) {
		t.Errorf("call must clobber escaped alloca/stack slot")
	}
	if a.MayRead(call, private) || a.MayClobber(call, private) {
		t.Errorf("call must not touch unescaped private alloca")
	}
	if a.MayRead(call, slot) || a.MayClobber(call, slot) {
		t.Errorf("call must not touch private spill slot")
	}
	if a.MayRead(UnknownEffect(), private) || a.MayClobber(UnknownEffect(), slot) {
		t.Errorf("unknown clobber must respect private objects")
	}
}

func TestCanForwardAndEliminateStore(t *testing.T) {
	a := NewAnalyzer()
	loc := objLoc(AllocaObject, "a", 0, 4, 4, false)
	store := Access{Kind: Write, Loc: loc, Align: 4}
	load := Access{Kind: Read, Loc: loc, Align: 4}
	if !a.CanForward(store, load) {
		t.Fatalf("same exact non-volatile access should forward")
	}
	if !a.CanEliminateStore(store) {
		t.Fatalf("normal store should be eliminable")
	}
	if a.CanEliminateStore(Access{Kind: Read, Loc: loc}) {
		t.Fatalf("load is not an eliminable store")
	}

	other := objLoc(AllocaObject, "a", 4, 4, 4, false)
	if a.CanForward(store, Access{Kind: Read, Loc: other, Align: 4}) {
		t.Errorf("different offsets must not forward")
	}
	unknownSize := loc
	unknownSize.Size = 0
	if a.CanForward(Access{Kind: Write, Loc: unknownSize}, Access{Kind: Read, Loc: unknownSize}) {
		t.Errorf("unknown-size location must not forward")
	}
	misaligned := objLoc(AllocaObject, "a", 2, 4, 4, false)
	if a.CanForward(Access{Kind: Write, Loc: misaligned, Align: 4}, Access{Kind: Read, Loc: misaligned, Align: 4}) {
		t.Errorf("misaligned access must not forward")
	}
	if a.CanForward(Access{Kind: Write, Loc: loc, Align: 4, Volatile: true}, load) {
		t.Errorf("volatile store must not forward")
	}
	if a.CanForward(store, Access{Kind: Read, Loc: loc, Align: 4, Atomic: true}) {
		t.Errorf("atomic load must not forward")
	}
	if a.CanEliminateStore(Access{Kind: Write, Loc: loc, Align: 4, Volatile: true}) {
		t.Errorf("volatile store must not be eliminated")
	}
	if a.CanEliminateStore(Access{Kind: Write, Loc: loc, Align: 4, Atomic: true}) {
		t.Errorf("atomic store must not be eliminated")
	}
}
