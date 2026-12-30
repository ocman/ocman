package httpx

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// logFieldAliases maps names that were used for one thing under several
// spellings to the one that log searches rely on. See "Diagnostic logging" in
// .agents/backend.md.
var logFieldAliases = map[string]string{
	"session":        "session_id (or tmux_session)",
	"caller_session": "caller_session_id",
	"platform_id":    "platform",
	"remote":         "remote_id for a machine, git_remote for a git remote",
	"owner":          "remote_id",
	"dir":            "directory",
	"root":           "directory",
	"project":        "directory",
	"project_dir":    "directory",
	"project_root":   "directory",
	"repo_root":      "directory",
	"worktree":       "worktree_path for a path, worktree_requested for the choice",
	"repository":     "repo",
	"id":             "a name that says which ID, such as session_id",
}

var logFieldName = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// nativeSessionCode runs below the ownership adapter, which translates Ocman
// session IDs to the agent's own.
var nativeSessionCode = regexp.MustCompile(`internal/(platforms/((claude|codex|opencode)/)?provider|providersupervisor)/`)

func logFieldProblem(path, name string) string {
	if name == "session_id" && nativeSessionCode.MatchString(filepath.ToSlash(path)) {
		return "use native_session_id; adapters never see the Ocman ID"
	}
	if want, ok := logFieldAliases[name]; ok {
		return "use " + want
	}
	if !logFieldName.MatchString(name) {
		return "use snake_case"
	}
	return ""
}

// logFieldNames calls found for each literal key in WithField(key, …) and
// log.Fields{key: …}. Keys built at run time are not seen.
func logFieldNames(file *ast.File, found func(name string, pos token.Pos)) {
	key := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if name, err := strconv.Unquote(lit.Value); err == nil {
				found(name, lit.Pos())
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "WithField" && len(n.Args) == 2 {
				key(n.Args[0])
			}
		case *ast.CompositeLit:
			if sel, ok := n.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Fields" {
				for _, elt := range n.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						key(kv.Key)
					}
				}
			}
		}
		return true
	})
}

func TestLogFieldNamesAreConsistent(t *testing.T) {
	fset := token.NewFileSet()
	seen := 0
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			logFieldNames(file, func(name string, pos token.Pos) {
				seen++
				if problem := logFieldProblem(path, name); problem != "" {
					t.Errorf("%s: log field %q: %s", fset.Position(pos), name, problem)
				}
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 100 {
		t.Fatalf("found only %d log fields; is the scan still looking in the right place?", seen)
	}
}

func TestLogFieldNamesFindsBothForms(t *testing.T) {
	const src = `package p
func f() {
	log.WithField("sessionID", 1).WithFields(log.Fields{"owner": 2, "session_id": 3, key: 4})
}`
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	problems := map[string]bool{}
	logFieldNames(file, func(name string, _ token.Pos) { problems[name] = logFieldProblem("p.go", name) != "" })
	if len(problems) != 3 || !problems["sessionID"] || !problems["owner"] || problems["session_id"] {
		t.Fatalf("problems = %v", problems)
	}
}
