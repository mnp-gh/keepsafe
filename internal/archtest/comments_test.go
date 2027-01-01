package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func allowedComments(file *ast.File) map[*ast.CommentGroup]bool {
	allowed := map[*ast.CommentGroup]bool{}
	allow := func(group *ast.CommentGroup, exported bool) {
		if group != nil && exported {
			allowed[group] = true
		}
	}
	fields := func(list *ast.FieldList) {
		if list == nil {
			return
		}
		for _, field := range list.List {
			exported := len(field.Names) == 0
			for _, name := range field.Names {
				exported = exported || name.IsExported()
			}
			allow(field.Doc, exported)
		}
	}
	allow(file.Doc, true)
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			allow(node.Doc, node.Name.IsExported())
			return false
		case *ast.GenDecl:
			exported := false
			for _, spec := range node.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					exported = exported || spec.Name.IsExported()
					allow(spec.Doc, spec.Name.IsExported())
					allow(spec.Comment, spec.Name.IsExported())
				case *ast.ValueSpec:
					names := false
					for _, name := range spec.Names {
						names = names || name.IsExported()
					}
					exported = exported || names
					allow(spec.Doc, names)
					allow(spec.Comment, names)
				}
			}
			allow(node.Doc, exported)
		case *ast.StructType:
			fields(node.Fields)
		case *ast.InterfaceType:
			fields(node.Methods)
		}
		return true
	})
	return allowed
}

func directive(text string) bool {
	return strings.HasPrefix(text, "//go:") || strings.HasPrefix(text, "// +build")
}

func bannedCommentLines(file *ast.File) int {
	allowed := allowedComments(file)
	n := 0
	for _, group := range file.Comments {
		if allowed[group] {
			continue
		}
		for _, comment := range group.List {
			if !directive(comment.Text) {
				n += strings.Count(comment.Text, "\n") + 1
			}
		}
	}
	return n
}

const commentCases = `// Package p is allowed.
package p

//go:generate allowed

// Exported is allowed.
func Exported() {
	// inside a body: 1
}

// unexported: 2
func unexported() {}

// T is allowed.
type T struct {
	// Field is allowed.
	Field int // trailing: 3
	hidden int // 4
}

// I is allowed.
type I interface {
	// M is allowed.
	M()
}

// a group with an exported name is allowed
var (
	// V is allowed.
	V = 1
	// w: 5
	w = 2
)

// unexported var: 6
var x = 3

/* block, not a doc
comment: 7 and 8 */
`

func TestBannedCommentLines(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", commentCases, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if got := bannedCommentLines(file); got != 8 {
		t.Errorf("banned comment lines = %d, want 8", got)
	}
}
