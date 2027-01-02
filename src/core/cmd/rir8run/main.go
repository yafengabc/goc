// Command rir8run decodes and executes an RIR8/V2 bytecode image produced by
// goc -target rir8 -emit-bytecode.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"goc/core/rir8"
)

func main() {
	entry := flag.String("entry", "main", "entry function name")
	maxSteps := flag.Uint64("max-steps", 50_000_000, "maximum executed instructions")
	argsText := flag.String("args", "", "comma-separated integer arguments passed to entry")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: rir8run [flags] <image.rir8>")
		os.Exit(2)
	}
	args := []uint64{}
	if strings.TrimSpace(*argsText) != "" {
		for _, part := range strings.Split(*argsText, ",") {
			part = strings.TrimSpace(part)
			v, err := strconv.ParseUint(part, 0, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "rir8run: bad arg %q: %v\n", part, err)
				os.Exit(2)
			}
			args = append(args, v)
		}
	}
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "rir8run: %v\n", err)
		os.Exit(1)
	}
	img, err := rir8.DecodeImage(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rir8run: %v\n", err)
		os.Exit(1)
	}
	if err := rir8.VerifyImage(img); err != nil {
		fmt.Fprintf(os.Stderr, "rir8run: verify: %v\n", err)
		os.Exit(1)
	}
	vm, err := rir8.NewVM(img, rir8.Options{MaxSteps: *maxSteps})
	if err != nil {
		fmt.Fprintf(os.Stderr, "rir8run: %v\n", err)
		os.Exit(1)
	}
	res, err := vm.Run(*entry, args...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rir8run: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(int32(res.Value))
}
