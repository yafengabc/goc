// Command coregolden runs the goc golden examples through the new
// `-core-x64` backend and diffs stdout against src/expected/<name>.txt.
//
// Usage (the tools directory is its own Go module):
//
//	cd tools && go run ./coregolden
//	cd tools && go run ./coregolden -goc ../bin/goc.exe
//
// Known-unimplemented features (bitint, vla_loop) are reported as SKIP when
// compilation rejects them; if they start compiling they are executed and
// compared like any other case.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var unsupported = map[string]string{
	"bitint": "_BitInt lowering",
}

func main() {
	rootFlag := flag.String("root", "", "repo root (default: auto-detect from cwd)")
	gocFlag := flag.String("goc", "", "path to goc executable (default: <root>/bin/goc.exe)")
	filter := flag.String("run", "", "only run cases whose name contains this substring")
	compileTimeout := flag.Duration("compile-timeout", 20*time.Second, "per-case compile timeout")
	runTimeout := flag.Duration("run-timeout", 5*time.Second, "per-case run timeout")
	flag.Parse()

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "coregolden:", err)
		os.Exit(2)
	}
	goc := *gocFlag
	if goc == "" {
		goc = filepath.Join(root, "bin", "goc.exe")
	}
	if _, err := os.Stat(goc); err != nil {
		fmt.Fprintf(os.Stderr, "coregolden: goc not found at %s (build it with: cd src && go build -tags goc -o ../bin/goc.exe .)\n", goc)
		os.Exit(2)
	}
	tmp, err := os.MkdirTemp("", "goc-core-golden-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "coregolden:", err)
		os.Exit(2)
	}
	defer os.RemoveAll(tmp)

	examplesDir := filepath.Join(root, "src", "examples")
	expectedDir := filepath.Join(root, "src", "expected")
	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "coregolden:", err)
		os.Exit(2)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".c") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".c")
		if *filter != "" && !strings.Contains(name, *filter) {
			continue
		}
		if _, err := os.Stat(filepath.Join(expectedDir, name+".txt")); err != nil {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	pass, fail, skip := 0, 0, 0
	for _, name := range names {
		src := filepath.Join(examplesDir, name+".c")
		exe := filepath.Join(tmp, name+".exe")
		cctx, cancel := context.WithTimeout(context.Background(), *compileTimeout)
		cmd := exec.CommandContext(cctx, goc, "-core-x64", "-o", exe, src)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		cerr := cmd.Run()
		cancel()
		if cerr != nil {
			if reason, ok := unsupported[name]; ok {
				fmt.Printf("SKIP  %-22s (%s)\n", name, reason)
				skip++
				continue
			}
			msg := strings.TrimSpace(stderr.String())
			if i := strings.IndexByte(msg, '\n'); i >= 0 {
				msg = msg[:i]
			}
			if cerr == context.DeadlineExceeded {
				msg = "compile timeout"
			}
			fmt.Printf("FAIL  %-22s compile: %s\n", name, msg)
			fail++
			continue
		}
		rctx, rcancel := context.WithTimeout(context.Background(), *runTimeout)
		runcmd := exec.CommandContext(rctx, exe)
		got, rerr := runcmd.CombinedOutput()
		rcancel()
		want, werr := os.ReadFile(filepath.Join(expectedDir, name+".txt"))
		if werr != nil {
			fmt.Printf("FAIL  %-22s golden: %v\n", name, werr)
			fail++
			continue
		}
		got = bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n"))
		want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
		if rerr != nil || !bytes.Equal(got, want) {
			if rerr == context.DeadlineExceeded {
				fmt.Printf("FAIL  %-22s run: timeout\n", name)
			} else if rerr != nil {
				fmt.Printf("FAIL  %-22s run: %v\n", name, rerr)
			} else {
				fmt.Printf("FAIL  %-22s output differs (got %d bytes, want %d)\n", name, len(got), len(want))
			}
			fail++
			continue
		}
		fmt.Printf("ok    %-22s\n", name)
		pass++
	}
	fmt.Printf("\ncore-x64 golden: pass=%d fail=%d skip=%d\n", pass, fail, skip)
	if fail != 0 {
		os.Exit(1)
	}
}

func resolveRoot(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		return abs, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "src", "examples")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("cannot find repo root (src/examples) from cwd")
		}
		dir = parent
	}
}
