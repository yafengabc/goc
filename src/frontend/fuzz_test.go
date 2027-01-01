package frontend

import "testing"

func FuzzLexParse(f *testing.F) {
	f.Add("int main(void) { return 0; }")
	f.Add("struct S { int a; char b; }; int f(struct S *p) { return p->a + p->b; }")
	f.Add("int f(int n) { int s = 0; for (int i = 0; i < n; i++) s += i; return s; }")
	f.Add("int main( { return ;")
	f.Add("\x00\xff")
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 32<<10 {
			return
		}
		toks, err := Lex(src)
		if err != nil {
			return
		}
		_, _ = Parse(toks)
	})
}
