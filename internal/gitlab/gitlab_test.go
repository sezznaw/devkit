package gitlab

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClientRefusesPlainHTTPAndCrossHostTokenRedirect(t *testing.T) {
	c := New("http://gitlab.example.com", "glpat-secret")
	if _, err := c.User(context.Background()); err == nil {
		t.Fatal("expected plain http non-loopback GitLab host to be rejected")
	}

	var leaked atomic.Bool
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "" || r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
		_, _ = w.Write([]byte(`{"username":"evil"}`))
	}))
	defer attacker.Close()

	gitlabSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, attacker.URL+"/api/v4/user", http.StatusFound)
	}))
	defer gitlabSrv.Close()

	localClient := New(gitlabSrv.URL, "glpat-secret")
	if _, err := localClient.User(context.Background()); err == nil {
		t.Fatal("expected cross-host redirect to be rejected")
	}
	if leaked.Load() {
		t.Fatal("PRIVATE-TOKEN leaked across cross-host redirect")
	}

	// Same-host redirect remains allowed.
	var sameHost *httptest.Server
	sameHost = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" {
			http.Redirect(w, r, sameHost.URL+"/api/v4/user2", http.StatusFound)
			return
		}
		if r.Header.Get("PRIVATE-TOKEN") != "glpat-secret" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"username":"alice","name":"Alice"}`))
	}))
	defer sameHost.Close()

	u, err := New(sameHost.URL, "glpat-secret").User(context.Background())
	if err != nil || u.Username != "alice" {
		t.Fatalf("same-host redirect failed: user=%+v err=%v", u, err)
	}
}
