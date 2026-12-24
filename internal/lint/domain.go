package lint

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// A gateway's IDL directory holds one file per domain. The file name, its
// namespace (hz makes a handler package of it) and the domain segment of
// its routes (/v1/<domain>/...) are one word, so a reader finds everything
// about a domain by that word, and two colleagues never edit the same file.
// A domain uses its own structs; what is shared lives in common.thrift.
var (
	versionedPath = regexp.MustCompile(`^/v\d+/([^/]+)/`)
	goWord        = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// reservedPackage: a namespace that would shadow a package every handler
// imports, or read like one.
var reservedPackage = map[string]bool{"context": true, "app": true, "deps": true, "router": true, "handler": true, "common": true, "hertzx": true, "kitexx": true, "zlog": true, "time": true, "sync": true, "fmt": true, "errors": true, "strings": true, "main": true, "test": true}

func checkDomainFile(f idlFile) []Finding {
	var out []Finding
	rel := f.rel
	if rel == "" {
		rel = f.path
	}
	base := strings.TrimSuffix(filepath.Base(f.path), ".thrift")
	ns, nsLine := "", 0
	for _, n := range f.Namespaces {
		if n.Scope == "go" && ns == "" {
			ns, nsLine = n.Name, n.Line
		}
	}
	for _, inc := range f.Includes {
		if !ignored(inc.Source, "domain-include") {
			if !strings.HasPrefix(inc.Path, "../") || !strings.Contains(inc.Path, "/common/") {
				out = append(out, Finding{rel, inc.Line, "domain-include", fmt.Sprintf("includes %s: a domain uses its own structs; what two domains share goes to ../common/common.thrift (the only include a gateway file has)", inc.Path)})
			}
		}
	}
	if len(f.Services) == 0 {
		return out // docs.thrift or a structs-only file
	}
	switch {
	case ns == "":
		out = append(out, Finding{rel, 1, "domain-file", fmt.Sprintf("no `namespace go %s`: the namespace is the handler package hz generates (handler/%s/), one word, the same as the file name", base, base)})
	case ns != base || !goWord.MatchString(ns) || reservedPackage[ns]:
		out = append(out, Finding{rel, nsLine, "domain-file", fmt.Sprintf("namespace go %s: file name, namespace and handler package are one lowercase word (file %s.thrift -> `namespace go %s` -> handler/%s/), not a Go keyword or a package name every handler imports", ns, base, base, base)})
	}
	for _, m := range f.Methods() {
		for _, r := range m.Routes {
			if v := versionedPath.FindStringSubmatch(r.Path); v != nil && ns != "" && v[1] != ns && !ignored(m.Source, "domain-path") {
				out = append(out, Finding{rel, m.Line, "domain-path", fmt.Sprintf("%s: the route's domain segment is %q but this is the %s domain; routes are /v1/%s/<action> (a route of another domain goes to that domain's file)", r.Path, v[1], ns, ns)})
			}
		}
	}
	return out
}
