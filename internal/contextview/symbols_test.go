package contextview

import (
	"strings"
	"testing"
)

func TestOutlineSourceCoordinates(t *testing.T) {
	text := "package example\n//line foo.go:908\nfunc F[T any](v T) {\n}\ntype Handler struct{}\nfunc (h Handler) Serve() {}\n"
	out := Outline(text, 3, 6, 240)
	if out != "[declarations 3-4:F 5:Handler 6:Serve]" {
		t.Fatal(out)
	}
	if defs := Outline("package p\nconst Limit = 42\nvar Value = 1\n", 2, 3, 100); defs != "[declarations 2:Limit 3:Value]" {
		t.Fatal(defs)
	}
	numbered := "     1\tpackage example\n     2\tfunc Run() {\n     3\t}\n"
	if got := Outline(numbered, 2, 3, 100); got != "[declarations 2-3:Run]" {
		t.Fatal(got)
	}
	if got := Outline(text, 1, 6, 50); got != "" {
		t.Fatal(got)
	}
	if got := Symbols("package e\n// func Fake() {}\n"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestOutlineOtherLanguages(t *testing.T) {
	for _, s := range []string{"export async function Target() {", "class Target:", "  async def Target(arg):", "public sealed class Target", "public async Task<int> Target()", "pub fn Target()", "export const Target = () => {"} {
		if got := Outline("first\n"+s+"\nlast", 2, 2, 100); got != "[declarations 2:Target]" {
			t.Errorf("%q => %q", s, got)
		}
	}
	if got := Symbols(strings.Repeat("func a() {}\n", 100000)); got != nil {
		t.Fatal("indexed large file")
	}
}

func TestDiagnosticAndDiffHints(t *testing.T) {
	got := Diagnostics("ok app\n--- FAIL: TestOne (0.01s)\n  a_test.go:51: expected 42\n\x1b[31merror: hidden\nFAIL\n", "FAIL\n", 240)
	if !strings.Contains(got, "TestOne") || !strings.Contains(got, "a_test.go:51") || strings.Contains(got, "hidden") {
		t.Fatal(got)
	}
	got = Diff("diff --git a/a b/a\n@@ -1,2 @@\ndiff --git a/b b/b\n 3 files changed, 2 insertions(+)\n", 2, 200)
	if !strings.Contains(got, "3:a/b b/b") || !strings.Contains(got, "3 files changed") || strings.Contains(got, "a/a") {
		t.Fatal(got)
	}
}

func TestHintsPrioritizeDeclarationsAndDistinctDiagnostics(t *testing.T) {
	code := "function first() {\n" + strings.Repeat("    const local = 1\n", 500) + "}\nexport const Second = () => {}"
	if got := Outline(code, 2, 503, 64); got != "[declarations 503:Second]" {
		t.Error(got)
	}
	if got := Symbols("package sample\n/*\nfunc Fake() {}\n*/\n"); len(got) != 0 {
		t.Error(got)
	}
	log := strings.Repeat("error: repeated\n", 100) + "error: hidden\nerror: visible"
	out := Diagnostics(log, "  error: visible\n", 200)
	if strings.Count(out, "repeated") != 1 || !strings.Contains(out, "hidden") || strings.Contains(out, "visible") {
		t.Error(out)
	}
}
