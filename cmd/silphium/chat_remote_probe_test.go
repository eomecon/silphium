package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbeRemoteDBProxy(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		wantOK         bool
		wantAuthFailed bool
	}{
		{name: "available", status: http.StatusOK, wantOK: true},
		{name: "older gateway without proxy", status: http.StatusNotFound},
		{name: "auth rejected", status: http.StatusUnauthorized, wantAuthFailed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotToken string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/remote/db/health" {
					t.Errorf("path = %q, want /api/remote/db/health", r.URL.Path)
				}
				gotToken = r.Header.Get("X-Silphium-Token")
				w.WriteHeader(tc.status)
			}))
			defer ts.Close()

			ok, authFail, _ := probeRemoteDBProxy(context.Background(), ts.URL, "gw-secret")
			if ok != tc.wantOK || authFail != tc.wantAuthFailed {
				t.Errorf("probe = (ok=%v, authFail=%v), want (%v, %v)", ok, authFail, tc.wantOK, tc.wantAuthFailed)
			}
			if gotToken != "gw-secret" {
				t.Errorf("token = %q, want gw-secret", gotToken)
			}
		})
	}
}
