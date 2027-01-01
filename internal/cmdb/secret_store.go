package cmdb

import (
	"context"
	"fmt"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

// secretRow is the storage shape of cmdb_secret. Sealed is only ever read by
// GetSecretSealed; every other query leaves it out of the projection.
type secretRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	CIKey       string           `json:"ci_key"`
	Name        string           `json:"name"`
	Kind        string           `json:"kind"`
	Sealed      string           `json:"sealed,omitempty"`
	Fingerprint string           `json:"fingerprint"`
	Rev         int              `json:"rev"`
	CreatedAt   time.Time        `json:"created_at"`
	CreatedBy   string           `json:"created_by"`
	UpdatedAt   time.Time        `json:"updated_at"`
	UpdatedBy   string           `json:"updated_by"`
}

func (r secretRow) meta() SecretMeta {
	return SecretMeta{
		Name: r.Name, Kind: r.Kind, Fingerprint: r.Fingerprint, Rev: r.Rev,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
		UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

// CreateSecret inserts a new secret row. A unique-index violation (another
// writer created the same ci_key + name first) maps to ErrConflict.
func (s *Store) CreateSecret(ctx context.Context, row secretRow) (secretRow, error) {
	vars := map[string]any{
		"ci": row.CIKey, "name": row.Name, "kind": row.Kind, "sealed": row.Sealed,
		"fp": row.Fingerprint, "rev": row.Rev,
		"createdAt": row.CreatedAt, "createdBy": row.CreatedBy,
		"updatedAt": row.UpdatedAt, "updatedBy": row.UpdatedBy,
	}
	rows, err := store.QueryMany[secretRow](ctx, s.db,
		`CREATE cmdb_secret CONTENT { ci_key: $ci, name: $name, kind: $kind, sealed: $sealed,
			fingerprint: $fp, rev: $rev, created_at: $createdAt, created_by: $createdBy,
			updated_at: $updatedAt, updated_by: $updatedBy };`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return secretRow{}, fmt.Errorf("%w: 密钥 %s/%s 已存在", ErrConflict, row.CIKey, row.Name)
		}
		return secretRow{}, err
	}
	if len(rows) == 0 {
		return secretRow{}, fmt.Errorf("创建密钥 %s/%s 后未返回行", row.CIKey, row.Name)
	}
	return rows[0], nil
}

// UpdateSecret rotates an existing secret: replaces kind / sealed /
// fingerprint and bumps rev. ErrNotFound when the entry does not exist.
func (s *Store) UpdateSecret(ctx context.Context, ciKey, name, kind, sealed, fingerprint, actor string, now time.Time) (secretRow, error) {
	rows, err := store.QueryMany[secretRow](ctx, s.db,
		`UPDATE cmdb_secret SET kind = $kind, sealed = $sealed, fingerprint = $fp, rev = rev + 1,
			updated_at = $now, updated_by = $actor
		 WHERE ci_key = $ci AND name = $name RETURN AFTER;`,
		map[string]any{"ci": ciKey, "name": name, "kind": kind, "sealed": sealed, "fp": fingerprint, "now": now, "actor": actor})
	if err != nil {
		return secretRow{}, err
	}
	if len(rows) == 0 {
		return secretRow{}, fmt.Errorf("%w: 密钥 %s/%s", ErrNotFound, ciKey, name)
	}
	return rows[0], nil
}

// GetSecretSealed returns the row including the sealed ciphertext. It is the
// only reader of `sealed` and is used solely by ResolveSecret.
func (s *Store) GetSecretSealed(ctx context.Context, ciKey, name string) (secretRow, error) {
	rows, err := store.QueryMany[secretRow](ctx, s.db,
		`SELECT * FROM cmdb_secret WHERE ci_key = $ci AND name = $name LIMIT 1;`,
		map[string]any{"ci": ciKey, "name": name})
	if err != nil {
		return secretRow{}, err
	}
	if len(rows) == 0 {
		return secretRow{}, fmt.Errorf("%w: 密钥 %s/%s", ErrNotFound, ciKey, name)
	}
	return rows[0], nil
}

// ListSecrets returns metadata rows of one CI ordered by name. The
// projection deliberately excludes `sealed`.
func (s *Store) ListSecrets(ctx context.Context, ciKey string) ([]secretRow, error) {
	return store.QueryMany[secretRow](ctx, s.db,
		`SELECT ci_key, name, kind, fingerprint, rev, created_at, created_by, updated_at, updated_by
		 FROM cmdb_secret WHERE ci_key = $ci ORDER BY name ASC;`,
		map[string]any{"ci": ciKey})
}

// DeleteSecret removes one secret row and returns what was deleted.
func (s *Store) DeleteSecret(ctx context.Context, ciKey, name string) (secretRow, error) {
	rows, err := store.QueryMany[secretRow](ctx, s.db,
		`DELETE cmdb_secret WHERE ci_key = $ci AND name = $name RETURN BEFORE;`,
		map[string]any{"ci": ciKey, "name": name})
	if err != nil {
		return secretRow{}, err
	}
	if len(rows) == 0 {
		return secretRow{}, fmt.Errorf("%w: 密钥 %s/%s", ErrNotFound, ciKey, name)
	}
	return rows[0], nil
}
