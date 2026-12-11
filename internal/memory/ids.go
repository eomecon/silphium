package memory

import (
	"fmt"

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
