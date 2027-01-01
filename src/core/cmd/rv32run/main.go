// Command rv32run interprets the restricted RV32IM assembly emitted by
// goc -emit-riscv-asm and prints the integer return value (a0) of an entry
// function. It is an in-repo, reproducible runtime check for MachineIR output.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"goc/core/riscv"
)

func main() {
	entry := flag.String("entry", "main", "entry function label")
	maxSteps := flag.Int("max-steps", 50_000_000, "maximum executed instructions")
	argsText := flag.String("args", "", "comma-separated integer arguments placed in a0..a7")
	flag.Parse()

	args := []uint32{}
	if strings.TrimSpace(*argsText) != "" {
		for _, part := range strings.Split(*argsText, ",") {
			part = strings.TrimSpace(part)
			v, err := strconv.ParseInt(part, 0, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "rv32run: bad arg %q: %v\n", part, err)
				os.Exit(2)
			}
			args = append(args, uint32(v))
		}
	}
	inputs := flag.Args()
	var data []byte
	var err error
	if len(inputs) == 0 || inputs[0] == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(inputs[0])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "rv32run: %v\n", err)
		os.Exit(1)
	}
	res, err := riscv.RunAssembly(string(data), *entry, args, *maxSteps)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rv32run: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(int32(res))
}
