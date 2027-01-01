package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/cmdb"
)

func (s *stubCMDBService) SetSecret(_ context.Context, actor, ciKey, name, kind, value string) (cmdb.SecretMeta, error) {
	s.lastSecretActor, s.lastSecretCI = actor, ciKey
	s.lastSecret = cmdb.SecretInput{Name: name, Kind: kind, Value: value}
	if s.secretErr != nil {
		return cmdb.SecretMeta{}, s.secretErr
	}
	meta := cmdb.SecretMeta{Name: name, Kind: kind, Fingerprint: "0123456789abcdef", Rev: 1}
	s.secrets = append(s.secrets, meta)
	return meta, nil
}

func (s *stubCMDBService) ListSecrets(_ context.Context, ciKey string) ([]cmdb.SecretMeta, error) {
	s.lastSecretCI = ciKey
	if s.secretErr != nil {
		return nil, s.secretErr
	}
	return s.secrets, nil
}

func (s *stubCMDBService) DeleteSecret(_ context.Context, actor, ciKey, name string) error {
	s.lastSecretActor, s.lastSecretCI = actor, ciKey
	if s.secretErr != nil {
		return s.secretErr
	}
	s.secrets = nil
	return nil
}

func doSecretRequest(t *testing.T, h http.Handler, method, path, body string, header map[string]string) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestCMDBSecretListReturnsMetadataOnly(t *testing.T) {
	stub := &stubCMDBService{secrets: []cmdb.SecretMeta{{
		Name: "db_password", Kind: cmdb.SecretKindPassword, Fingerprint: "0123456789abcdef", Rev: 2,
	}}}
	h := newCMDBTestHandler(stub)

	status, raw := doSecretRequest(t, h, http.MethodGet, "/api/cmdb/cis/service:order-api/secrets", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, raw)
	}
	if stub.lastSecretCI != "service:order-api" {
		t.Errorf("ci key passed = %q", stub.lastSecretCI)
	}
	body := decodeBody(t, raw)
	items, ok := body["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
	item := items[0].(map[string]any)
	if item["name"] != "db_password" || item["fingerprint"] != "0123456789abcdef" {
		t.Errorf("item = %v", item)
	}
	for _, forbidden := range []string{"value", "sealed", "ciphertext"} {
		if _, exists := item[forbidden]; exists {
			t.Errorf("metadata item leaked %q: %v", forbidden, item)
		}
	}
}

func TestCMDBSecretListEmptyIsArray(t *testing.T) {
	h := newCMDBTestHandler(&stubCMDBService{})
	status, raw := doSecretRequest(t, h, http.MethodGet, "/api/cmdb/cis/service:x/secrets", "", nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, raw)
	}
	if !strings.Contains(string(raw), `"items":[]`) {
		t.Errorf("empty list should be [] not null: %s", raw)
	}
}

func TestCMDBSecretSetAcceptsValueButEchoesMetadataOnly(t *testing.T) {
	stub := &stubCMDBService{}
	h := newCMDBTestHandler(stub)
	const plaintext = "hunter2-super-secret"
	reqBody, _ := json.Marshal(map[string]string{"name": "db_password", "kind": "password", "value": plaintext})

	status, raw := doSecretRequest(t, h, http.MethodPost, "/api/cmdb/cis/service:order-api/secrets", string(reqBody),
		map[string]string{"X-Silphium-Actor": "cli"})
	if status != http.StatusOK {
		t.Fatalf("status = %d body=%s", status, raw)
	}
	if stub.lastSecret.Value != plaintext || stub.lastSecret.Name != "db_password" || stub.lastSecret.Kind != "password" {
		t.Errorf("service input = %+v", stub.lastSecret)
	}
	if stub.lastSecretCI != "service:order-api" || stub.lastSecretActor != "cli" {
		t.Errorf("ci=%q actor=%q", stub.lastSecretCI, stub.lastSecretActor)
	}
	if strings.Contains(string(raw), plaintext) {
		t.Fatalf("response echoed the plaintext: %s", raw)
	}
	if strings.Contains(string(raw), "sealed") {
		t.Fatalf("response carried sealed data: %s", raw)
	}
	body := decodeBody(t, raw)
	meta, ok := body["secret"].(map[string]any)
	if !ok {
		t.Fatalf("missing secret envelope: %s", raw)
	}
	if meta["name"] != "db_password" || meta["fingerprint"] != "0123456789abcdef" || meta["rev"] != float64(1) {
		t.Errorf("secret meta = %v", meta)
	}
	if stub.lastSecret.String() == "" || strings.Contains(stub.lastSecret.GoString(), plaintext) {
		t.Errorf("SecretInput formatting leaked plaintext: %q / %q", stub.lastSecret.String(), stub.lastSecret.GoString())
	}
}

func TestCMDBSecretErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantKind   string
	}{
		{"validation", cmdb.ErrValidation, http.StatusBadRequest, "validation"},
		{"not_found", cmdb.ErrNotFound, http.StatusNotFound, "not_found"},
		{"retired", cmdb.ErrRetired, http.StatusConflict, "retired"},
		{"secret_unavailable", cmdb.ErrSecretUnavailable, http.StatusServiceUnavailable, "secret_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubCMDBService{secretErr: tc.err}
			h := newCMDBTestHandler(stub)
			reqBody, _ := json.Marshal(map[string]string{"name": "db_password", "kind": "password", "value": "x"})
			status, raw := doSecretRequest(t, h, http.MethodPost, "/api/cmdb/cis/service:x/secrets", string(reqBody), nil)
			if status != tc.wantStatus {
				t.Fatalf("status = %d want %d body=%s", status, tc.wantStatus, raw)
			}
			body := decodeBody(t, raw)
			if body["kind"] != tc.wantKind {
				t.Errorf("kind = %v want %s", body["kind"], tc.wantKind)
			}
			if strings.Contains(string(raw), `"x"`) {
				t.Errorf("error body echoed value: %s", raw)
			}
		})
	}
}

func TestCMDBSecretSetRejectsBadAndOversizeBody(t *testing.T) {
	h := newCMDBTestHandler(&stubCMDBService{})
	status, _ := doSecretRequest(t, h, http.MethodPost, "/api/cmdb/cis/service:x/secrets", `{"name":`, nil)
	if status != http.StatusBadRequest {
		t.Errorf("bad JSON status = %d", status)
	}
	big := strings.Repeat("a", cmdbSecretBodyLimit+16)
	reqBody, _ := json.Marshal(map[string]string{"name": "db_password", "kind": "password", "value": big})
	status, raw := doSecretRequest(t, h, http.MethodPost, "/api/cmdb/cis/service:x/secrets", string(reqBody), nil)
	if status != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize status = %d body=%s", status, raw[:min(len(raw), 120)])
	}
}

func TestCMDBSecretDeleteAndMethodNotAllowed(t *testing.T) {
	stub := &stubCMDBService{}
	h := newCMDBTestHandler(stub)
	status, raw := doSecretRequest(t, h, http.MethodDelete, "/api/cmdb/cis/service:order-api/secrets/db_password", "", nil)
	if status != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", status, raw)
	}
	if stub.lastSecretCI != "service:order-api" || stub.lastSecretActor != cmdb.ActorUnattributed {
		t.Errorf("delete args ci=%q actor=%q", stub.lastSecretCI, stub.lastSecretActor)
	}
	body := decodeBody(t, raw)
	if body["deleted"] != true {
		t.Errorf("body = %v", body)
	}

	stub.secretErr = cmdb.ErrNotFound
	status, _ = doSecretRequest(t, h, http.MethodDelete, "/api/cmdb/cis/service:order-api/secrets/nope", "", nil)
	if status != http.StatusNotFound {
		t.Errorf("missing delete status = %d", status)
	}

	stub.secretErr = nil
	status, _ = doSecretRequest(t, h, http.MethodPut, "/api/cmdb/cis/service:order-api/secrets", "{}", nil)
	if status != http.StatusMethodNotAllowed {
		t.Errorf("PUT status = %d want 405", status)
	}

	// Secrets routes must stay off when the service is not wired.
	h = newCMDBTestHandler(nil)
	status, _ = doSecretRequest(t, h, http.MethodGet, "/api/cmdb/cis/service:order-api/secrets", "", nil)
	if status != http.StatusServiceUnavailable {
		t.Errorf("unwired list status = %d", status)
	}
	stub2 := &stubCMDBService{secretErr: cmdb.ErrNotFound}
	h = newCMDBTestHandler(stub2)
	reqBody := bytes.NewBufferString(`{"name":"a","kind":"password","value":"v"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/cmdb/cis/service:x/secrets", reqBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !errors.Is(stub2.secretErr, cmdb.ErrNotFound) {
		t.Errorf("setup drift: code=%d", rec.Code)
	}
}
