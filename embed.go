// Package silphium holds assets compiled into the binary.
package silphium

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
)

// schemaFS carries the numbered migrations. Embedding the directory rather than
// one variable per file keeps the files and their apply order in a single place:
// adding schema/0003_*.surql is enough, nothing else has to remember it.
//
//go:embed schema/*.surql
var schemaFS embed.FS

// Migration is one numbered schema file.
type Migration struct {
	Name string // path inside the module, e.g. schema/0002_turn_interrupted.surql
	SQL  string
}

// Migrations returns every embedded schema file, ordered by file name. The
// numeric prefix makes lexicographic order the apply order.
func Migrations() ([]Migration, error) {
	names, err := fs.Glob(schemaFS, "schema/*.surql")
	if err != nil {
		return nil, fmt.Errorf("读取 schema 文件列表失败: %w", err)
	}
	sort.Strings(names)

	migrations := make([]Migration, 0, len(names))
	for _, name := range names {
		data, err := schemaFS.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("读取 %s 失败: %w", name, err)
		}
		migrations = append(migrations, Migration{Name: name, SQL: string(data)})
	}
	return migrations, nil
}
