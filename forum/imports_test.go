/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package forum

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The forum package imports no Agency package but its own forumfs and the
// stdlib-only internal/mergepatch, and forumfs imports nothing, so config can
// name the forum's folders without depending on the forum.
func TestForumImportsNoAgencyPackage(t *testing.T) {
	const module = "go.bison9.com/agency/"
	for dir, allowed := range map[string]map[string]bool{
		".":       {module + "forum/forumfs": true, module + "internal/mergepatch": true},
		"forumfs": {},
	} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range parsed.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if dir == "forumfs" || (strings.HasPrefix(path, module) && !allowed[path]) {
					t.Errorf("%s imports %s", f, path)
				}
			}
		}
	}
}
