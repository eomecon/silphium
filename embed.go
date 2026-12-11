// Package silphium holds assets compiled into the binary.
package silphium

import _ "embed"

// SchemaV1 is the initial schema, applied by internal/store.
//
//go:embed schema/0001_init.surql
var SchemaV1 string
