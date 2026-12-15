/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package httpclient_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const httpClientAllowlistDir = "pkg/httpclient"

var (
	forbiddenHTTPTypes = map[string]bool{
		"Client":    true,
		"Transport": true,
	}
	forbiddenHTTPVars = map[string]bool{
		"DefaultClient":    true,
		"DefaultTransport": true,
	}
	forbiddenHTTPFuncs = map[string]bool{
		"Get":      true,
		"Head":     true,
		"Post":     true,
		"PostForm": true,
	}
	skippedTopLevelDirs = map[string]bool{
		"bin":     true,
		"test":    true,
		"ui":      true,
		"website": true,
	}
	skippedAnyLevelDirs = map[string]bool{
		"node_modules": true,
		"testdata":     true,
		"vendor":       true,
	}
)

type policyViolation struct {
	file   string
	line   int
	reason string
}

func (v policyViolation) String() string {
	return fmt.Sprintf("%s:%d: %s", v.file, v.line, v.reason)
}

type httpImports struct {
	aliases   map[string]bool
	dotImport bool
}

func (h httpImports) active() bool {
	return len(h.aliases) > 0 || h.dotImport
}

// TestHTTPClientPolicy verifies that no non-test Go file outside pkg/httpclient
// constructs an http.Client or http.Transport directly, references
// http.DefaultClient or http.DefaultTransport, or calls the package-level
// http.Get/Head/Post/PostForm helpers.
func TestHTTPClientPolicy(t *testing.T) {
	moduleRoot := findModuleRoot(t)

	violations, err := checkHTTPClientPolicyDir(moduleRoot)
	if err != nil {
		t.Fatalf("checking HTTP client policy: %v", err)
	}
	if len(violations) > 0 {
		var b strings.Builder
		b.WriteString("HTTP client policy violations detected (construct clients via pkg/httpclient instead):\n")
		for _, v := range violations {
			b.WriteString("  ")
			b.WriteString(v.String())
			b.WriteByte('\n')
		}
		t.Fatal(b.String())
	}
}

func findModuleRoot(t *testing.T) string {
	t.Helper()

	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getting working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod walking up from %q", dir)
		}
		dir = parent
	}
}

func checkHTTPClientPolicyDir(moduleRoot string) ([]policyViolation, error) {
	var violations []policyViolation

	err := filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		rel, err := filepath.Rel(moduleRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			if relSlash == "." {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || skippedAnyLevelDirs[name] || skippedTopLevelDirs[relSlash] {
				return filepath.SkipDir
			}
			return nil
		}

		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		relDir := filepath.ToSlash(filepath.Dir(rel))
		if relDir == httpClientAllowlistDir {
			return nil
		}

		fileViolations, err := checkHTTPClientPolicyFile(path, relSlash)
		if err != nil {
			return err
		}
		violations = append(violations, fileViolations...)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return violations, nil
}

func checkHTTPClientPolicyFile(absPath, relPath string) ([]policyViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absPath, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", relPath, err)
	}
	return checkHTTPClientPolicyAST(fset, relPath, file), nil
}

func checkHTTPClientPolicySource(relPath, src string) ([]policyViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", relPath, err)
	}
	return checkHTTPClientPolicyAST(fset, relPath, file), nil
}

func collectHTTPImports(file *ast.File) httpImports {
	res := httpImports{}
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "net/http" {
			continue
		}
		if imp.Name == nil {
			if res.aliases == nil {
				res.aliases = make(map[string]bool)
			}
			res.aliases["http"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
			// Blank import cannot reference symbols in net/http.
		case ".":
			res.dotImport = true
		default:
			if res.aliases == nil {
				res.aliases = make(map[string]bool)
			}
			res.aliases[imp.Name.Name] = true
		}
	}
	return res
}

func checkHTTPClientPolicyAST(fset *token.FileSet, relPath string, file *ast.File) []policyViolation {
	imp := collectHTTPImports(file)
	if !imp.active() {
		return nil
	}

	var violations []policyViolation
	add := func(pos token.Pos, format string, args ...any) {
		violations = append(violations, policyViolation{
			file:   relPath,
			line:   fset.Position(pos).Line,
			reason: fmt.Sprintf(format, args...),
		})
	}

	checkNonPointerType := func(expr ast.Expr, context string) {
		if expr == nil {
			return
		}
		if name, ok := matchHTTPIdent(expr, forbiddenHTTPTypes, imp); ok {
			add(expr.Pos(), "non-pointer http.%s in %s is forbidden; use *http.%s from pkg/httpclient", name, context, name)
		}
	}

	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}

		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)

		switch node := n.(type) {
		case *ast.CompositeLit:
			if name, ok := matchHTTPIdent(node.Type, forbiddenHTTPTypes, imp); ok {
				add(node.Pos(), "composite literal of http.%s is forbidden; use pkg/httpclient", name)
			}

		case *ast.CallExpr:
			if fn, ok := unwrapParens(node.Fun).(*ast.Ident); ok && fn.Name == "new" && len(node.Args) == 1 {
				if name, ok := matchHTTPIdent(node.Args[0], forbiddenHTTPTypes, imp); ok {
					add(node.Pos(), "new(http.%s) is forbidden; use pkg/httpclient", name)
				}
			}
			if name, ok := matchHTTPIdent(node.Fun, forbiddenHTTPFuncs, imp); ok {
				add(node.Pos(), "call to http.%s is forbidden; use pkg/httpclient", name)
			}

		case *ast.ValueSpec:
			checkNonPointerType(node.Type, "variable declaration")

		case *ast.Field:
			checkNonPointerType(node.Type, "field or parameter declaration")

		case *ast.TypeSpec:
			checkNonPointerType(node.Type, "type declaration")

		case *ast.ArrayType:
			checkNonPointerType(node.Elt, "slice or array element type")

		case *ast.MapType:
			checkNonPointerType(node.Key, "map key type")
			checkNonPointerType(node.Value, "map value type")

		case *ast.ChanType:
			checkNonPointerType(node.Value, "channel element type")

		case *ast.SelectorExpr:
			if x, ok := unwrapParens(node.X).(*ast.Ident); ok && imp.aliases[x.Name] {
				if forbiddenHTTPVars[node.Sel.Name] {
					add(node.Pos(), "use of http.%s is forbidden; use pkg/httpclient", node.Sel.Name)
				}
			}

		case *ast.Ident:
			if imp.dotImport && forbiddenHTTPVars[node.Name] && !isNonValueIdentPosition(node, parent) {
				add(node.Pos(), "use of http.%s is forbidden; use pkg/httpclient", node.Name)
			}
		}

		return true
	})

	return violations
}

func unwrapParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func matchHTTPIdent(expr ast.Expr, names map[string]bool, imp httpImports) (string, bool) {
	if expr == nil {
		return "", false
	}
	switch e := unwrapParens(expr).(type) {
	case *ast.SelectorExpr:
		if x, ok := unwrapParens(e.X).(*ast.Ident); ok && imp.aliases[x.Name] && names[e.Sel.Name] {
			return e.Sel.Name, true
		}
	case *ast.Ident:
		if imp.dotImport && names[e.Name] {
			return e.Name, true
		}
	}
	return "", false
}

// isNonValueIdentPosition reports whether ident appears as a declaration name,
// selector field, keyed literal key, or label rather than a referenced symbol.
func isNonValueIdentPosition(ident *ast.Ident, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.SelectorExpr:
		return p.Sel == ident
	case *ast.KeyValueExpr:
		return p.Key == ident
	case *ast.Field:
		return slices.Contains(p.Names, ident)
	case *ast.ValueSpec:
		return slices.Contains(p.Names, ident)
	case *ast.TypeSpec:
		return p.Name == ident
	case *ast.FuncDecl:
		return p.Name == ident
	case *ast.LabeledStmt:
		return p.Label == ident
	case *ast.BranchStmt:
		return p.Label == ident
	case *ast.ImportSpec:
		return p.Name == ident
	}
	return false
}

func TestCheckHTTPClientPolicy_Rules(t *testing.T) {
	tests := []struct {
		name           string
		src            string
		wantSubstrings []string
	}{
		{
			name: "composite literal http.Client value",
			src: `package sample
import "net/http"
func f() { _ = http.Client{} }
`,
			wantSubstrings: []string{"composite literal of http.Client"},
		},
		{
			name: "composite literal &http.Client pointer",
			src: `package sample
import "net/http"
func f() *http.Client { return &http.Client{} }
`,
			wantSubstrings: []string{"composite literal of http.Client"},
		},
		{
			name: "composite literal http.Transport value",
			src: `package sample
import "net/http"
func f() { _ = http.Transport{} }
`,
			wantSubstrings: []string{"composite literal of http.Transport"},
		},
		{
			name: "composite literal &http.Transport pointer",
			src: `package sample
import "net/http"
func f() *http.Transport { return &http.Transport{} }
`,
			wantSubstrings: []string{"composite literal of http.Transport"},
		},
		{
			name: "new(http.Client)",
			src: `package sample
import "net/http"
func f() *http.Client { return new(http.Client) }
`,
			wantSubstrings: []string{"new(http.Client)"},
		},
		{
			name: "new(http.Transport)",
			src: `package sample
import "net/http"
func f() *http.Transport { return new(http.Transport) }
`,
			wantSubstrings: []string{"new(http.Transport)"},
		},
		{
			name: "non-pointer variable declarations",
			src: `package sample
import "net/http"
var c http.Client
var tr http.Transport
`,
			wantSubstrings: []string{
				"non-pointer http.Client in variable declaration",
				"non-pointer http.Transport in variable declaration",
			},
		},
		{
			name: "non-pointer struct fields and type alias",
			src: `package sample
import "net/http"
type holder struct {
	c http.Client
	http.Transport
}
type customClient http.Client
`,
			wantSubstrings: []string{
				"non-pointer http.Client in field or parameter declaration",
				"non-pointer http.Transport in field or parameter declaration",
				"non-pointer http.Client in type declaration",
			},
		},
		{
			name: "non-pointer slice element",
			src: `package sample
import "net/http"
var clients []http.Client
`,
			wantSubstrings: []string{"non-pointer http.Client in slice or array element type"},
		},
		{
			name: "http.DefaultClient and http.DefaultTransport",
			src: `package sample
import "net/http"
func f() {
	_ = http.DefaultClient
	_ = http.DefaultTransport
}
`,
			wantSubstrings: []string{
				"use of http.DefaultClient",
				"use of http.DefaultTransport",
			},
		},
		{
			name: "http.Get Head Post PostForm calls",
			src: `package sample
import "net/http"
func f() {
	_, _ = http.Get("https://example.com")
	_, _ = http.Head("https://example.com")
	_, _ = http.Post("https://example.com", "text/plain", nil)
	_, _ = http.PostForm("https://example.com", nil)
}
`,
			wantSubstrings: []string{
				"call to http.Get",
				"call to http.Head",
				"call to http.Post",
				"call to http.PostForm",
			},
		},
		{
			name: "custom import alias stdhttp",
			src: `package sample
import stdhttp "net/http"
func f() {
	_ = &stdhttp.Client{}
	_ = &stdhttp.Transport{}
	_ = new(stdhttp.Client)
	_ = stdhttp.DefaultClient
	_ = stdhttp.DefaultTransport
	_, _ = stdhttp.Get("https://example.com")
	_, _ = stdhttp.Head("https://example.com")
	_, _ = stdhttp.Post("https://example.com", "text/plain", nil)
	_, _ = stdhttp.PostForm("https://example.com", nil)
}
`,
			wantSubstrings: []string{
				"composite literal of http.Client",
				"composite literal of http.Transport",
				"new(http.Client)",
				"use of http.DefaultClient",
				"use of http.DefaultTransport",
				"call to http.Get",
				"call to http.Head",
				"call to http.Post",
				"call to http.PostForm",
			},
		},
		{
			name: "dot import",
			src: `package sample
import . "net/http"
var c Client
func f() {
	_ = Client{}
	_ = &Transport{}
	_ = new(Transport)
	_ = DefaultClient
	_ = DefaultTransport
	_, _ = Get("https://example.com")
	_, _ = Head("https://example.com")
	_, _ = Post("https://example.com", "text/plain", nil)
	_, _ = PostForm("https://example.com", nil)
}
`,
			wantSubstrings: []string{
				"non-pointer http.Client in variable declaration",
				"composite literal of http.Client",
				"composite literal of http.Transport",
				"new(http.Transport)",
				"use of http.DefaultClient",
				"use of http.DefaultTransport",
				"call to http.Get",
				"call to http.Head",
				"call to http.Post",
				"call to http.PostForm",
			},
		},
		{
			name: "allowed pointer types server helpers and local symbols",
			src: `package sample
import (
	"context"
	"net/http"
)

type Client struct{}

type Service struct {
	client    *http.Client
	transport *http.Transport
	clients   []*http.Client
	byName    map[string]*http.Transport
	server    *http.Server
}

func NewService(c *http.Client, rt http.RoundTripper) (*Service, *http.Client) {
	if t, ok := rt.(*http.Transport); ok {
		_ = t
	}
	srv := &http.Server{Addr: ":8080"}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com", nil)
	_ = req
	_ = http.StatusOK
	_ = Client{}
	return &Service{client: c, server: srv}, c
}
`,
			wantSubstrings: nil,
		},
		{
			name: "allowed blank import of net/http",
			src: `package sample
import _ "net/http"
type Client struct{}
func f() { _ = Client{} }
`,
			wantSubstrings: nil,
		},
		{
			name: "allowed file without net/http import",
			src: `package sample
type Client struct{}
func Get(string) {}
func f() {
	_ = Client{}
	Get("https://example.com")
}
`,
			wantSubstrings: nil,
		},
		{
			name: "allowed dot import non-http field and selector names",
			src: `package sample
import (
	. "net/http"
	"strings"
)
type cfg struct {
	DefaultClient int
	client        *Client
	transport     *Transport
}
type getter interface{ Get(string) }
func f(g getter, s *strings.Builder) *Client {
	_ = cfg{DefaultClient: 1}
	g.Get("x")
	_ = s
	_ = &Server{}
	return nil
}
`,
			wantSubstrings: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := checkHTTPClientPolicySource("sample.go", tc.src)
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if len(violations) != len(tc.wantSubstrings) {
				t.Fatalf("got %d violation(s), want %d:\n  got:  %v\n  want: %v",
					len(violations), len(tc.wantSubstrings), violations, tc.wantSubstrings)
			}
			for i, want := range tc.wantSubstrings {
				if !strings.Contains(violations[i].reason, want) {
					t.Errorf("violation[%d] = %q, want substring %q", i, violations[i].String(), want)
				}
			}
		})
	}
}

func TestCheckHTTPClientPolicyDir_AllowlistAndSkips(t *testing.T) {
	root := t.TempDir()

	violatingSrc := `package sample
import "net/http"
func f() *http.Client { return &http.Client{} }
`
	writeTestFile := func(relPath, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	// Allowlisted and skipped locations must not produce violations.
	writeTestFile("pkg/httpclient/client.go", violatingSrc)
	writeTestFile("internal/foo/bar_test.go", violatingSrc)
	writeTestFile("test/e2e/helper.go", violatingSrc)
	writeTestFile("vendor/example.com/lib/client.go", violatingSrc)
	writeTestFile("ui/scripts/check.go", violatingSrc)
	writeTestFile("website/tools/check.go", violatingSrc)
	writeTestFile("bin/gen.go", violatingSrc)
	writeTestFile(".git/hooks/check.go", violatingSrc)
	writeTestFile("internal/foo/testdata/fixture.go", violatingSrc)

	// Non-allowlisted locations (including subpackages under pkg/httpclient) must be flagged.
	writeTestFile("internal/foo/bar.go", violatingSrc)
	writeTestFile("pkg/httpclient/subpkg/extra.go", violatingSrc)

	violations, err := checkHTTPClientPolicyDir(root)
	if err != nil {
		t.Fatalf("checkHTTPClientPolicyDir failed: %v", err)
	}

	gotFiles := make([]string, len(violations))
	for i, v := range violations {
		gotFiles[i] = v.file
	}
	wantFiles := []string{
		"internal/foo/bar.go",
		"pkg/httpclient/subpkg/extra.go",
	}
	if !slices.Equal(gotFiles, wantFiles) {
		t.Fatalf("flagged files = %v, want %v (violations: %v)", gotFiles, wantFiles, violations)
	}
}
