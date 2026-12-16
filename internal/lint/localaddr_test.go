package lint

import (
	"strings"
	"testing"
)

func TestLocalLoopback(t *testing.T) {
	for _, c := range []struct {
		name, yaml string
		lines      []int
	}{
		{"a bare port", "service:\n  name: ser-x\n  addr: 8100\n", []int{3}},
		{"a port from the environment", "service:\n  addr: \"${X_PORT:-8100}\"\n", []int{2}},
		{"no host", "service:\n  addr: \":8100\"\n", []int{2}},
		{"0.0.0.0 and ::", "service:\n  addr: 0.0.0.0:8100\nmetrics:\n  enabled: true\n  addr: \"[::]:9091\"\n", []int{2, 5}},
		{"loopback", "service:\n  addr: \"127.0.0.1:${X_PORT:-8100}\"\n", nil},
		{"localhost and ::1", "service:\n  addr: localhost:8100\ncallbacks:\n  enabled: true\n  addr: \"[::1]:8101\"\n", nil},
		{"one interface, on purpose", "service:\n  addr: 192.168.1.5:8100\n", nil},
		{"metrics and callbacks that are off open nothing", "service:\n  addr: 127.0.0.1:8100\nmetrics:\n  enabled: false\n  addr: 9091\ncallbacks:\n  addr: 8101\n", nil},
		{"callbacks that are on", "callbacks:\n  enabled: true\n  addr: 8101\n", []int{3}},
		{"ignored on its line", "service:\n  addr: 8100 # devkit:lint-ignore local-loopback\n", nil},
		{"a file that does not parse is conf-yaml's", "service:\n  addr: 8100\n addr: 1\n", nil},
		{"empty", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := checkLocalLoopback(writeConf(t, map[string]string{"local.yaml": c.yaml}))
			if len(got) != len(c.lines) {
				t.Fatalf("got %v, want lines %v", got, c.lines)
			}
			for i, f := range got {
				if f.Line != c.lines[i] || f.Rule != localLoopbackRule || f.File != "conf/local.yaml" {
					t.Errorf("finding %v, want line %d", f, c.lines[i])
				}
			}
		})
	}
	// the message holds the line to write, with the port that is there
	got := checkLocalLoopback(writeConf(t, map[string]string{"local.yaml": "service:\n  addr: 0.0.0.0:8123\n"}))
	if len(got) != 1 || !strings.Contains(got[0].Message, `"127.0.0.1:8123"`) {
		t.Errorf("message: %v", got)
	}
	// in a container the service has to listen on all interfaces
	if got := checkLocalLoopback(writeConf(t, map[string]string{"dev.yaml": "service:\n  addr: 8100\n", "prod.yaml": "service:\n  addr: 8100\n"})); len(got) != 0 {
		t.Errorf("only conf/local.yaml: %v", got)
	}
}
