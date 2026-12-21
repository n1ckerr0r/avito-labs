// Command check-function-style checks spacing and layout of hand-written Go functions.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	failed := false

	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			if info.Name() == ".git" || path == "internal/generated" {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		data, err := os.ReadFile(path) //nolint:gosec // The paths come from the local source tree.
		if err != nil {
			return err
		}

		if strings.Contains(string(data), "Code generated ") {
			return nil
		}

		fs := token.NewFileSet()

		file, err := parser.ParseFile(fs, path, data, parser.ParseComments)
		if err != nil {
			return err
		}

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}

			start, end := fs.Position(fn.Body.Lbrace), fs.Position(fn.Body.Rbrace)
			if start.Line == end.Line && len(fn.Body.List) > 0 {
				fmt.Fprintf(os.Stderr, "%s: function body must span multiple lines\n", start)

				failed = true
			}

			pos := fs.Position(fn.Pos())
			if pos.Offset > 0 && strings.HasSuffix(string(data[:pos.Offset]), "}\n") {
				fmt.Fprintf(os.Stderr, "%s: add a blank line before the function\n", pos)

				failed = true
			}
		}

		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if failed {
		os.Exit(1)
	}
}
