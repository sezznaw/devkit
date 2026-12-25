package cmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureStdStreams(t *testing.T, stdin string, fn func()) (stdout, stderr string) {
	t.Helper()
	origIn, origOut, origErr := os.Stdin, os.Stdout, os.Stderr
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = inW.WriteString(stdin)
	_ = inW.Close()

	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin, os.Stdout, os.Stderr = inR, outW, errW
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = origIn, origOut, origErr
	}()

	var outBuf, errBuf bytes.Buffer
	doneOut := make(chan struct{})
	doneErr := make(chan struct{})
	go func() {
		_, _ = io.Copy(&outBuf, outR)
		close(doneOut)
	}()
	go func() {
		_, _ = io.Copy(&errBuf, errR)
		close(doneErr)
	}()

	fn()
	_ = outW.Close()
	_ = errW.Close()
	<-doneOut
	<-doneErr
	_ = inR.Close()
	_ = outR.Close()
	_ = errR.Close()
	return outBuf.String(), errBuf.String()
}

func TestAuthWarnsWhenGoNotInstalledInsteadOfClaimingGoPrivateSet(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir()) // empty PATH: no `go` binary

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/user" && r.Header.Get("PRIVATE-TOKEN") == "glpat-123" {
			_, _ = w.Write([]byte(`{"username":"alice","name":"Alice"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldStdin := authFlags.tokenStdin
	authFlags.tokenStdin = true
	defer func() { authFlags.tokenStdin = oldStdin }()

	var runErr error
	stdout, stderr := captureStdStreams(t, "glpat-123\n", func() {
		authCmd.SetContext(context.Background())
		authCmd.SetArgs([]string{srv.URL})
		runErr = authCmd.RunE(authCmd, []string{srv.URL})
	})
	if runErr != nil {
		t.Fatalf("authCmd failed: %v", runErr)
	}
	if strings.Contains(stdout, "; GOPRIVATE=") {
		t.Fatalf("auth falsely claimed GOPRIVATE was set without Go installed:\nstdout=%s", stdout)
	}
	if !strings.Contains(stderr, "GOPRIVATE was not set") {
		t.Fatalf("expected explicit GOPRIVATE warning on stderr, got:\nstderr=%s", stderr)
	}
}

func TestConfigSetDoesNotPersistEnvTokenOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DEVKIT_GITHUB_TOKEN", "ghp_env_only_secret")

	if err := configSetCmd.RunE(configSetCmd, []string{"module_prefix", "acme.com/shop"}); err != nil {
		t.Fatalf("config set failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".devkit", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ghp_env_only_secret") {
		t.Fatalf("config set persisted DEVKIT_GITHUB_TOKEN into config.yaml:\n%s", raw)
	}
}
