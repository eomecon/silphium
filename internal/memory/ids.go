package memory

import (
	"fmt"
	"strings"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// recordID is the SDK's record id. The alias keeps the table's row types short
// without losing its CBOR decoding.
type recordID = models.RecordID

// idString formats a link, tolerating the nil SurrealDB returns for NONE: a
// memory without a source turn is legal (a hand-written note), not an error.
func idString(id *recordID) string {
	if id == nil || id.ID == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

// recordRef accepts either a bare row id ("4pjyt8s") or a full one
// ("memory:4pjyt8s") and returns what type::record() needs. Humans copy ids out
// of lists and strip the table prefix about half the time, and type::record
// cannot cast a bare id, so every entry point normalises instead of trusting
// the caller's shape.
func recordRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, ":") {
		return id
	}
	return "memory:" + id
}
