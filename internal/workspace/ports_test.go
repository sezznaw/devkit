package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAllocatePort(t *testing.T) {
	dir := t.TempDir()
	p, assigned, err := AllocatePort(dir, "ser-api", true)
	if err != nil || p != 8080 || !assigned {
		t.Fatalf("first api: %d %v %v", p, assigned, err)
	}
	p, _, _ = AllocatePort(dir, "ser-user", false)
	if p != 8100 {
		t.Fatalf("first rpc: %d", p)
	}
	p, _, _ = AllocatePort(dir, "ser-vendor", false)
	if p != 8110 {
		t.Fatalf("second rpc: %d", p)
	}
	p, assigned, _ = AllocatePort(dir, "ser-user", false)
	if p != 8100 || assigned {
		t.Fatalf("existing: %d %v", p, assigned)
	}
	p, _, _ = AllocatePort(dir, "web-admin-api", true)
	if p != 8120 {
		t.Fatalf("second api takes a block: %d", p)
	}
	data, _ := os.ReadFile(filepath.Join(dir, PortsFile))
	want := "ports:\n  ser-api: 8080\n  ser-user: 8100\n  ser-vendor: 8110\n  web-admin-api: 8120\n"
	if !strings.HasSuffix(string(data), want) {
		t.Errorf("file:\n%s", data)
	}
	// A hand-edited table with comments and gaps is honoured.
	os.WriteFile(filepath.Join(dir, PortsFile), []byte("# x\nports:\n  a: 8100   # taken\n  b: 8120\n"), 0o644)
	p, _, _ = AllocatePort(dir, "c", false)
	if p != 8110 {
		t.Fatalf("gap reused: %d", p)
	}
}

func TestRecordPortAndLoadPortsValidation(t *testing.T) {
	dir := t.TempDir()
	assigned, err := RecordPort(dir, "ser-member", 8100)
	if err != nil || !assigned {
		t.Fatalf("RecordPort = %v, %v", assigned, err)
	}
	// Idempotent for the same service and port.
	if assigned, err := RecordPort(dir, "ser-member", 8100); err != nil || assigned {
		t.Fatalf("idempotent RecordPort = %v, %v", assigned, err)
	}
	// Colliding port or port inside 8100-8109 block is rejected.
	if _, err := RecordPort(dir, "ser-wallet", 8100); err == nil {
		t.Fatal("expected duplicate port rejection")
	}
	if _, err := RecordPort(dir, "ser-wallet", 8101); err == nil {
		t.Fatal("expected reserved block collision rejection")
	}
	// Next auto-allocated service gets 8110, not 8100!
	p, _, err := AllocatePort(dir, "ser-wallet", false)
	if err != nil || p != 8110 {
		t.Fatalf("AllocatePort after RecordPort(8100) = %d, %v; want 8110", p, err)
	}

	for name, bad := range map[string]string{
		"conflict": "ports:\n<<<<<<< HEAD\n  a: 8100\n=======\n  b: 8100\n>>>>>>> main\n",
		"dup-svc":  "ports:\n  a: 8100\n  a: 8110\n",
		"dup-port": "ports:\n  a: 8100\n  b: 8100\n",
		"garbage":  "ports:\n  not-a-kv-line\n",
		"outofrng": "ports:\n  a: 70000\n",
	} {
		d := t.TempDir()
		os.WriteFile(filepath.Join(d, PortsFile), []byte(bad), 0o644)
		if _, err := LoadPorts(d); err == nil {
			t.Errorf("%s: expected LoadPorts to reject:\n%s", name, bad)
		}
	}
}
