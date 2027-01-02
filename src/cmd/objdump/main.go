// Command objdump prints a deterministic minimal section, symbol and
// relocation dump of PE/COFF or ELF objects produced by goc/gocld.
package main

import (
	"flag"
	"fmt"
	"os"

	"gocld"
)

func main() {
	sections := flag.Bool("sections", false, "print sections")
	symbols := flag.Bool("symbols", false, "print symbols")
	relocs := flag.Bool("relocs", false, "print relocations")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: objdump [-sections] [-symbols] [-relocs] file")
		os.Exit(2)
	}
	opts := gocld.DumpOptions{Sections: *sections, Symbols: *symbols, Relocs: *relocs}
	out, err := gocld.DumpObject(flag.Arg(0), opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "objdump: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(out)
}
