package main

import (
	"strings"
	"testing"
)

func TestParseQEMUOutput(t *testing.T) {
	v, hex, out, err := parseQEMUOutput("3.25abc\ndeadbeef\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if v != 0xdeadbeef || hex != "deadbeef" || out != "" {
		t.Fatalf("got %08x %q out=%q", v, hex, out)
	}
	v, hex, out, err = parseQEMUOutput("hello 42\n\x1e0000000c\n")
	if err != nil {
		t.Fatal(err)
	}
	if v != 12 || hex != "0000000c" || out != "hello 42\n" {
		t.Fatalf("marker parse got %08x %q out=%q", v, hex, out)
	}
	if _, _, _, err := parseQEMUOutput("no result here"); err == nil {
		t.Fatalf("expected error for missing result line")
	}
}

func TestParseOracleOutput(t *testing.T) {
	v, err := parseOracleOutput("-16203920\n")
	if err != nil {
		t.Fatal(err)
	}
	n := int32(-16203920)
	if v != uint32(n) {
		t.Fatalf("got %08x, want %08x", v, uint32(n))
	}
}

func TestStartupAndLinkerTemplates(t *testing.T) {
	for _, want := range []string{"_start", "call main", "0x10000000", "0x5555", "_stack_top"} {
		if !strings.Contains(startupAsm, want) {
			t.Fatalf("startupAsm missing %q", want)
		}
	}
	for _, want := range []string{"ENTRY(_start)", "0x80000000", ".text.init", ".bss"} {
		if !strings.Contains(linkerScript, want) {
			t.Fatalf("linkerScript missing %q", want)
		}
	}
	for _, want := range []string{"weak printf", "weak puts", "weak putchar", "0x10000000", ".Lgoc_printf_uint", "divu"} {
		if !strings.Contains(runtimeAsm, want) {
			t.Fatalf("runtimeAsm missing %q", want)
		}
	}
}

func TestNormalizeOutput(t *testing.T) {
	if got := normalizeOutput("a\r\nb\r\n"); got != "a\nb\n" {
		t.Fatalf("normalizeOutput = %q", got)
	}
}
