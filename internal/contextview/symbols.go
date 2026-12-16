// Package contextview indexes scrubbed tool output without reopening workspace
// files. Its line numbers always refer to the recovery copy, even after edits.
package contextview

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

// MaxSource bounds parsing on the hot path and symbol lookup on large logs.
const MaxSource = 1 << 20

type Symbol struct {
	Name string
	Line int
	End  int // inclusive, zero for declaration-only anchors
}

// Recognize declarations in Python, JS/TS, Rust, Java and C# without guessing
// their body extents. A brace or an indented line can be part of a string.
var declaration = regexp.MustCompile(`^\s*(?:(?:export|default|declare|public|private|internal|protected|override|static|abstract|async|sealed|partial|pub|final|readonly|virtual)\s+)*(?:(?:function\*?|def|class|type|interface|enum|record|struct|trait|fn|module|namespace)\s+|func\s+(?:\([^)]*\)\s*)?)([[:alpha:]_$][[:alnum:]_$]*)`)
var binding = regexp.MustCompile(`^(?:export\s+|pub\s+)?(?:const|let|var)\s+([[:alpha:]_$][[:alnum:]_$]*)`)
var method = regexp.MustCompile(`^\s*(?:public|private|protected|internal)\s+(?:(?:static|virtual|override|async|abstract|sealed|final)\s+)*[\w.<>,?\[\]]+\s+(\w+)\s*[(]`)

func Symbols(text string) []Symbol {
	if len(text) > MaxSource || strings.Count(text, "\n") > 30000 || strings.ContainsRune(text, 0) {
		return nil
	}
	text = unnumber(text)
	if strings.Contains(text, "package ") {
		if defs := goSymbols(text); defs != nil {
			return defs
		}
	}
	var out []Symbol
	line := 0
	for s := range strings.SplitSeq(text, "\n") {
		line++
		m := declaration.FindStringSubmatch(s)
		if m == nil {
			m = method.FindStringSubmatch(s)
		}
		if m == nil {
			// Column zero avoids crowding out functions with local variables.
			m = binding.FindStringSubmatch(s)
		}
		if m != nil && len(m[1]) <= 96 {
			out = append(out, Symbol{Name: m[1], Line: line})
		}
	}
	return out
}

// Accept nl -ba only when every line's prefix agrees with its actual number.
func unnumber(text string) string {
	if before, _, ok := strings.Cut(text, "\t"); !ok || strings.TrimSpace(before) != "1" {
		return text
	}
	var b strings.Builder
	line := 0
	for s := range strings.SplitAfterSeq(text, "\n") {
		if s == "" {
			break
		}
		line++
		n, body, ok := strings.Cut(s, "\t")
		if !ok || strings.TrimSpace(n) != strconv.Itoa(line) {
			return text
		}
		b.WriteString(body)
	}
	return b.String()
}

func goSymbols(text string) []Symbol {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "", text, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	out := make([]Symbol, 0, len(file.Decls))
	for _, d := range file.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			out = append(out, Symbol{decl.Name.Name, set.PositionFor(decl.Pos(), false).Line, set.PositionFor(decl.End(), false).Line})
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch v := spec.(type) {
				case *ast.TypeSpec:
					out = append(out, Symbol{v.Name.Name, set.PositionFor(v.Pos(), false).Line, set.PositionFor(v.End(), false).Line})
				case *ast.ValueSpec:
					for _, name := range v.Names {
						if name.Name != "_" {
							out = append(out, Symbol{name.Name, set.PositionFor(v.Pos(), false).Line, set.PositionFor(v.End(), false).Line})
						}
					}
				}
			}
		}
	}
	return out
}

// Outline describes only omitted declarations. Never spend the whole saving
// on an index or cut an identifier in half.
func Outline(text string, first, last, budget int) string {
	if budget < 64 || first > last {
		return ""
	}
	var b strings.Builder
	for _, def := range Symbols(text) {
		if def.Line < first || def.Line > last || len(def.Name) > 96 {
			continue
		}
		label := fmt.Sprintf("%d:%s", def.Line, def.Name)
		if def.End > def.Line {
			label = fmt.Sprintf("%d-%d:%s", def.Line, def.End, def.Name)
		}
		if b.Len() == 0 {
			b.WriteString("[declarations")
		}
		if b.Len()+len(label)+6 > budget {
			if b.Len() == len("[declarations") {
				return ""
			}
			b.WriteString(" ...")
			break
		}
		b.WriteByte(' ')
		b.WriteString(label)
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteByte(']')
	return b.String()
}
