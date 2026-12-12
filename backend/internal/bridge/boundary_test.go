package bridge

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The bridge runs inside Core but cannot depend on the host, plugin SDK,
// networking, storage, pricing or schedulers. Read imports without invoking Go.
func TestBridgeDependencyBoundary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			switch path {
			case "github.com/DevilGenius/airgate-sdk/protocol", "github.com/DevilGenius/airgate-sdk/protocol/generation", "net/url":
				continue
			}
			root, _, _ := strings.Cut(path, "/")
			if strings.Contains(root, ".") || root == "net" || root == "os" || root == "database" {
				t.Errorf("%s: host dependency %s in protocol bridge", file, path)
			}
		}
	}
}
