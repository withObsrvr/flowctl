package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCommandOutputUsesExplicitWriters keeps accidental progress output from
// contaminating machine-readable stdout. Command output must go through an
// explicit writer (normally cliout); bare fmt.Print calls default to stdout.
func TestCommandOutputUsesExplicitWriters(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, violation := range outputPolicyViolations(fset, path, file) {
			t.Error(violation)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOutputPolicyRejectsImplicitWritesAndBareExit(t *testing.T) {
	fset := token.NewFileSet()
	source := `package cmd
import ("fmt"; "os")
func bad() { fmt.Print("status"); fmt.Fprintln(os.Stdout, "result"); os.Stdout.Write([]byte("result")); os.Exit(1) }
`
	file, err := parser.ParseFile(fset, "bad.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	violations := outputPolicyViolations(fset, "bad.go", file)
	if len(violations) != 4 {
		t.Fatalf("got %d violations, want 4: %v", len(violations), violations)
	}
}

func TestOutputPolicyAllowsExplicitWritersAndMappedExit(t *testing.T) {
	fset := token.NewFileSet()
	source := `package cmd
import ("fmt"; "os"; "github.com/withobsrvr/flowctl/internal/exitcode")
func Execute(out *os.File, err error) { fmt.Fprintln(out, "result"); os.Exit(exitcode.Of(err)) }
`
	file, err := parser.ParseFile(fset, "root.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	if violations := outputPolicyViolations(fset, "root.go", file); len(violations) != 0 {
		t.Fatalf("unexpected violations: %v", violations)
	}
}

func outputPolicyViolations(fset *token.FileSet, path string, file *ast.File) []string {
	var violations []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if isOSStdout(selector.X) && (selector.Sel.Name == "Write" || selector.Sel.Name == "WriteString") {
			violations = append(violations, fset.Position(call.Pos()).String()+": write results through cliout instead of os.Stdout")
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok {
			return true
		}
		if pkg.Name == "fmt" && (selector.Sel.Name == "Print" || selector.Sel.Name == "Printf" || selector.Sel.Name == "Println") {
			violations = append(violations, fset.Position(call.Pos()).String()+": fmt."+selector.Sel.Name+" writes to implicit stdout; pass an explicit writer")
		}
		if pkg.Name == "fmt" && strings.HasPrefix(selector.Sel.Name, "Fprint") && len(call.Args) > 0 && isOSStdout(call.Args[0]) {
			violations = append(violations, fset.Position(call.Pos()).String()+": write results through cliout instead of os.Stdout")
		}
		if pkg.Name == "os" && selector.Sel.Name == "Exit" && !isContractExit(path, call) {
			violations = append(violations, fset.Position(call.Pos()).String()+": process exits must use the root exitcode mapping")
		}
		return true
	})
	return violations
}

func isOSStdout(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Stdout" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "os"
}

func isContractExit(path string, call *ast.CallExpr) bool {
	if filepath.Clean(path) != filepath.Join(".", "root.go") || len(call.Args) != 1 {
		return false
	}
	outer, ok := call.Args[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	fn, ok := outer.Fun.(*ast.SelectorExpr)
	if !ok || fn.Sel.Name != "Of" {
		return false
	}
	pkg, ok := fn.X.(*ast.Ident)
	return ok && pkg.Name == "exitcode"
}
