package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedDiffOneHunk(t *testing.T) {
	want := []byte("a\nb\nc\nd\ne\nf\ng\n")
	got := []byte("a\nb\nc\nD\ne\nf\ng\n")
	diff := unifiedDiff("out.mir", want, got)
	for _, wantPart := range []string{
		"--- a/out.mir\n", "+++ b/out.mir\n", "@@ -1,7 +1,7 @@\n",
		" c\n", "-d\n", "+D\n", " g\n",
	} {
		if !strings.Contains(diff, wantPart) {
			t.Errorf("diff missing %q:\n%s", wantPart, diff)
		}
	}
	if unifiedDiff("x", want, want) != "" {
		t.Error("equal inputs should produce an empty diff")
	}
}

func TestNormalizeOutputCRLF(t *testing.T) {
	got := normalizeOutput([]byte("a\r\nb\r\n"))
	if string(got) != "a\nb\n" {
		t.Fatalf("got %q", got)
	}
}

func TestGoldenGuardGenerateAndCheck(t *testing.T) {
	dir := t.TempDir()
	golden := filepath.Join(dir, "sub", "out.txt")
	if err := writeFile(golden, normalizeOutput([]byte("line1\r\nline2\r\n"))); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != "line1\nline2\n" {
		t.Fatalf("golden not normalized/created: %q", want)
	}
	if string(normalizeOutput(want)) != string(normalizeOutput([]byte("line1\nline2\n"))) {
		t.Fatal("normalized comparison failed")
	}
	diff := unifiedDiff(golden, want, []byte("line1\nlineX\n"))
	if !strings.Contains(diff, "-line2\n+lineX\n") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}
}
