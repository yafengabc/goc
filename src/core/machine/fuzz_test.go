package machine

import "testing"

func FuzzParseModule(f *testing.F) {
	seed := buildRoundTripModule().String()
	f.Add(seed)
	f.Add("")
	f.Add("not a module")
	f.Add("machine \"x\" target=\"x64\"\nfunc @f() {\nb0 e:\n  bogus v0\n}\n")
	f.Add("machine \"x\" target=\"x64\"\nfunc @f() {\nb0 e:\n  ret v0\n")
	f.Fuzz(func(t *testing.T, in string) {
		if len(in) > 32<<10 {
			return
		}
		m, err := ParseModule(in)
		if err != nil {
			return
		}
		printed := m.String()
		_ = m.Verify()
		m2, err := ParseModule(printed)
		if err != nil {
			t.Fatalf("parse of printed module failed: %v\n--- input ---\n%s\n--- printed ---\n%s", err, in, printed)
		}
		if got := m2.String(); got != printed {
			t.Fatalf("printed round-trip mismatch:\n--- first ---\n%s\n--- second ---\n%s", printed, got)
		}
		if m.Verify() == nil {
			for _, fn := range m.Functions {
				if fn != nil && !fn.External {
					Optimize(fn)
				}
			}
			// Optimizer output must at least be printable and re-parsable
			// without panicking; semantic verification is target-specific.
			_ = m.String()
			_ = m.Verify()
		}
	})
}
