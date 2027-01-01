package gocld

import (
	"fmt"
	"sort"
	"strings"
)

// dataChunk is one top-level data item's byte range inside a merged .rdata or
// .data section. Only top-level COFF symbols delimit chunks (block/local labels
// containing ".L" are skipped): an array's interior labels must not split the
// array, or dropping an unreferenced half could delete bytes reached through a
// pointer plus a runtime index. Bytes outside chunks are alignment padding or
// data from objects that carry no symbols for the section, and are always kept.
type dataChunk struct {
	sect  int
	start int
	end   int
}

// coffDataChunkStarts returns the distinct top-level item starts in one COFF
// .rdata/.data section. Section symbols and local labels are excluded for the
// reason in dataChunk's comment.
func coffDataChunkStarts(o *coffObj, si, size int) []int {
	if size <= 0 {
		return nil
	}
	seen := map[int]bool{}
	for _, s := range o.syms {
		if s.name == "" || int(s.secNum) != si || s.class == scnClassFile {
			continue
		}
		if o.isSectionSymbol(s) || strings.Contains(s.name, ".L") {
			continue
		}
		off := int(s.value)
		if off < 0 || off >= size {
			continue
		}
		seen[off] = true
	}
	out := make([]int, 0, len(seen))
	for off := range seen {
		out = append(out, off)
	}
	sort.Ints(out)
	return out
}

func appendDataChunks(img *Image, sect, base, size int, starts []int) {
	if len(starts) == 0 || size <= 0 {
		return
	}
	for i, s := range starts {
		e := size
		if i+1 < len(starts) {
			e = starts[i+1]
		}
		if s < 0 || e > size || s >= e {
			continue
		}
		img.dataChunks = append(img.dataChunks, dataChunk{
			sect: sect, start: base + s, end: base + e,
		})
	}
}

type gcDataPlan struct {
	sect     int
	old      []byte
	newData  []byte
	chunkIDs []int
	oldToNew []int
	changed  bool
}

func mapDataPlanOff(p *gcDataPlan, old int) (int, bool) {
	if old == len(p.old) {
		return len(p.newData), true
	}
	if old < 0 || old >= len(p.old) {
		return 0, false
	}
	n := p.oldToNew[old]
	if n < 0 {
		return 0, false
	}
	return n, true
}

func dataAlignmentAt(off int) int {
	if off <= 0 {
		return 1
	}
	a := off & -off
	if a > 16 {
		a = 16
	}
	return a
}

// gcData drops unreferenced and duplicate top-level data chunks from .rdata
// and .data after gcText has removed dead code. It runs before layout:
//
//   - A chunk is live if a fixup in surviving code or another fixed region
//     references it, if it is transitively referenced by a live data chunk's
//     own relocations (global function/data pointers, jump-table bases), or if
//     it is a linker-header special such as G_goc_tls_index.
//   - Duplicate inlined goclib data lost its symbol definition during ingest
//     (isCLibSymbol), so only the first copy is named by Image.Syms; nothing
//     can mark the second copy live and its bytes disappear here.
//   - Kept chunks preserve the power-of-two alignment of their original offset
//     (capped at 16 bytes, matching the PE writer's .data base alignment) so
//     aligned SSE constants stay aligned after compaction.
func (img *Image) gcData() error {
	raw := img.dataChunks
	img.dataChunks = nil
	if len(raw) == 0 || img.Entry == "" {
		return nil
	}

	bySect := map[int][]dataChunk{}
	for _, c := range raw {
		if c.sect < 0 || c.sect >= len(img.Sections) {
			return nil
		}
		sec := img.Sections[c.sect]
		if sec == nil || sec.Bss || len(sec.Data) == 0 {
			return nil
		}
		if c.start < 0 || c.end > len(sec.Data) || c.start >= c.end {
			return nil
		}
		bySect[c.sect] = append(bySect[c.sect], c)
	}

	sects := make([]int, 0, len(bySect))
	for si := range bySect {
		sects = append(sects, si)
	}
	sort.Ints(sects)

	var chunks []dataChunk
	plans := map[int]*gcDataPlan{}
	for _, si := range sects {
		cs := bySect[si]
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].start == cs[j].start {
				return cs[i].end < cs[j].end
			}
			return cs[i].start < cs[j].start
		})
		plan := &gcDataPlan{sect: si, old: img.Sections[si].Data}
		plan.oldToNew = make([]int, len(plan.old))
		for k := range plan.oldToNew {
			plan.oldToNew[k] = -1
		}
		for i, c := range cs {
			if i > 0 && c.start < cs[i-1].end {
				// Overlapping ownership metadata is a bug; leave the image alone.
				return nil
			}
			id := len(chunks)
			chunks = append(chunks, c)
			plan.chunkIDs = append(plan.chunkIDs, id)
		}
		plans[si] = plan
	}

	chunkAt := func(sect, off int) int {
		plan := plans[sect]
		if plan == nil || off < 0 || off >= len(plan.old) {
			return -1
		}
		ids := plan.chunkIDs
		i := sort.Search(len(ids), func(i int) bool {
			return chunks[ids[i]].end > off
		})
		if i < len(ids) && chunks[ids[i]].start <= off {
			return ids[i]
		}
		return -1
	}

	adj := make([][]int, len(chunks))
	var roots []int
	addEdge := func(src, tc int) {
		if tc < 0 {
			return
		}
		if src < 0 {
			roots = append(roots, tc)
		} else {
			adj[src] = append(adj[src], tc)
		}
	}
	addRef := func(src int, name string, addend int, isSym2, isAbs bool) {
		if name == "" {
			return
		}
		loc, ok := img.Syms[name]
		if !ok || plans[loc.Sect] == nil {
			return
		}
		plan := plans[loc.Sect]
		markSectionRange := func(start, end int) {
			if end <= start {
				end = start + 1
			}
			ids := plan.chunkIDs
			i := sort.Search(len(ids), func(i int) bool {
				return chunks[ids[i]].end > start
			})
			for ; i < len(ids); i++ {
				c := chunks[ids[i]]
				if c.start >= end {
					break
				}
				addEdge(src, ids[i])
			}
		}
		if isSym2 {
			addEdge(src, chunkAt(loc.Sect, loc.Off))
			return
		}
		if strings.HasPrefix(name, "__secbase_") {
			// A section-relative reference carries the intended offset minus
			// any instruction trailer (e.g. movl $imm32, sym(%rip) stores A=-
			// 4). Cover the whole possible [target, target+8) window; the
			// exact byte is recovered when rewriting.
			start := loc.Off + addend
			if start < loc.Off {
				start = loc.Off
			}
			markSectionRange(start, start+9)
			return
		}
		// A normal data symbol is owned by its own top-level chunk. Mark that
		// chunk directly; a trailer in the relocation addend must never make
		// the chunk just before the symbol look referenced (that would keep
		// unrelated dead globals alive). If the access lands within the same
		// chunk, that chunk alone is enough; only mark a target window
		// elsewhere when the addend points out of the symbol's own chunk.
		baseChunk := chunkAt(loc.Sect, loc.Off)
		addEdge(src, baseChunk)
		if isAbs {
			oldTarget := loc.Off + addend
			if oldTarget >= 0 && oldTarget < len(plan.old) {
				addEdge(src, chunkAt(loc.Sect, oldTarget))
			}
			return
		}
		if baseChunk >= 0 {
			base := chunks[baseChunk]
			for t := 0; t <= 8; t++ {
				abs := loc.Off + addend + t
				if abs >= base.start && abs < base.end {
					return
				}
			}
		}
		start := loc.Off + addend
		if start < loc.Off {
			start = loc.Off
		}
		end := loc.Off + addend + 9
		if end <= start {
			end = start + 1
		}
		markSectionRange(start, end)
	}

	for _, f := range img.Fixups {
		src := -1
		if plans[f.Sect] != nil {
			src = chunkAt(f.Sect, f.Off)
		}
		addRef(src, f.Sym, f.Addend, false, f.Absolute)
		addRef(src, f.Sym2, 0, true, false)
	}
	// BuildPE reads this symbol directly when emitting the TLS directory, even
	// if no relocation mentions it.
	if loc, ok := img.Syms["G_goc_tls_index"]; ok {
		if tc := chunkAt(loc.Sect, loc.Off); tc >= 0 {
			roots = append(roots, tc)
		}
	}

	live := make([]bool, len(chunks))
	queue := make([]int, 0, len(chunks))
	for _, c := range roots {
		if c >= 0 && c < len(chunks) && !live[c] {
			live[c] = true
			queue = append(queue, c)
		}
	}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		for _, t := range adj[c] {
			if t >= 0 && t < len(chunks) && !live[t] {
				live[t] = true
				queue = append(queue, t)
			}
		}
	}

	changed := map[int]bool{}
	for _, si := range sects {
		plan := plans[si]
		allLive := true
		for _, id := range plan.chunkIDs {
			if !live[id] {
				allLive = false
				break
			}
		}
		if allLive {
			continue
		}
		plan.changed = true
		changed[si] = true

		old := plan.old
		newData := make([]byte, 0, len(old))
		appendKeep := func(a, b int) {
			if b <= a {
				return
			}
			if al := dataAlignmentAt(a); al > 1 {
				if pad := (al - len(newData)%al) % al; pad > 0 {
					newData = append(newData, make([]byte, pad)...)
				}
			}
			ns := len(newData)
			newData = append(newData, old[a:b]...)
			for k := a; k < b; k++ {
				plan.oldToNew[k] = ns + (k - a)
			}
		}
		pos := 0
		for _, id := range plan.chunkIDs {
			c := chunks[id]
			if c.start > pos {
				appendKeep(pos, c.start)
			}
			if live[id] {
				appendKeep(c.start, c.end)
			}
			pos = c.end
		}
		if pos < len(old) {
			appendKeep(pos, len(old))
		}
		plan.newData = newData
	}
	if len(changed) == 0 {
		return nil
	}

	type anchorKey struct {
		sect int
		off  int
	}
	symAt := map[anchorKey]bool{}
	for _, loc := range img.Syms {
		symAt[anchorKey{sect: loc.Sect, off: loc.Off}] = true
	}
	chunkStartAt := map[anchorKey]bool{}
	for _, c := range chunks {
		chunkStartAt[anchorKey{sect: c.sect, off: c.start}] = true
	}
	anchors := map[anchorKey]string{}
	anchorUsed := map[string]bool{}
	anchorFor := func(sect, off int) string {
		key := anchorKey{sect: sect, off: off}
		if k, ok := anchors[key]; ok {
			return k
		}
		base := fmt.Sprintf("__gclink_danchor_%d_%x", sect, off)
		k := base
		for n := 1; ; n++ {
			_, exists := img.Syms[k]
			if !exists && !anchorUsed[k] {
				break
			}
			k = fmt.Sprintf("%s_%d", base, n)
		}
		anchors[key] = k
		anchorUsed[k] = true
		return k
	}
	rewriteTarget := func(name string, addend int, isSym2, isAbs bool) (string, int, error) {
		if name == "" {
			return name, addend, nil
		}
		loc, ok := img.Syms[name]
		if !ok || !changed[loc.Sect] {
			return name, addend, nil
		}
		plan := plans[loc.Sect]
		secName := "?"
		if loc.Sect >= 0 && loc.Sect < len(img.Sections) {
			secName = img.Sections[loc.Sect].Name
		}
		dropErr := func(off int) error {
			return fmt.Errorf("gocld: retained relocation references dropped %s offset 0x%x (%s)", secName, off, name)
		}
		if isSym2 {
			if _, ok := mapDataPlanOff(plan, loc.Off); ok {
				return name, addend, nil
			}
			return "", 0, dropErr(loc.Off)
		}
		isSecBase := strings.HasPrefix(name, "__secbase_")
		if !isSecBase {
			newBase, ok := mapDataPlanOff(plan, loc.Off)
			if !ok {
				return "", 0, dropErr(loc.Off)
			}
			if isAbs {
				oldTarget := loc.Off + addend
				newTarget, ok := mapDataPlanOff(plan, oldTarget)
				if !ok {
					return "", 0, dropErr(oldTarget)
				}
				if newTarget-newBase == addend {
					return name, addend, nil
				}
				return anchorFor(loc.Sect, newTarget), 0, nil
			}
			// For a normal symbol, the accessed byte usually lies inside the
			// symbol's own top-level chunk. A REL32 addend encodes the member
			// offset MINUS the instruction trailer (imm32 after the disp32), so
			// accept the symbol when any trailer 0..8 places the target in the
			// same kept chunk. Keeping the original symbol then keeps the exact
			// runtime address without touching the trailer convention.
			if cid := chunkAt(loc.Sect, loc.Off); cid >= 0 {
				c := chunks[cid]
				for t := 0; t <= 8; t++ {
					abs := loc.Off + addend + t
					if abs >= loc.Off && abs >= c.start && abs < c.end {
						return name, addend, nil
					}
				}
			} else {
				// Symbol in fixed padding: preserve if the whole possible
				// target window maps affinely relative to the symbol base.
				startOff := addend
				if startOff < 0 {
					startOff = 0
				}
				endOff := addend + 9
				if endOff <= startOff {
					endOff = startOff + 1
				}
				okAffine := true
				for off := loc.Off + startOff; off < loc.Off+endOff; off++ {
					m, ok := mapDataPlanOff(plan, off)
					if !ok || m-newBase != off-loc.Off {
						okAffine = false
						break
					}
				}
				if okAffine {
					return name, addend, nil
				}
			}
		}
		// Section-relative references and normal symbols whose target lies in
		// another chunk need an explicit anchor at the target address. The
		// addend is offset - trailer; try the whole trailer window.
		oldTarget := loc.Off + addend
		if isAbs {
			newTarget, ok := mapDataPlanOff(plan, oldTarget)
			if !ok {
				return "", 0, dropErr(oldTarget)
			}
			return anchorFor(loc.Sect, newTarget), 0, nil
		}
		// If the whole 9-byte trailer window maps affinely, anchoring at
		// oldTarget with addend 0 lets the CPU's trailer addend land on the
		// mapped target, whatever the trailer length is.
		if m0, ok0 := mapDataPlanOff(plan, oldTarget); ok0 {
			if m8, ok8 := mapDataPlanOff(plan, oldTarget+8); ok8 && m8-m0 == 8 {
				return anchorFor(loc.Sect, m0), 0, nil
			}
		}
		// Otherwise the trailer bytes were compacted away. Find the actual
		// target among symbol starts / chunk boundaries inside the window and
		// subtract the inferred trailer from the fixup addend.
		for t := 0; t <= 8; t++ {
			oldOff := oldTarget + t
			if oldOff < 0 || oldOff >= len(plan.old) {
				continue
			}
			m, ok := mapDataPlanOff(plan, oldOff)
			if !ok {
				continue
			}
			key := anchorKey{sect: loc.Sect, off: oldOff}
			if symAt[key] || chunkStartAt[key] {
				return anchorFor(loc.Sect, m), -t, nil
			}
		}
		return "", 0, dropErr(oldTarget)
	}

	newFixups := make([]Fixup, 0, len(img.Fixups))
	for _, f := range img.Fixups {
		if changed[f.Sect] {
			n, ok := mapDataPlanOff(plans[f.Sect], f.Off)
			if !ok {
				continue // the fixup site itself is in a dropped data chunk
			}
			f.Off = n
		}
		sym, addend, err := rewriteTarget(f.Sym, f.Addend, false, f.Absolute)
		if err != nil {
			// Never corrupt an image over a relocation shape we cannot remap
			// safely: image sections/symbols/fixups have not been mutated yet,
			// so leaving data uncompacted is always valid.
			return nil
		}
		f.Sym = sym
		f.Addend = addend
		if f.Sym2 != "" {
			sym2, _, err := rewriteTarget(f.Sym2, 0, true, false)
			if err != nil {
				return nil
			}
			f.Sym2 = sym2
		}
		newFixups = append(newFixups, f)
	}

	newSyms := make(map[string]SymLoc, len(img.Syms)+len(anchors))
	for name, loc := range img.Syms {
		if changed[loc.Sect] {
			n, ok := mapDataPlanOff(plans[loc.Sect], loc.Off)
			if !ok {
				continue // symbol defined inside a dropped data chunk
			}
			loc.Off = n
		}
		newSyms[name] = loc
	}
	for key, name := range anchors {
		newSyms[name] = SymLoc{Sect: key.sect, Off: key.off}
	}
	img.Syms = newSyms
	img.Fixups = newFixups

	for _, si := range sects {
		plan := plans[si]
		if !plan.changed {
			continue
		}
		sec := img.Sections[si]
		sec.Data = plan.newData
		sec.VSize = len(plan.newData)
	}
	return nil
}
