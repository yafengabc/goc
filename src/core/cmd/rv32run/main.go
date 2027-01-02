// Command rv32run interprets the restricted RV32IM assembly emitted by
// goc -emit-riscv-asm and prints the integer return value (a0) of an entry
// function. It is an in-repo, reproducible runtime check for MachineIR output.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"goc/core/riscv"
)

func hostRuntime(buf *bytes.Buffer) map[string]riscv.HostCall {
	host := map[string]riscv.HostCall{}
	host["putchar"] = func(st *riscv.EmuState, args [8]uint32) (uint32, error) {
		b := byte(args[0])
		buf.WriteByte(b)
		return uint32(b), nil
	}
	host["puts"] = func(st *riscv.EmuState, args [8]uint32) (uint32, error) {
		s, err := st.ReadCString(args[0], 4096)
		if err != nil {
			return 0, err
		}
		buf.WriteString(s)
		buf.WriteByte('\n')
		return 0, nil
	}
	host["printf"] = func(st *riscv.EmuState, args [8]uint32) (uint32, error) {
		format, err := st.ReadCString(args[0], 4096)
		if err != nil {
			return 0, err
		}
		argIdx := 1
		nextArg := func() (uint32, error) {
			if argIdx >= len(args) {
				return 0, fmt.Errorf("printf: more than 7 variadic arguments are not supported by the host oracle")
			}
			v := args[argIdx]
			argIdx++
			return v, nil
		}
		for i := 0; i < len(format); i++ {
			c := format[i]
			if c != '%' {
				buf.WriteByte(c)
				continue
			}
			i++
			if i >= len(format) {
				break
			}
			spec := format[i]
			switch spec {
			case '%':
				buf.WriteByte('%')
			case 'c':
				v, err := nextArg()
				if err != nil {
					return 0, err
				}
				buf.WriteByte(byte(v))
			case 's':
				v, err := nextArg()
				if err != nil {
					return 0, err
				}
				s, err := st.ReadCString(v, 4096)
				if err != nil {
					return 0, err
				}
				buf.WriteString(s)
			case 'd':
				v, err := nextArg()
				if err != nil {
					return 0, err
				}
				fmt.Fprintf(buf, "%d", int32(v))
			case 'u':
				v, err := nextArg()
				if err != nil {
					return 0, err
				}
				fmt.Fprintf(buf, "%d", v)
			case 'x':
				v, err := nextArg()
				if err != nil {
					return 0, err
				}
				fmt.Fprintf(buf, "%x", v)
			default:
				buf.WriteByte(spec)
			}
		}
		return 0, nil
	}
	return host
}

func main() {
	entry := flag.String("entry", "main", "entry function label")
	maxSteps := flag.Int("max-steps", 50_000_000, "maximum executed instructions")
	argsText := flag.String("args", "", "comma-separated integer arguments placed in a0..a7")
	hostRuntimeFlag := flag.Bool("host-runtime", false, "intercept printf/puts/putchar and capture guest output")
	resultFile := flag.String("result-file", "", "write the return value to this file instead of stdout (stdout stays guest output)")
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
	var outBuf bytes.Buffer
	opts := riscv.EmuOptions{MaxSteps: *maxSteps}
	if *hostRuntimeFlag {
		opts.Host = hostRuntime(&outBuf)
	}
	res, err := riscv.RunAssemblyWithOptions(string(data), *entry, args, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rv32run: %v\n", err)
		os.Exit(1)
	}
	if outBuf.Len() > 0 {
		os.Stdout.Write(outBuf.Bytes())
	}
	if *resultFile != "" {
		if err := os.WriteFile(*resultFile, []byte(fmt.Sprintf("%d\n", int32(res.Return))), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "rv32run: write result: %v\n", err)
			os.Exit(1)
		}
		return
	}
	fmt.Println(int32(res.Return))
}
