package gateway

import (
	"context"
	"errors"
	"net/http"

	"github.com/eomecon/silphium/internal/cmdb"
)

// cmdbSecretBodyLimit caps one secret write request body: a 64 KiB value plus
// the small JSON envelope. Anything larger is rejected before decoding.
const cmdbSecretBodyLimit = cmdb.MaxSecretValueBytes + 8<<10

// cmdbSecretWriteRequest is the POST /api/cmdb/cis/{key}/secrets body. The
// value arrives here once from the local terminal (hidden prompt or stdin)
// and goes straight into cmdb.Service.SetSecret; it is never echoed back,
// logged, or written to the event detail.
type cmdbSecretWriteRequest struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// handleCMDBSecretMethodNotAllowed answers every verb without a handler on
// the secret routes with 405 instead of falling through to "/" (404).
func handleCMDBSecretMethodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// GET /api/cmdb/cis/{key}/secrets — metadata only (name / kind / fingerprint
// / rev / timestamps). The value and ciphertext never leave the store here.
func (s *Server) handleCMDBListSecrets(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	key := r.PathValue("key")
	var items []cmdb.SecretMeta
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var lerr error
		items, lerr = s.cmdb.ListSecrets(ctx, key)
		return lerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if items == nil {
		items = []cmdb.SecretMeta{}
	}
	payload := map[string]any{"items": items}
	if warning != "" {
		payload["warning"] = warning
	}
	writeAPIJSON(w, http.StatusOK, payload)
}

// POST /api/cmdb/cis/{key}/secrets — create or rotate one secret. Deliberately
// HTTP-only: there is no MCP tool and no web form for this route, so the
// value is typed into the local CLI (hidden prompt or --from-stdin) and never
// passes through a chat prompt. The response carries metadata only.
func (s *Server) handleCMDBSetSecret(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	key := r.PathValue("key")
	r.Body = http.MaxBytesReader(w, r.Body, cmdbSecretBodyLimit)
	var in cmdbSecretWriteRequest
	if err := decodeAccessBody(r, &in, true); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := cmdbActorFromRequest(r)
	var meta cmdb.SecretMeta
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var serr error
		meta, serr = s.cmdb.SetSecret(ctx, actor, key, in.Name, in.Kind, in.Value)
		return serr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	payload := map[string]any{"secret": meta}
	if warning != "" {
		payload["warning"] = warning
	}
	writeAPIJSON(w, http.StatusOK, payload)
}

// DELETE /api/cmdb/cis/{key}/secrets/{name} — remove one secret.
func (s *Server) handleCMDBDeleteSecret(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	key, name := r.PathValue("key"), r.PathValue("name")
	actor := cmdbActorFromRequest(r)
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		return s.cmdb.DeleteSecret(ctx, actor, key, name)
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	payload := map[string]any{"deleted": true}
	if warning != "" {
		payload["warning"] = warning
	}
	writeAPIJSON(w, http.StatusOK, payload)
}
