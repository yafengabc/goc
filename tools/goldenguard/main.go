// Command goldenguard snapshots deterministic compiler output (Core IR, MIR,
// assembly, disassembly or stats) and supports generate, check and unified
// diff modes. It is intentionally language-agnostic: the command after "--"
// writes the text to stdout.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	golden := flag.String("golden", "", "path to the golden text file")
	update := flag.Bool("update", false, "write/update the golden file from command stdout")
	showDiff := flag.Bool("diff", true, "print a unified diff when the output differs")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: goldenguard -golden <file> [-update] [-diff=true|false] -- <command> [args...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *golden == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	got, err := runCapture(flag.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "goldenguard: %v\n", err)
		os.Exit(2)
	}
	got = normalizeOutput(got)
	path := *golden
	if *update {
		if err := writeFile(path, got); err != nil {
			fmt.Fprintf(os.Stderr, "goldenguard: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("updated %s (%d bytes)\n", path, len(got))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "goldenguard: golden %s does not exist (run with -update to create it)\n", path)
		} else {
			fmt.Fprintf(os.Stderr, "goldenguard: %v\n", err)
		}
		os.Exit(2)
	}
	want = normalizeOutput(want)
	if bytes.Equal(want, got) {
		fmt.Printf("golden ok: %s\n", path)
		return
	}
	fmt.Fprintf(os.Stderr, "goldenguard: mismatch: %s\n", path)
	if *showDiff {
		os.Stderr.WriteString(unifiedDiff(path, want, got))
	}
	os.Exit(1)
}

func runCapture(args []string) ([]byte, error) {
	cmd := exec.Command(args[0], args[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, msg)
		}
		return nil, fmt.Errorf("%s: %v", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func normalizeOutput(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func writeFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0644)
}

func splitGoldenLines(b []byte) []string {
	s := string(normalizeOutput(b))
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// unifiedDiff renders one hunk with three context lines around the changed
// region. Golden outputs are usually small compiler dumps, so the simple
// prefix/suffix trim keeps the format readable without pulling in diff logic.
func unifiedDiff(path string, want, got []byte) string {
	oldLines := splitGoldenLines(want)
	newLines := splitGoldenLines(got)
	if strings.Join(oldLines, "\n") == strings.Join(newLines, "\n") {
		return ""
	}
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	ctxBefore := prefix
	if ctxBefore > 3 {
		ctxBefore = 3
	}
	ctxAfter := 3
	if suffix < ctxAfter {
		ctxAfter = suffix
	}
	oldStart := prefix - ctxBefore
	newStart := prefix - ctxBefore
	oldMid := oldLines[prefix : len(oldLines)-suffix]
	newMid := newLines[prefix : len(newLines)-suffix]
	oldCount := ctxBefore + len(oldMid) + ctxAfter
	newCount := ctxBefore + len(newMid) + ctxAfter

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", filepath.ToSlash(path), filepath.ToSlash(path))
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart+1, oldCount, newStart+1, newCount)
	for _, line := range oldLines[prefix-ctxBefore : prefix] {
		b.WriteString(" " + line + "\n")
	}
	for _, line := range oldMid {
		b.WriteString("-" + line + "\n")
	}
	for _, line := range newMid {
		b.WriteString("+" + line + "\n")
	}
	for i := 0; i < ctxAfter; i++ {
		b.WriteString(" " + oldLines[len(oldLines)-suffix+i] + "\n")
	}
	return b.String()
}
