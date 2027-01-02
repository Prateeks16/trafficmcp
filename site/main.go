// Command site makes the website: the front page, and the guide and the
// changelog from their Markdown files. It is a module of its own, so that
// trafficmcp itself does not depend on a Markdown library.
//
//	go run . OUTPUT_FOLDER
package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

//go:embed *.html static
var files embed.FS

const repository = "https://github.com/Prateeks16/trafficmcp"

// A page is a Markdown file of the repository that becomes a page here.
type page struct {
	File, Path, Title, Description string

	Root     string // the way back to the front page
	Headings []heading
	Body     template.HTML
}

type heading struct{ ID, Text string }

var pages = []page{
	{File: "GUIDE.md", Path: "guide", Title: "Guide", Description: "How to get traffic into trafficmcp, connect a coding agent, and use rules, breakpoints and HAR files."},
	{File: "CHANGELOG.md", Path: "changelog", Title: "Changelog", Description: "What is new in each version of trafficmcp."},
}

// copied are files that the pages share with the program and the README.
var copied = map[string]string{
	"web/ui/fonts/geist.woff2":         "fonts/geist.woff2",
	"web/ui/fonts/geist-mono.woff2":    "fonts/geist-mono.woff2",
	"web/ui/fonts/OFL.txt":             "fonts/OFL.txt",
	"web/ui/icon.svg":                  "icon.svg",
	".github/images/compare-dark.png":  "compare-dark.png",
	".github/images/compare-light.png": "compare-light.png",
	"GUIDE.md":                         "guide.md", // for agents, see llms.txt
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run . OUTPUT_FOLDER")
	}
	if err := build("..", os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func build(repo, out string) error {
	templates, err := template.ParseFS(files, "*.html")
	if err != nil {
		return err
	}
	for from, to := range copied {
		content, err := os.ReadFile(filepath.Join(repo, from))
		if err == nil {
			err = write(filepath.Join(out, to), content)
		}
		if err != nil {
			return err
		}
	}
	static, err := fs.Sub(files, "static")
	if err != nil {
		return err
	}
	err = fs.WalkDir(static, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(static, path)
		if err != nil {
			return err
		}
		return write(filepath.Join(out, path), content)
	})
	if err != nil {
		return err
	}
	for _, p := range pages {
		source, err := os.ReadFile(filepath.Join(repo, p.File))
		if err != nil {
			return err
		}
		p.Root = "../"
		if p.Body, p.Headings, err = render(source); err != nil {
			return fmt.Errorf("%s: %w", p.File, err)
		}
		if err := execute(templates, "page.html", filepath.Join(out, p.Path, "index.html"), p); err != nil {
			return err
		}
	}
	return errors.Join(
		execute(templates, "index.html", filepath.Join(out, "index.html"), page{Root: "./"}),
		// GitHub Pages serves this at any address, so its links cannot be relative.
		execute(templates, "404.html", filepath.Join(out, "404.html"), page{Title: "Not found", Root: "/trafficmcp/"}),
	)
}

func execute(templates *template.Template, name, path string, data page) error {
	var html bytes.Buffer
	if err := templates.ExecuteTemplate(&html, name, data); err != nil {
		return err
	}
	return write(path, html.Bytes())
}

func write(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0644)
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// render turns Markdown into HTML, with the same anchors as on GitHub.
func render(source []byte) (template.HTML, []heading, error) {
	var headings []heading
	used := make(map[string]int)
	document := markdown.Parser().Parse(text.NewReader(source))
	err := ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := node.(type) {
		case *ast.Heading:
			title := plain(node, source)
			id := anchor(title)
			used[id]++
			if n := used[id]; n > 1 {
				id = fmt.Sprintf("%s-%d", id, n-1)
			}
			node.SetAttributeString("id", []byte(id))
			if node.Level == 2 {
				headings = append(headings, heading{id, title})
			}
		case *ast.Link:
			node.Destination = []byte(link(string(node.Destination)))
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", nil, err
	}
	var html bytes.Buffer
	err = markdown.Renderer().Render(&html, source, document)
	return template.HTML(html.String()), headings, err
}

// plain is the text of a heading, without its Markdown.
func plain(node ast.Node, source []byte) string {
	var out strings.Builder
	ast.Walk(node, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
		if t, ok := child.(*ast.Text); ok && entering {
			out.Write(t.Segment.Value(source))
		}
		return ast.WalkContinue, nil
	})
	return out.String()
}

var notInAnchor = regexp.MustCompile(`[^\p{L}\p{N}_ -]`)

func anchor(title string) string {
	return strings.ReplaceAll(notInAnchor.ReplaceAllString(strings.ToLower(title), ""), " ", "-")
}

// link makes a link between files of the repository work on a page here.
func link(to string) string {
	file, fragment, found := strings.Cut(to, "#")
	if found {
		fragment = "#" + fragment
	}
	if file == "" || strings.Contains(file, ":") {
		return to
	}
	for _, p := range pages {
		if file == p.File {
			return "../" + p.Path + "/" + fragment
		}
	}
	if to == "README.md" {
		return "../"
	}
	return repository + "/blob/main/" + file + fragment
}
