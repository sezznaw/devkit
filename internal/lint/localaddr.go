package lint

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// localLoopbackRule: in conf/local.yaml the service listens on this machine
// only. A bare port listens on every network interface, so everybody on the
// same Wi-Fi reaches a developer's services, which run with default passwords
// and without the gateway's network in front of them. Only conf/local.yaml: in
// a container the service has to listen on all of them.
//
// local-loopback：conf/local.yaml 里服务只监听本机。只写端口等于监听所有网卡，同一 Wi-Fi 下谁都连得到开发者
// 机器上的服务，而它们用的是默认密码。只管 conf/local.yaml：容器里的服务必须监听所有网卡。
const localLoopbackRule = "local-loopback"

// listeners are the addresses conf/local.yaml may open, and whether a section
// opens its address only with enabled: true.
var listeners = []struct {
	section  string
	optional bool
}{{"service", false}, {"metrics", true}, {"callbacks", true}}

func checkLocalLoopback(root string) []Finding {
	const rel = "conf/local.yaml"
	b, err := os.ReadFile(filepath.Join(root, "conf", "local.yaml"))
	if err != nil {
		return nil
	}
	var doc yaml.Node
	// a file that does not parse is conf-yaml's finding
	if yaml.Unmarshal([]byte(os.Expand(string(b), expandConf)), &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	lines := strings.Split(string(b), "\n")
	var out []Finding
	for _, l := range listeners {
		sec := mapValue(doc.Content[0], l.section)
		if sec == nil {
			continue
		}
		if on := mapValue(sec, "enabled"); l.optional && (on == nil || on.Value != "true") {
			continue
		}
		addr := mapValue(sec, "addr")
		if addr == nil || !listensEverywhere(addr.Value) {
			continue
		}
		if addr.Line <= len(lines) && ignored(lines[addr.Line-1], localLoopbackRule) {
			continue
		}
		port := addr.Value[strings.LastIndex(addr.Value, ":")+1:]
		out = append(out, Finding{rel, addr.Line, localLoopbackRule, fmt.Sprintf(
			`%s.addr %q listens on every network interface: everybody on the same network reaches this service on your machine. Write "127.0.0.1:%s" (Nacos on this machine then gets 127.0.0.1, which is what the other local services dial). A phone or another machine has to reach it: end the line with "# devkit:lint-ignore %s"`,
			l.section, addr.Value, port, localLoopbackRule)})
	}
	return out
}

// listensEverywhere says whether a listen address ("8100", ":8100",
// "0.0.0.0:8100", "[::]:8100") has no interface of its own. One that names an
// interface is somebody's decision.
func listensEverywhere(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return !strings.Contains(addr, ":") // a bare port; anything else the service refuses itself
	}
	ip := net.ParseIP(host)
	return host == "" || (ip != nil && ip.IsUnspecified())
}

// mapValue is the value of key in a YAML mapping, nil when there is none.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
