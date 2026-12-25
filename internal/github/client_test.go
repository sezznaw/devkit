package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientFallsBackAnonymouslyOnStaleToken401(t *testing.T) {
	var calls atomic.Int32
	publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"schema":1}`))
	}))
	defer publicSrv.Close()

	c := NewWithBase(publicSrv.URL, publicSrv.URL, "ghp_expired_token")
	got, err := c.RawFile(context.Background(), "devkit-infra/devkit-registry", "registry.json", "main")
	if err != nil {
		t.Fatalf("expected anonymous fallback on public repo, got %v", err)
	}
	if string(got) != `{"schema":1}` || calls.Load() != 2 {
		t.Fatalf("got=%q calls=%d", got, calls.Load())
	}

	// Private repository (anonymous request also fails): return actionable 401 guidance.
	privateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer privateSrv.Close()

	priv := NewWithBase(privateSrv.URL, privateSrv.URL, "ghp_expired_token")
	_, err = priv.RawFile(context.Background(), "devkit-infra/private-registry", "registry.json", "main")
	if err == nil || !strings.Contains(err.Error(), "devkit config set github_token") {
		t.Fatalf("expected actionable 401 guidance, got %v", err)
	}
}
