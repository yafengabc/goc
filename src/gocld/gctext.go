package gocld

import (
	"fmt"
	"sort"
	"strings"
)

// textChunk is one top-level function's byte range inside the merged .text.
// A chunk carries no ownership information: its symbols still live in
// Image.Syms and its outgoing references still live in Image.Fixups, which is
// all the reachability pass below needs. Bytes outside any chunk (the entry
// stub, __chkstk, import thunks) are always kept.
type textChunk struct {
	start int
	end   int
}

// coffTextFuncStarts returns the distinct function starts in one COFF .text
// section. goa's local labels are qualified ("func.Lblock") or start with
// ".L"; inline assembly labels are also qualified ("func.next_arg"). The
// section symbol itself is skipped by isSectionSymbol. Top-level function and
// static helper symbols generated from C identifiers never contain a dot, so
// anything with a dot is a local label belonging to the preceding function.
func coffTextFuncStarts(o *coffObj, si, size int) []int {
	if size <= 0 {
		return nil
	}
	seen := map[int]bool{}
	for _, s := range o.syms {
		if s.name == "" || int(s.secNum) != si || s.class == scnClassFile {
			continue
		}
		if o.isSectionSymbol(s) || strings.Contains(s.name, ".") {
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

func appendTextChunks(img *Image, base, size int, starts []int) {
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
		img.textChunks = append(img.textChunks, textChunk{start: base + s, end: base + e})
	}
}

// gcText drops unreferenced and duplicate function chunks from .text before
// layout. A chunk is live if it is the entry point, reachable from a fixup in
// a non-chunk region (the entry stub, .rdata function pointers, jump tables,
// unwind tables), or transitively reachable through relocations from another
// live chunk. Duplicate inlined goclib copies lost their symbol definition
// during ingest, so nothing points at them and their private helpers become
// unreachable too; this is where their bytes actually disappear.
func (img *Image) gcText() error {
	if len(img.textChunks) == 0 || img.Entry == "" {
		return nil
	}
	text := sectionByName(img, ".text")
	if text == nil {
		img.textChunks = nil
		return nil
	}
	textIdx := sectionIndexOf(img, text)
	oldData := text.Data
	oldLen := len(oldData)
	if oldLen == 0 {
		img.textChunks = nil
		return nil
	}

	chunks := append([]textChunk(nil), img.textChunks...)
	sort.Slice(chunks, func(i, j int) bool {
		if chunks[i].start == chunks[j].start {
			return chunks[i].end < chunks[j].end
		}
		return chunks[i].start < chunks[j].start
	})
	for i, c := range chunks {
		if c.start < 0 || c.end > oldLen || c.start >= c.end {
			// Malformed metadata must never corrupt a link; leave .text alone.
			img.textChunks = nil
			return nil
		}
		if i > 0 && c.start < chunks[i-1].end {
			img.textChunks = nil
			return nil
		}
	}

	chunkAt := func(off int) int {
		if off < 0 || off >= oldLen {
			return -1
		}
		i := sort.Search(len(chunks), func(i int) bool { return chunks[i].end > off })
		if i < len(chunks) && chunks[i].start <= off {
			return i
		}
		return -1
	}

	// Build chunk -> chunk edges plus roots from fixups outside function chunks.
	adj := make([][]int, len(chunks))
	var roots []int
	addTarget := func(src int, name string, addend int) {
		if name == "" {
			return
		}
		loc, ok := img.Syms[name]
		if !ok || loc.Sect != textIdx {
			return
		}
		oldTarget := loc.Off + addend
		tc := chunkAt(oldTarget)
		if tc < 0 {
			return
		}
		if src < 0 {
			roots = append(roots, tc)
		} else {
			adj[src] = append(adj[src], tc)
		}
	}
	for _, f := range img.Fixups {
		src := -1
		if f.Sect == textIdx {
			src = chunkAt(f.Off)
		}
		addTarget(src, f.Sym, f.Addend)
		addTarget(src, f.Sym2, 0)
	}
	if loc, ok := img.Syms[img.Entry]; ok && loc.Sect == textIdx {
		if c := chunkAt(loc.Off); c >= 0 {
			roots = append(roots, c)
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

	// Rebuild .text from kept chunks and all fixed regions, in original order.
	oldToNew := make([]int, oldLen)
	for i := range oldToNew {
		oldToNew[i] = -1
	}
	newData := make([]byte, 0, oldLen)
	appendKeep := func(a, b int) {
		if b <= a {
			return
		}
		ns := len(newData)
		newData = append(newData, oldData[a:b]...)
		for k := a; k < b; k++ {
			oldToNew[k] = ns + (k - a)
		}
	}
	pos := 0
	for i, c := range chunks {
		if c.start > pos {
			appendKeep(pos, c.start)
		}
		if live[i] {
			appendKeep(c.start, c.end)
		}
		pos = c.end
	}
	if pos < oldLen {
		appendKeep(pos, oldLen)
	}
	newLen := len(newData)
	if newLen == oldLen {
		img.textChunks = nil
		return nil
	}

	mapOff := func(old int) (int, bool) {
		if old == oldLen {
			return newLen, true
		}
		if old < 0 || old >= oldLen {
			return 0, false
		}
		n := oldToNew[old]
		if n < 0 {
			return 0, false
		}
		return n, true
	}

	// Rewrite fixups before mutating Syms. A target whose relative offset to
	// its symbol is preserved can keep naming that symbol; a section-relative
	// reference (target = section base + addend) or one whose symbol sits in a
	// dropped chunk is redirected to a synthetic anchor at the exact mapped
	// offset.
	anchors := map[int]string{}
	anchorUsed := map[string]bool{}
	anchorFor := func(off int) string {
		if k, ok := anchors[off]; ok {
			return k
		}
		base := fmt.Sprintf("__gclink_anchor_%x", off)
		k := base
		for n := 1; ; n++ {
			_, exists := img.Syms[k]
			if !exists && !anchorUsed[k] {
				break
			}
			k = fmt.Sprintf("%s_%d", base, n)
		}
		anchors[off] = k
		anchorUsed[k] = true
		return k
	}
	rewriteTarget := func(name string, addend int, isSym2 bool) (string, int, error) {
		if name == "" {
			return name, addend, nil
		}
		loc, ok := img.Syms[name]
		if !ok || loc.Sect != textIdx {
			return name, addend, nil
		}
		oldTarget := loc.Off
		if !isSym2 {
			oldTarget += addend
		}
		newTarget, ok := mapOff(oldTarget)
		if !ok {
			return "", 0, fmt.Errorf("gocld: retained relocation references dropped .text offset 0x%x (%s)", oldTarget, name)
		}
		newBase, baseOK := mapOff(loc.Off)
		preserved := baseOK && newTarget-newBase == oldTarget-loc.Off
		if preserved {
			return name, addend, nil
		}
		k := anchorFor(newTarget)
		if isSym2 {
			return k, addend, nil
		}
		return k, 0, nil
	}

	newFixups := make([]Fixup, 0, len(img.Fixups))
	for _, f := range img.Fixups {
		if f.Sect == textIdx {
			if f.Off < 0 || f.Off >= oldLen {
				continue
			}
			n, ok := mapOff(f.Off)
			if !ok {
				continue // the fixup site itself is in a dropped function
			}
			f.Off = n
		}
		sym, addend, err := rewriteTarget(f.Sym, f.Addend, false)
		if err != nil {
			return err
		}
		f.Sym = sym
		f.Addend = addend
		if f.Sym2 != "" {
			sym2, _, err := rewriteTarget(f.Sym2, 0, true)
			if err != nil {
				return err
			}
			f.Sym2 = sym2
		}
		newFixups = append(newFixups, f)
	}

	newSyms := make(map[string]SymLoc, len(img.Syms)+len(anchors))
	for name, loc := range img.Syms {
		if loc.Sect == textIdx {
			n, ok := mapOff(loc.Off)
			if !ok {
				continue // symbol defined inside a dropped function chunk
			}
			loc.Off = n
		}
		newSyms[name] = loc
	}
	for off, key := range anchors {
		newSyms[key] = SymLoc{Sect: textIdx, Off: off}
	}
	img.Syms = newSyms
	img.Fixups = newFixups

	// Keep unwind records consistent if the image carries any (COFF objects
	// normally do not; goa's own entry frame may).
	if len(img.UWRecs) > 0 {
		kept := img.UWRecs[:0]
		for _, r := range img.UWRecs {
			if r.Sect != textIdx {
				kept = append(kept, r)
				continue
			}
			ns, ok := mapOff(r.Start)
			if !ok {
				continue
			}
			ne := ns
			if r.End > r.Start {
				if e, ok := mapOff(r.End - 1); ok {
					ne = e + 1
				}
			}
			r.Start = ns
			r.End = ne
			kept = append(kept, r)
		}
		img.UWRecs = kept
	}

	text.Data = newData
	text.VSize = newLen
	img.textChunks = nil
	return nil
}
