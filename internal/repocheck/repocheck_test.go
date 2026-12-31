// Package repocheck はリポジトリ全体の決まりを確かめるテストだけを置くのだ。
// 文章の規約にせず、go test（CI の make cover）で落とすのだ。
package repocheck

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const root = "../.."

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func glob(t *testing.T, pattern string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, pattern))
	require.NoError(t, err)
	require.NotEmpty(t, paths, "対象が無いと検査が素通りする: %s", pattern)
	return paths
}

// goFiles は生成コードを除くすべての .go ファイルを返すのだ。
func goFiles(t *testing.T) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		slashed := filepath.ToSlash(path)
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") ||
				strings.HasSuffix(slashed, "db/generated") || strings.HasSuffix(slashed, "internal/interface/openapi") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			paths = append(paths, path)
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	return paths
}

func parse(t *testing.T, fset *token.FileSet, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(fset, path, nil, 0)
	require.NoError(t, err)
	return file
}

// migration は 00001 からの連番で、Up と Down の両方を持つ（ADR 0007）。
func TestMigrationの命名とUpDown(t *testing.T) {
	name := regexp.MustCompile(`^(\d{5})_[a-z0-9_]+\.sql$`)
	for i, path := range glob(t, "db/migrations/*.sql") {
		match := name.FindStringSubmatch(filepath.Base(path))
		if !assert.NotNil(t, match, "%s: 名前は 00002_<内容>.sql の形にする", path) {
			continue
		}
		number, err := strconv.Atoi(match[1])
		require.NoError(t, err)
		assert.Equal(t, i+1, number, "%s: 版は欠番も重複もない連番にする", path)
		body := read(t, path)
		assert.Regexp(t, `(?m)^-- \+goose Up`, body, path)
		assert.Regexp(t, `(?m)^-- \+goose Down`, body, path)
	}
}

// エンティティに DB や JSON の都合を持ち込まない。
func TestEntityの構造体にタグを付けない(t *testing.T) {
	fset := token.NewFileSet()
	for _, path := range glob(t, "internal/domain/entity/*.go") {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		ast.Inspect(parse(t, fset, path), func(n ast.Node) bool {
			if field, ok := n.(*ast.Field); ok && field.Tag != nil {
				t.Errorf("%s: entity にはタグを付けない", fset.Position(field.Pos()))
			}
			return true
		})
	}
}

// oapi-codegen v2 は 3.1 に対応していない（ADR 0008）。
func TestOpenAPIの版は303(t *testing.T) {
	assert.Regexp(t, `(?m)^openapi: ["']?3\.0\.3["']?\s*$`, read(t, filepath.Join(root, "api/openapi.yaml")))
}

func TestADRの命名と必須セクションとStatus(t *testing.T) {
	name := regexp.MustCompile(`^\d{4}-[a-z0-9]+(-[a-z0-9]+)*\.md$`)
	status := regexp.MustCompile(`(?m)^- Status: (Proposed|Accepted|Deprecated|Superseded by .+)$`)
	for _, path := range glob(t, "docs/adr/*.md") {
		base := filepath.Base(path)
		if base == "README.md" {
			continue
		}
		assert.Regexp(t, name, base, "ファイル名は NNNN-kebab-case-title.md")
		body := read(t, path)
		assert.Regexp(t, status, body, "%s: Status", path)
		for _, line := range []string{"- Date:", "- Deciders:"} {
			assert.Contains(t, body, "\n"+line, path)
		}
		for _, section := range []string{
			"Context and Problem Statement", "Considered Options", "Decision Outcome",
			"Positive Consequences", "Negative Consequences", "Links",
		} {
			assert.Regexp(t, `(?m)^## `+section+`$`, body, path)
		}
	}
}

func TestGoのファイルは800行未満(t *testing.T) {
	for _, path := range goFiles(t) {
		lines := bytes.Count([]byte(read(t, path)), []byte("\n"))
		assert.Less(t, lines, 800, "%s: 分割する", path)
	}
}

// selectorCalls は node の中の x.name(...) の呼び出しについて、x の名前を集めるのだ。
func selectorCalls(node ast.Node, name string) map[string]bool {
	found := map[string]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
			if x, ok := sel.X.(*ast.Ident); ok {
				found[x.Name] = true
			}
		}
		return true
	})
	return found
}

// コンテナを起動する関数は、同じ関数で t.Cleanup に Terminate を登録する。
// 呼び出し側の defer に任せると忘れるのだ。
func TestTestcontainersはtCleanupで後始末する(t *testing.T) {
	fset := token.NewFileSet()
	for _, path := range goFiles(t) {
		file := parse(t, fset, path)
		modules := map[string]bool{}
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(p, "github.com/testcontainers/testcontainers-go") || strings.HasSuffix(p, "/wait") {
				continue
			}
			local := p[strings.LastIndex(p, "/")+1:]
			if local == "testcontainers-go" {
				local = "testcontainers"
			}
			if imp.Name != nil {
				local = imp.Name.Name
			}
			modules[local] = true
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			starts := false
			for _, method := range []string{"Run", "RunContainer", "GenericContainer"} {
				for x := range selectorCalls(fn.Body, method) {
					starts = starts || modules[x]
				}
			}
			if !starts {
				continue
			}
			cleaned := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Cleanup" && len(call.Args) == 1 {
					cleaned = cleaned || len(selectorCalls(call.Args[0], "Terminate")) > 0
				}
				return true
			})
			assert.True(t, cleaned, "%s: %s はコンテナの Terminate を t.Cleanup に登録する", path, fn.Name.Name)
		}
	}
}

// mock.Mock を埋め込んだ型を作ったテストは AssertExpectations を呼ぶ。
// 呼ばないと、期待した呼び出しが起きなくても通るのだ。
func TestモックはAssertExpectationsを呼ぶ(t *testing.T) {
	fset := token.NewFileSet()
	packages := map[string][]*ast.File{}
	for _, path := range goFiles(t) {
		if strings.HasSuffix(path, "_test.go") {
			packages[filepath.Dir(path)] = append(packages[filepath.Dir(path)], parse(t, fset, path))
		}
	}
	for _, files := range packages {
		mocks := mockTypes(files)
		for _, file := range files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				// モックを返すヘルパーは、受け取ったテストの側で確かめる
				if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
					continue
				}
				asserted := selectorCalls(fn.Body, "AssertExpectations")
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					assign, ok := n.(*ast.AssignStmt)
					if !ok || len(assign.Lhs) != len(assign.Rhs) {
						return true
					}
					for i, rhs := range assign.Rhs {
						lhs, ok := assign.Lhs[i].(*ast.Ident)
						if ok && mocks[constructedType(rhs)] && !asserted[lhs.Name] {
							t.Errorf("%s: %s.AssertExpectations(t) を呼ぶ", fset.Position(assign.Pos()), lhs.Name)
						}
					}
					return true
				})
			}
		}
	}
}

func mockTypes(files []*ast.File) map[string]bool {
	types := map[string]bool{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			st, ok := spec.Type.(*ast.StructType)
			if !ok {
				return true
			}
			for _, field := range st.Fields.List {
				sel, ok := field.Type.(*ast.SelectorExpr)
				if ok && len(field.Names) == 0 && sel.Sel.Name == "Mock" {
					types[spec.Name.Name] = true
				}
			}
			return true
		})
	}
	return types
}

// constructedType は &T{}、T{}、new(T) の T を返すのだ。
func constructedType(expr ast.Expr) string {
	if unary, ok := expr.(*ast.UnaryExpr); ok {
		expr = unary.X
	}
	var typ ast.Expr
	switch e := expr.(type) {
	case *ast.CompositeLit:
		typ = e.Type
	case *ast.CallExpr:
		if fun, ok := e.Fun.(*ast.Ident); ok && fun.Name == "new" && len(e.Args) == 1 {
			typ = e.Args[0]
		}
	}
	if ident, ok := typ.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// docs/README.md の地図に書いたリンク先が、実在することを確かめる。
func TestDocsの地図のリンク先は実在する(t *testing.T) {
	body := read(t, filepath.Join(root, "docs/README.md"))
	links := regexp.MustCompile(`\]\(([^)#]+)(?:#[^)]*)?\)`).FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, links, "リンクが無いと検査が素通りする")
	for _, m := range links {
		if strings.Contains(m[1], "://") {
			continue
		}
		_, err := os.Stat(filepath.Join(root, "docs", m[1]))
		assert.NoError(t, err, "docs/README.md のリンク先が無い: %s", m[1])
	}
}

// t.Run の使い分け基準:
//   - 複数ケースをループで回すテーブル駆動テストは t.Run でサブテストにする（失敗ケースの特定・個別実行・t.Cleanup 隔離のため）。
//   - 関連する小テスト（3〜5 件）は t.Run でグルーピングしてよい。
//   - 独立した単発テストや長い統合テストはトップレベル func Test... のままにする。
//
// 検知するのは、[]struct{...}・map[string]... を直接か関数内で代入した変数で回すループと、変数名が tests/cases のループ（型は問わない）。
// 1 回の結果を確かめるだけのループでも、これに当たれば検知する。
// ほかの表（[]string などのスライス、パッケージ変数や var の表、名前付きの型の表、キーが string 以外の map）と、
// 表のループの中にある表のループは検知しない。[]string は 1 回の結果を確かめるループが多く、誤検知するため。
func Testテーブル駆動テストはtRunを使う(t *testing.T) {
	fset := token.NewFileSet()
	checked := 0
	for _, path := range goFiles(t) {
		if !strings.HasSuffix(path, "_test.go") {
			continue
		}
		file := parse(t, fset, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			tables := tableVars(fn.Body)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				rs, ok := n.(*ast.RangeStmt)
				if !ok || !isTableRange(rs.X, tables) {
					return true
				}
				checked++
				if len(selectorCalls(rs.Body, "Run")) == 0 {
					t.Errorf("%s: %s のテーブル駆動ループは t.Run でサブテストにする", fset.Position(rs.Pos()), fn.Name.Name)
				}
				return false
			})
		}
	}
	require.Positive(t, checked, "検査対象が無いと素通りする")
}

// tableVars は、関数内でテストテーブル（[]struct{...} または map[string]...）が代入された変数名を集める。
func tableVars(body *ast.BlockStmt) map[string]bool {
	vars := map[string]bool{"tests": true, "cases": true}
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != len(assign.Rhs) {
			return true
		}
		for i, rhs := range assign.Rhs {
			lhs, ok := assign.Lhs[i].(*ast.Ident)
			if ok && isTableLiteral(rhs) {
				vars[lhs.Name] = true
			}
		}
		return true
	})
	return vars
}

func isTableRange(x ast.Expr, tables map[string]bool) bool {
	if isTableLiteral(x) {
		return true
	}
	if ident, ok := x.(*ast.Ident); ok {
		return tables[ident.Name]
	}
	return false
}

// isTableLiteral は要素を持つ []struct{...}{...} または map[string]...{...} の複合リテラルかを返す。
// 空の map[string]...{} は集計用の作業変数なので対象にしない。
func isTableLiteral(expr ast.Expr) bool {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || len(lit.Elts) == 0 {
		return false
	}
	switch typ := lit.Type.(type) {
	case *ast.ArrayType:
		_, ok := typ.Elt.(*ast.StructType)
		return ok
	case *ast.MapType:
		k, ok := typ.Key.(*ast.Ident)
		return ok && k.Name == "string"
	}
	return false
}
