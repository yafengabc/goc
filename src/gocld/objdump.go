package gocld

import (
	"bytes"
	"debug/elf"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

// DumpOptions selects which object-file tables DumpObject prints. When none
// are set, all three are printed.
type DumpOptions struct {
	Sections bool
	Symbols  bool
	Relocs   bool
}

func (o DumpOptions) resolved() DumpOptions {
	if !o.Sections && !o.Symbols && !o.Relocs {
		return DumpOptions{Sections: true, Symbols: true, Relocs: true}
	}
	return o
}

// DumpObject reads path and renders a deterministic minimal section, symbol
// and relocation dump for PE/COFF and ELF32/ELF64 files.
func DumpObject(path string, opts DumpOptions) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return DumpObjectBytes(data, opts)
}

// DumpObjectBytes is DumpObject over in-memory file bytes.
func DumpObjectBytes(data []byte, opts DumpOptions) (string, error) {
	opts = opts.resolved()
	if len(data) >= 4 && data[0] == 0x7f && string(data[1:4]) == "ELF" {
		return dumpELFBytes(data, opts)
	}
	if len(data) >= 2 && data[0] == 'M' && data[1] == 'Z' {
		return dumpPEBytes(data, opts)
	}
	// COFF relocatable objects start with a 2-byte machine field.
	if len(data) >= 20 {
		machine := binary.LittleEndian.Uint16(data)
		if machine == 0x8664 || machine == 0x14c || machine == 0xaa64 {
			return dumpPEBytes(data, opts)
		}
	}
	return "", fmt.Errorf("unsupported object format")
}

func dumpPEBytes(data []byte, opts DumpOptions) (string, error) {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("parse PE/COFF: %w", err)
	}
	var b strings.Builder
	kind := "coff"
	if f.OptionalHeader != nil {
		kind = "pe"
	}
	fmt.Fprintf(&b, "format: %s machine=%#x characteristics=%#x\n", kind, f.Machine, f.FileHeader.Characteristics)
	if opts.Sections {
		b.WriteString("sections:\n")
		for i, s := range f.Sections {
			h := s.SectionHeader
			fmt.Fprintf(&b, "  [%2d] %-8s vaddr=%#x off=%#x size=%#x vsize=%#x chars=%#x reloc_off=%#x reloc_count=%d\n",
				i, s.Name, h.VirtualAddress, h.Offset, h.Size, h.VirtualSize, h.Characteristics,
				h.PointerToRelocations, h.NumberOfRelocations)
		}
	}
	syms, symErr := coffSymTable(data)
	if symErr != nil && opts.Symbols {
		return "", symErr
	}
	if opts.Symbols {
		b.WriteString("symbols:\n")
		if len(syms) == 0 {
			b.WriteString("  (none)\n")
		}
		for _, s := range syms {
			fmt.Fprintf(&b, "  [%4d] %-24s value=%#x sec=%d type=%#x storage=%d aux=%d\n",
				s.index, s.name, s.value, s.section, s.typ, s.storage, s.naux)
		}
	}
	if opts.Relocs {
		b.WriteString("relocations:\n")
		names := make(map[int]string, len(syms))
		for _, s := range syms {
			names[s.index] = s.name
		}
		wrote := false
		for _, s := range f.Sections {
			h := s.SectionHeader
			n := int(h.NumberOfRelocations)
			if n == 0 {
				continue
			}
			off := int(h.PointerToRelocations)
			if off < 0 || n < 0 || off+n*10 > len(data) {
				return "", fmt.Errorf("section %s: relocation table out of range", s.Name)
			}
			wrote = true
			for i := 0; i < n; i++ {
				rec := data[off+i*10 : off+(i+1)*10]
				vaddr := binary.LittleEndian.Uint32(rec[0:4])
				idx := int(binary.LittleEndian.Uint32(rec[4:8]))
				typ := binary.LittleEndian.Uint16(rec[8:10])
				name := names[idx]
				if name == "" {
					name = "<null>"
				}
				fmt.Fprintf(&b, "  %s+%#x type=%#x sym=%s[%d]\n", s.Name, vaddr, typ, name, idx)
			}
		}
		if !wrote {
			b.WriteString("  (none)\n")
		}
	}
	return b.String(), nil
}

type dumpCoffSym struct {
	index   int
	name    string
	value   uint32
	section int16
	typ     uint16
	storage uint8
	naux    uint8
}

func coffSymTable(data []byte) ([]dumpCoffSym, error) {
	coffOff := 0
	if len(data) >= 0x40 && data[0] == 'M' && data[1] == 'Z' {
		coffOff = int(binary.LittleEndian.Uint32(data[0x3c:])) + 4
	}
	if coffOff < 0 || coffOff+20 > len(data) {
		return nil, fmt.Errorf("COFF header out of range")
	}
	symOff := int(binary.LittleEndian.Uint32(data[coffOff+8:]))
	numSym := int(binary.LittleEndian.Uint32(data[coffOff+12:]))
	if numSym == 0 {
		return nil, nil
	}
	if symOff < 0 || symOff+numSym*18 > len(data) {
		return nil, fmt.Errorf("COFF symbol table out of range")
	}
	strOff := symOff + numSym*18
	var out []dumpCoffSym
	for i := 0; i < numSym; {
		rec := data[symOff+i*18 : symOff+(i+1)*18]
		name := ""
		if binary.LittleEndian.Uint32(rec[0:4]) == 0 {
			off := int(binary.LittleEndian.Uint32(rec[4:8]))
			if strOff+off < len(data) {
				name = cstring(data[strOff+off:])
			}
		} else {
			name = cstring(rec[0:8])
		}
		naux := int(rec[17])
		out = append(out, dumpCoffSym{
			index: i, name: name, value: binary.LittleEndian.Uint32(rec[8:12]),
			section: int16(binary.LittleEndian.Uint16(rec[12:14])),
			typ:     binary.LittleEndian.Uint16(rec[14:16]), storage: rec[16], naux: rec[17],
		})
		if naux < 0 || i+1+naux > numSym {
			return nil, fmt.Errorf("COFF symbol %d has bad aux count %d", i, naux)
		}
		i += 1 + naux
	}
	return out, nil
}

func cstring(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

func dumpELFBytes(data []byte, opts DumpOptions) (string, error) {
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("parse ELF: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "format: elf class=%s type=%s machine=%s entry=%#x\n",
		f.Class, f.Type, f.Machine, f.Entry)
	if opts.Sections {
		b.WriteString("sections:\n")
		for i, s := range f.Sections {
			fmt.Fprintf(&b, "  [%2d] %-16s type=%-12s addr=%#x off=%#x size=%#x flags=%s link=%d info=%d entsize=%d\n",
				i, s.Name, s.Type, s.Addr, s.Offset, s.Size, s.Flags, s.Link, s.Info, s.Entsize)
		}
	}
	var syms []elf.Symbol
	var dynSyms []elf.Symbol
	if opts.Symbols || opts.Relocs {
		syms, _ = f.Symbols()
		dynSyms, _ = f.DynamicSymbols()
	}
	if opts.Symbols {
		writeELFSymbols(&b, "symbols:", syms)
		writeELFSymbols(&b, "dynamic symbols:", dynSyms)
	}
	if opts.Relocs {
		b.WriteString("relocations:\n")
		wrote := false
		for _, s := range f.Sections {
			if s.Type != elf.SHT_RELA && s.Type != elf.SHT_REL {
				continue
			}
			table := syms
			if s.Link < uint32(len(f.Sections)) && f.Sections[s.Link].Type == elf.SHT_DYNSYM {
				table = dynSyms
			}
			secData, err := s.Data()
			if err != nil {
				return "", fmt.Errorf("read %s: %w", s.Name, err)
			}
			relocs, err := decodeELFRelocs(f, s, secData, table)
			if err != nil {
				return "", err
			}
			if len(relocs) == 0 {
				continue
			}
			wrote = true
			for _, r := range relocs {
				fmt.Fprintf(&b, "  %s+%#x type=%d sym=%s[%d]", s.Name, r.off, r.typ, r.sym, r.symIdx)
				if r.hasAddend {
					fmt.Fprintf(&b, " addend=%d", r.addend)
				}
				b.WriteByte('\n')
			}
		}
		if !wrote {
			b.WriteString("  (none)\n")
		}
	}
	return b.String(), nil
}

func writeELFSymbols(b *strings.Builder, title string, syms []elf.Symbol) {
	b.WriteString(title + "\n")
	if len(syms) == 0 {
		b.WriteString("  (none)\n")
		return
	}
	for i, s := range syms {
		fmt.Fprintf(b, "  [%3d] %-24s value=%#x size=%d bind=%d type=%d shndx=%d\n",
			i, s.Name, s.Value, s.Size, s.Info>>4, s.Info&0xf, s.Section)
	}
}

type dumpReloc struct {
	off       uint64
	typ       uint32
	symIdx    int
	sym       string
	addend    int64
	hasAddend bool
}

func decodeELFRelocs(f *elf.File, sec *elf.Section, data []byte, syms []elf.Symbol) ([]dumpReloc, error) {
	bo := f.ByteOrder
	class64 := f.Class == elf.ELFCLASS64
	rela := sec.Type == elf.SHT_RELA
	entSize := int(sec.Entsize)
	if entSize == 0 {
		if class64 && rela {
			entSize = 24
		} else if class64 {
			entSize = 16
		} else if rela {
			entSize = 12
		} else {
			entSize = 8
		}
	}
	if entSize <= 0 || len(data)%entSize != 0 {
		return nil, fmt.Errorf("section %s: bad relocation entry size %d for %d bytes", sec.Name, entSize, len(data))
	}
	var out []dumpReloc
	for off := 0; off < len(data); off += entSize {
		rec := data[off : off+entSize]
		var r dumpReloc
		if class64 {
			r.off = bo.Uint64(rec[0:8])
			info := bo.Uint64(rec[8:16])
			r.typ = uint32(info & 0xffffffff)
			r.symIdx = int(info >> 32)
			if rela && len(rec) >= 24 {
				r.addend = int64(bo.Uint64(rec[16:24]))
				r.hasAddend = true
			}
		} else {
			r.off = uint64(bo.Uint32(rec[0:4]))
			info := bo.Uint32(rec[4:8])
			r.typ = info & 0xff
			r.symIdx = int(info >> 8)
			if rela && len(rec) >= 12 {
				r.addend = int64(int32(bo.Uint32(rec[8:12])))
				r.hasAddend = true
			}
		}
		r.sym = "<null>"
		if r.symIdx >= 0 && r.symIdx < len(syms) && syms[r.symIdx].Name != "" {
			r.sym = syms[r.symIdx].Name
		}
		out = append(out, r)
	}
	return out, nil
}
