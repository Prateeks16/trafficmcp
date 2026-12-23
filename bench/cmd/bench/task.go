package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// task is one benchmark task: an app with a planted bug, a bug report and a
// reproducer. Its folder holds task.json, instruction.md, bug.patch and repro/.
type task struct {
	ID         string `json:"id"`
	App        string `json:"app"`
	Title      string `json:"title"`
	Difficulty string `json:"difficulty"`
	// Group is "traffic" for bugs in how the program deals with a service,
	// which the traffic shows directly, "hidden-cause" for such bugs that the
	// report, the program's output and its code say nothing about, and
	// "control" for the others.
	Group     string   `json:"group"`
	HideTests []string `json:"hide_tests"` // tests of the app that would point straight at the bug
	Report    string   `json:"-"`          // instruction.md
	dir       string
}

// marker is written into every prepared task folder, so that prepare only
// ever deletes folders it made itself.
const marker = ".bench-task"

func loadTasks(root string) ([]*task, error) {
	dirs, err := filepath.Glob(filepath.Join(root, "tasks", "*", "task.json"))
	if err != nil {
		return nil, err
	}
	var tasks []*task
	for _, file := range dirs {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		t := &task{dir: filepath.Dir(file)}
		if err := json.Unmarshal(data, t); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		report, err := os.ReadFile(filepath.Join(t.dir, "instruction.md"))
		if err != nil {
			return nil, err
		}
		t.Report = strings.TrimSpace(string(report))
		tasks = append(tasks, t)
	}
	return tasks, nil
}

// pick returns the tasks named in a comma-separated list, or all for "all".
func pick(tasks []*task, names string) ([]*task, error) {
	if names == "" || names == "all" {
		return tasks, nil
	}
	var out []*task
	for _, name := range strings.Split(names, ",") {
		i := slices.IndexFunc(tasks, func(t *task) bool { return t.ID == strings.TrimSpace(name) })
		if i < 0 {
			return nil, fmt.Errorf("no task %q", name)
		}
		out = append(out, tasks[i])
	}
	return out, nil
}

// prepare makes a task folder: a copy of the app with the bug planted, the
// revealing tests taken out, and the reproducer built into it.
func prepare(root string, t *task, dir string) error {
	if _, err := os.Stat(dir); err == nil {
		if _, err := os.Stat(filepath.Join(dir, marker)); err != nil {
			return fmt.Errorf("%s exists and was not made by bench; not touching it", dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	if err := copyTree(filepath.Join(root, "apps", t.App), dir); err != nil {
		return err
	}
	patch, err := filepath.Abs(filepath.Join(t.dir, "bug.patch"))
	if err != nil {
		return err
	}
	if out, err := gitApply(dir, patch, false); err != nil {
		return fmt.Errorf("planting the bug: %v\n%s", err, out)
	}
	if err := stripTests(dir, t.HideTests); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("made by bench\n"), 0o644); err != nil {
		return err
	}
	return goBuild(root, filepath.Join(dir, exe("repro")), "./tasks/"+t.ID+"/repro")
}

// solve applies the reference fix: the bug patch, backwards.
func solve(t *task, dir string) error {
	patch, err := filepath.Abs(filepath.Join(t.dir, "bug.patch"))
	if err != nil {
		return err
	}
	if out, err := gitApply(dir, patch, true); err != nil {
		return fmt.Errorf("reverting the bug: %v\n%s", err, out)
	}
	return nil
}

// gitApply applies a patch in dir. GIT_CEILING_DIRECTORIES stops git from
// treating a repository around dir as the place the paths start from.
func gitApply(dir, patch string, reverse bool) ([]byte, error) {
	args := []string{"apply", "--whitespace=nowarn"}
	if reverse {
		args = append(args, "-R")
	}
	cmd := exec.Command("git", append(args, patch)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	return cmd.CombinedOutput()
}

func goBuild(root, out, pkg string) error {
	// -trimpath keeps this machine's paths, which lead to the bench's own
	// source, out of the program file.
	cmd := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %v\n%s", pkg, err, output)
	}
	return nil
}

// stripTests removes the named test functions, with their comments, from the
// app's test files.
func stripTests(dir string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	found := map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		comments := ast.NewCommentMap(fset, file, file.Comments)
		kept := file.Decls[:0]
		changed := false
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && slices.Contains(names, fn.Name.Name) {
				found[fn.Name.Name] = true
				changed = true
				continue
			}
			kept = append(kept, decl)
		}
		if !changed {
			return nil
		}
		file.Decls = kept
		dropUnusedImports(file)
		file.Comments = comments.Filter(file).Comments()
		var buf bytes.Buffer
		if err := format.Node(&buf, fset, file); err != nil {
			return err
		}
		return os.WriteFile(path, buf.Bytes(), 0o644)
	})
	if err != nil {
		return err
	}
	for _, name := range names {
		if !found[name] {
			return fmt.Errorf("test %s not found", name)
		}
	}
	return nil
}

// verdict is what check found.
type verdict struct {
	Solved     bool   `json:"solved"`
	TestsOK    bool   `json:"tests_ok"`
	ReproOK    bool   `json:"repro_ok"`
	TestOutput string `json:"test_output,omitempty"`
	ReproOut   string `json:"repro_output,omitempty"`
}

// check grades a task folder. It puts every original test file of the app
// back (the hidden tests come back too, and edits to tests are undone), runs
// the whole test suite, then runs the reproducer without a proxy.
//
// With onlyHidden, only the hidden tests run: enough to see that the bug is
// still there, and much faster than the whole suite.
func check(root string, t *task, dir string, onlyHidden ...bool) (verdict, error) {
	var v verdict
	app := filepath.Join(root, "apps", t.App)
	err := filepath.WalkDir(app, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, _ := filepath.Rel(app, path)
		return copyFile(path, filepath.Join(dir, rel))
	})
	if err != nil {
		return v, err
	}
	args := []string{"test", "-count=1", "-timeout=120s"}
	if len(onlyHidden) > 0 && onlyHidden[0] {
		// A planted bug can make a test hang; it fails just as well after 15 s.
		args = []string{"test", "-count=1", "-timeout=15s", "-run", "^(" + strings.Join(t.HideTests, "|") + ")$"}
	}
	out, err := runIn(dir, 4*time.Minute, nil, "go", append(args, "./...")...)
	v.TestsOK = err == nil
	if !v.TestsOK {
		v.TestOutput = tail(out, 40)
	}
	out, err = runIn(dir, 2*time.Minute, []string{"REPRO_PROXY="}, filepath.Join(dir, exe("repro")))
	v.ReproOK = err == nil && strings.HasSuffix(strings.TrimSpace(out), "ok")
	v.ReproOut = tail(out, 15)
	v.Solved = v.TestsOK && v.ReproOK
	return v, nil
}

// runIn runs a command in dir and returns its combined output.
func runIn(dir string, timeout time.Duration, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		err = errors.Join(err, fmt.Errorf("timed out after %s", timeout))
	}
	return string(out), err
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			if d.Name() == ".bin" || d.Name() == "logs" || d.Name() == ".data" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if name := strings.TrimSuffix(rel, ".exe"); name == filepath.Base(src) {
			// The program itself, left by a go build in the app's folder. It
			// was built without the bug, so its text could give the fix away.
			return nil
		}
		return copyFile(path, filepath.Join(dst, rel))
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// dropUnusedImports removes imports that no code in the file refers to any
// more, after tests were taken out.
func dropUnusedImports(file *ast.File) {
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	var decls []ast.Decl
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.IMPORT {
			decls = append(decls, decl)
			continue
		}
		var specs []ast.Spec
		for _, spec := range gen.Specs {
			imp := spec.(*ast.ImportSpec)
			if name := importName(imp); name == "_" || name == "." || used[name] {
				specs = append(specs, spec)
			}
		}
		if len(specs) > 0 {
			gen.Specs = specs
			decls = append(decls, gen)
		}
	}
	file.Decls = decls
	file.Imports = nil
	for _, decl := range decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			for _, spec := range gen.Specs {
				file.Imports = append(file.Imports, spec.(*ast.ImportSpec))
			}
		}
	}
}

// importName is the name an import is used by: its alias, or the last part of
// its path that is not a major version such as v2.
func importName(imp *ast.ImportSpec) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	parts := strings.Split(strings.Trim(imp.Path.Value, `"`), "/")
	name := parts[len(parts)-1]
	if len(parts) > 1 && len(name) > 1 && name[0] == 'v' && strings.Trim(name[1:], "0123456789") == "" {
		name = parts[len(parts)-2]
	}
	return name
}
