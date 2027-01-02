package goa

import (
	"bytes"
	"testing"
)

func TestSSEIntegerConversionWidth(t *testing.T) {
	cases := []struct {
		src  string
		want []byte
	}{
		{"cvtsi2sd xmm0, eax", []byte{0xF2, 0x0F, 0x2A, 0xC0}},
		{"cvtsi2sd xmm0, rax", []byte{0xF2, 0x48, 0x0F, 0x2A, 0xC0}},
		{"cvtsi2ss xmm1, eax", []byte{0xF3, 0x0F, 0x2A, 0xC8}},
		{"cvtsi2ss xmm1, rax", []byte{0xF3, 0x48, 0x0F, 0x2A, 0xC8}},
		{"cvttsd2si eax, xmm0", []byte{0xF2, 0x0F, 0x2C, 0xC0}},
		{"cvttsd2si rax, xmm0", []byte{0xF2, 0x48, 0x0F, 0x2C, 0xC0}},
		{"cvttss2si r9d, xmm2", []byte{0xF3, 0x44, 0x0F, 0x2C, 0xCA}},
	}
	for _, tc := range cases {
		a := NewAssembler()
		if err := a.processLine(tc.src); err != nil {
			t.Errorf("%q: %v", tc.src, err)
			continue
		}
		got := a.sectionByName(".text").Data
		if !bytes.Equal(got, tc.want) {
			t.Errorf("%q = % X, want % X", tc.src, got, tc.want)
		}
	}
}
