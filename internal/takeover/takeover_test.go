package takeover

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sampleEnv() *Env {
	return &Env{Version: 1, NodeIP: "172.31.41.180",
		Services: []Service{{Name: "ser-auth", Namespace: "sportsbook-dev", ClusterIP: "10.43.128.101", Port: 80, TargetPort: 8120}},
		Infra: []Endpoint{
			{Name: "nacos", Namespace: "sportsbook-dev-infra", ClusterIP: "10.43.243.195", Ports: []int{8848, 9848, 9849}},
			{Name: "mysql", Namespace: "sportsbook-dev-infra", Ports: []int{3306}, Pods: []Pod{{Name: "mysql-0", IP: "10.42.1.29"}}},
			{Name: "redpanda", Namespace: "sportsbook-dev-infra", Ports: []int{9093, 8082}, Pods: []Pod{{Name: "redpanda-0", IP: "10.42.1.38"}}},
			{Name: "seaweedfs", Namespace: "sportsbook-dev-infra", ClusterIP: "10.43.77.254", Ports: []int{8333, 8080}},
			{Name: "redpanda-console", Namespace: "sportsbook-dev-infra", ClusterIP: "10.43.37.191", Ports: []int{8080}},
			{Name: "tempo", Namespace: "monitoring", ClusterIP: "10.43.202.164", Ports: []int{4317, 55680}},
		},
		EnvVars: map[string]string{"NACOS_ADDR": "nacos.sportsbook-dev-infra:8848", "OTEL_EXPORTER_OTLP_ENDPOINT": "tempo.monitoring:4317", "MYSQL_TENANT_A_PASSWORD": "pw", "APP_ENV": "dev"},
	}
}

func TestPlan(t *testing.T) {
	l, err := Plan(sampleEnv(), func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if l.NacosAddr != "127.0.0.1:18848" {
		t.Errorf("nacos: %s", l.NacosAddr)
	}
	want := map[string]string{
		"nacos.sportsbook-dev-infra:8848":                                 "127.0.0.1:18848",
		"nacos.sportsbook-dev-infra.svc.cluster.local:9848":               "127.0.0.1:19848",
		"10.43.243.195:8848":                                              "127.0.0.1:18848",
		"mysql.sportsbook-dev-infra:3306":                                 "127.0.0.1:13306",
		"mysql-0.mysql.sportsbook-dev-infra.svc.cluster.local:3306":       "127.0.0.1:13306",
		"10.42.1.29:3306":                                                 "127.0.0.1:13306",
		"redpanda-0.redpanda.sportsbook-dev-infra.svc.cluster.local:9093": "127.0.0.1:19093",
		"ser-auth.sportsbook-dev:80":                                      "127.0.0.1:9120",
		"10.43.128.101:80":                                                "127.0.0.1:9120",
	}
	for k, v := range want {
		if l.Rewrite[k] != v {
			t.Errorf("rewrite[%s] = %q, want %q", k, l.Rewrite[k], v)
		}
	}
	if l.Services["ser-auth"] != "127.0.0.1:9120" {
		t.Errorf("services: %v", l.Services)
	}
	if l.EnvVars["NACOS_ADDR"] != "127.0.0.1:18848" || l.EnvVars["MYSQL_TENANT_A_PASSWORD"] != "pw" {
		t.Errorf("env: %v", l.EnvVars)
	}
	// Two infrastructure services on 8080: the second moves up.
	a, b := l.Rewrite["seaweedfs.sportsbook-dev-infra:8080"], l.Rewrite["redpanda-console.sportsbook-dev-infra:8080"]
	if a == b || a == "" || b == "" {
		t.Errorf("port collision not resolved: %q %q", a, b)
	}
	if l.Rewrite["tempo.monitoring:55680"] == "" || l.Rewrite["tempo.monitoring:4317"] != "127.0.0.1:14317" {
		t.Errorf("high port handling: 55680 -> %q, 4317 -> %q", l.Rewrite["tempo.monitoring:55680"], l.Rewrite["tempo.monitoring:4317"])
	}
	var mysqlTarget string
	for _, f := range l.Forwards {
		if f.LocalPort == 13306 {
			mysqlTarget = f.Target
		}
	}
	if mysqlTarget != "10.42.1.29:3306" {
		t.Errorf("headless mysql forwards to %q, want the pod", mysqlTarget)
	}
}

func TestPlanMovesNacosPairWhenOneIsTaken(t *testing.T) {
	l, err := Plan(sampleEnv(), func(p int) bool { return p == 18848 || p == 19849 })
	if err != nil {
		t.Fatal(err)
	}
	if l.NacosAddr != "127.0.0.1:18850" || l.Rewrite["nacos.sportsbook-dev-infra:9848"] != "127.0.0.1:19850" {
		t.Errorf("pair: %s / %s", l.NacosAddr, l.Rewrite["nacos.sportsbook-dev-infra:9848"])
	}
	if _, err := Plan(sampleEnv(), func(p int) bool { return true }); err == nil || !strings.Contains(err.Error(), "pair") {
		t.Errorf("all taken: %v", err)
	}
}

func TestRemotePortStableAndInRange(t *testing.T) {
	a, b := RemotePort("ser-member", "alice", 0), RemotePort("ser-member", "alice", 0)
	if a != b || a < 20000 || a >= 30000 {
		t.Errorf("%d %d", a, b)
	}
	if RemotePort("ser-member", "alice", 1) != a+1 {
		t.Error("attempt does not advance")
	}
}

func TestPortOf(t *testing.T) {
	for in, want := range map[string]int{"8100": 8100, ":8100": 8100, "0.0.0.0:8100": 8100} {
		if got, err := PortOf(in); err != nil || got != want {
			t.Errorf("PortOf(%q) = %d %v", in, got, err)
		}
	}
	if _, err := PortOf("x"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestListeningSeesOwnListener(t *testing.T) {
	l, err := newListener()
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	if !Listening(l.port()) {
		t.Errorf("own listener on %d not seen", l.port())
	}
	l.Close()
	if Listening(l.port()) {
		t.Errorf("closed listener on %d still seen", l.port())
	}
}

// A refresh plans with the live layout's ports: the same names keep the same
// local ports even when the environment gained an endpoint earlier in the
// order, and a Service that lists one port twice (TCP and UDP) gets one
// forward.
func TestPlanWithKeepsPortsByName(t *testing.T) {
	env := &Env{NodeIP: "172.31.41.180",
		Services: []Service{{Name: "ser-auth", Namespace: "sportsbook-dev", ClusterIP: "10.43.128.101", Port: 80, TargetPort: 8120}},
		Infra: []Endpoint{
			{Name: "nacos", Namespace: "sportsbook-dev-infra", ClusterIP: "10.43.243.195", Ports: []int{8848, 9848}},
			{Name: "alertmanager-operated", Namespace: "monitoring", Ports: []int{9093, 9094, 9094}, Pods: []Pod{{Name: "am-0", IP: "10.42.1.165"}}},
			{Name: "redpanda", Namespace: "sportsbook-dev-infra", Ports: []int{9093}, Pods: []Pod{{Name: "redpanda-0", IP: "10.42.1.38"}}},
		}}
	free := func(int) bool { return false }
	first, err := Plan(env, free)
	if err != nil {
		t.Fatal(err)
	}
	port := map[string]int{}
	for _, f := range first.Forwards {
		if _, dup := port[f.What]; dup {
			t.Fatalf("%s forwarded twice", f.What)
		}
		port[f.What] = f.LocalPort
	}
	if first.Rewrite["redpanda.sportsbook-dev-infra:9093"] != fmt.Sprintf("127.0.0.1:%d", port["redpanda 9093"]) {
		t.Fatalf("rewrite and forward disagree: %v", first.Rewrite["redpanda.sportsbook-dev-infra:9093"])
	}
	// The environment changes shape: a new endpoint sorts before redpanda and
	// redpanda-0 has a new IP.
	env.Infra = append(env.Infra[:2], append([]Endpoint{{Name: "loki", Namespace: "monitoring", ClusterIP: "10.43.1.1", Ports: []int{9093}}}, env.Infra[2:]...)...)
	env.Infra[len(env.Infra)-1].Pods[0].IP = "10.42.1.99"
	prefer := map[string]int{}
	for _, f := range first.Forwards {
		prefer[f.What] = f.LocalPort
	}
	second, err := PlanWith(env, free, prefer)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range second.Forwards {
		p, ok := prefer[f.What]
		if ok && p != f.LocalPort {
			t.Fatalf("%s moved from %d to %d on refresh", f.What, p, f.LocalPort)
		}
		if !ok {
			for _, q := range prefer {
				if q == f.LocalPort {
					t.Fatalf("new forward %s took a kept port %d", f.What, q)
				}
			}
		}
	}
	if second.Rewrite["10.42.1.99:9093"] != fmt.Sprintf("127.0.0.1:%d", prefer["redpanda 9093"]) {
		t.Fatalf("new Pod IP not on redpanda's port: %v", second.Rewrite["10.42.1.99:9093"])
	}
	if second.NacosAddr != first.NacosAddr {
		t.Fatalf("nacos moved: %s -> %s", first.NacosAddr, second.NacosAddr)
	}
	second.dropPort(prefer["redpanda 9093"])
	if _, ok := second.Rewrite["10.42.1.99:9093"]; ok {
		t.Fatal("dropPort left the entry")
	}
}

func TestTakeoverMarkerContractMatchesKitCommon(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "takeover_marker.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m Marker
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal golden marker: %v", err)
	}
	if m.Version != MarkerVersion || m.Service != "ser-order" || m.Tag != "alice" || m.Env != "dev" || m.PID != 42424 {
		t.Fatalf("unexpected golden marker fields: %+v", m)
	}
	if m.EnvVars["NACOS_PASSWORD"] != "secret" || m.Rewrite["nacos.infra.svc.cluster.local:8848"] != "127.0.0.1:18848" || m.Services["ser-wallet"] != "127.0.0.1:9100" {
		t.Fatalf("unexpected golden marker maps: %+v", m)
	}
	wantHB, _ := time.Parse(time.RFC3339, "2026-12-24T12:00:00Z")
	if !m.Heartbeat.Equal(wantHB) {
		t.Fatalf("heartbeat = %v, want %v", m.Heartbeat, wantHB)
	}
	dir := t.TempDir()
	if err := WriteMarker(dir, m); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(MarkerFile)))
	if err != nil {
		t.Fatal(err)
	}
	var round Marker
	if err := json.Unmarshal(written, &round); err != nil {
		t.Fatal(err)
	}
	if round.Version != MarkerVersion || round.PID != os.Getpid() || round.Service != "ser-order" {
		t.Fatalf("WriteMarker round-trip mismatch: %+v", round)
	}
}

func TestValidateSSHTargetAndServiceRejectFlagInjection(t *testing.T) {
	for _, badTarget := range []string{
		"",
		"-oProxyCommand=touch /tmp/pwn",
		"--option",
		"takeover@-badhost",
		"takeover@host with space",
		"takeover@host;id",
	} {
		if err := ValidateSSHTarget(badTarget); err == nil {
			t.Errorf("accepted unsafe ssh target %q", badTarget)
		}
	}
	for _, goodTarget := range []string{
		"takeover@10.0.0.5",
		"sportsbook.dev-takeover",
		"takeover@[::1]",
	} {
		if err := ValidateSSHTarget(goodTarget); err != nil {
			t.Errorf("rejected valid ssh target %q: %v", goodTarget, err)
		}
	}
	for _, badSvc := range []string{"-oProxyCommand=sh", "../evil", "UPPER", "a;b"} {
		if ValidServiceName(badSvc) || ValidateServiceArg(badSvc) == nil {
			t.Errorf("accepted unsafe service name %q", badSvc)
		}
	}
	if err := ValidateServiceArg(""); err != nil {
		t.Errorf("empty service arg should be valid: %v", err)
	}
	if err := ValidateServiceArg(AllServices); err != nil {
		t.Errorf("AllServices should be valid: %v", err)
	}
}

func TestControlSocketPathStaysUnderUnixSunPathLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sock, err := sockPath("ser-finance-admin-api-very-long-service-name")
	if err != nil {
		t.Fatal(err)
	}
	// OpenSSH appends ".XXXXXXXXXXXXXXXX" (17 bytes) during bind(); total must be < 104 bytes.
	if len(sock)+17 >= 104 {
		t.Fatalf("control socket path %q (%d bytes + 17 = %d) exceeds macOS 104-byte sun_path limit", sock, len(sock), len(sock)+17)
	}
}

func TestRunnerCleanupDoesNotDeleteAnotherProcessMarker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	svcDir := t.TempDir()
	markerPath := filepath.Join(svcDir, filepath.FromSlash(MarkerFile))
	if err := os.MkdirAll(filepath.Dir(markerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate another live process (PID 1 / parent PID) owning the active marker.
	otherPID := os.Getppid()
	if otherPID <= 0 || otherPID == os.Getpid() {
		otherPID = 1
	}
	active := Marker{Version: MarkerVersion, Service: "ser-member", Tag: "alice", Env: "dev", PID: otherPID, Heartbeat: time.Now()}
	b, _ := json.Marshal(active)
	if err := os.WriteFile(markerPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteToken(svcDir, "live-token"); err != nil {
		t.Fatal(err)
	}

	// An aborted second Run (e.g. bad ssh target or early failure before writeMarker)
	// must NOT delete the running takeover's marker or token.
	var out bytes.Buffer
	err := Run(context.Background(), Options{
		Service:    "ser-member",
		ServiceDir: svcDir,
		LocalPort:  8100,
		Tag:        "alice",
		SSH:        "-oProxyCommand=evil",
		Out:        &out,
	})
	if err == nil {
		t.Fatal("expected invalid SSH target error")
	}
	r := &Runner{o: Options{Service: "ser-member", ServiceDir: svcDir, Out: &out}}
	r.cleanup()
	if RemoveOwnedMarker(svcDir, os.Getpid()) {
		t.Fatal("RemoveOwnedMarker deleted marker owned by another PID")
	}
	if _, serr := os.Stat(markerPath); serr != nil {
		t.Fatalf("active takeover marker was deleted: %v", serr)
	}
	if _, serr := os.Stat(filepath.Join(svcDir, filepath.FromSlash(TokenFile))); serr != nil {
		t.Fatalf("active takeover token was deleted: %v", serr)
	}
}

func TestWriteForwardRecordRecordsNacosAndMiddlewarePorts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Stale dead-PID record should be swept automatically.
	fwdDir := filepath.Join(home, ".devkit", "forwards")
	os.MkdirAll(fwdDir, 0o700)
	os.WriteFile(filepath.Join(fwdDir, "99999999.json"), []byte(`{"pid":99999999,"target":"stale","ports":[18848]}`), 0o600)

	l, err := Plan(sampleEnv(), func(int) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	recPath, ports, err := WriteForwardRecord("takeover@10.0.0.5", l.Forwards)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(recPath)

	if _, serr := os.Stat(filepath.Join(fwdDir, "99999999.json")); !os.IsNotExist(serr) {
		t.Fatal("expected stale dead-PID forward record to be swept")
	}
	b, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	var rec ForwardRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.PID != os.Getpid() || rec.Target != "takeover@10.0.0.5" || len(ports) == 0 {
		t.Fatalf("unexpected forward record: %+v", rec)
	}
	hasHTTP, hasGRPC := false, false
	for _, p := range rec.Ports {
		if p == 18848 {
			hasHTTP = true
		}
		if p == 19848 {
			hasGRPC = true
		}
	}
	if !hasHTTP || !hasGRPC {
		t.Fatalf("expected both Nacos HTTP (18848) and gRPC (19848) ports in forward record, got %v", rec.Ports)
	}
}
