package lint

import (
	"fmt"
	"path/filepath"

	"github.com/devkit-infra/devkit/internal/thrift"
)

// idlServiceRule: the service's IDL is there and has methods. The rules about
// the IDL go over what they find in it, so for a file that is missing, or one
// devkit makes nothing of, all of them would pass without having looked at
// anything.
//
// idl-service：服务的 IDL 要在，而且读得出方法。管 IDL 的规则都是「读到什么查什么」：文件不在、或者读不出
// 方法，它们会一条不报地全过，没人知道其实什么都没查。
const idlServiceRule = "idl-service"

// idlFile is a Thrift file of the IDL checkout.
type idlFile struct {
	path string // path on disk
	rel  string // display path ("idl/<service>/<file>.thrift")
	*thrift.File
}

// readIDLFile parses path into an idlFile with display path rel (defaulting to path).
func readIDLFile(path, rel string) (idlFile, error) {
	if rel == "" {
		rel = filepath.ToSlash(path)
	}
	f, err := thrift.Read(path)
	if err != nil {
		return idlFile{}, err
	}
	return idlFile{path: path, rel: rel, File: f}, nil
}

// idlDisplayPath formats a path inside idlDir as "idl/<rel>".
func idlDisplayPath(idlDir, p string) string {
	if r, err := filepath.Rel(idlDir, p); err == nil {
		return filepath.ToSlash(filepath.Join("idl", r))
	}
	return filepath.ToSlash(p)
}

// serviceIDL reads the service's directory in the IDL checkout: one file for
// an RPC service, one per domain for a gateway (plus a docs-only file).
func serviceIDL(idlDir, service string, api bool) (files []idlFile, out []Finding) {
	paths, _ := filepath.Glob(filepath.Join(idlDir, service, "*.thrift"))
	methods := 0
	for _, p := range paths {
		rel := idlDisplayPath(idlDir, p)
		f, err := readIDLFile(p, rel)
		if err != nil {
			out = append(out, Finding{rel, 0, idlServiceRule, fmt.Sprintf("cannot read the file: %v", err)})
			continue
		}
		files = append(files, f)
		for _, s := range f.Services {
			if len(s.Methods) == 0 {
				out = append(out, Finding{rel, s.Line, idlServiceRule, fmt.Sprintf("devkit finds no method in service %s: the rules about the IDL have nothing to look at here. Write the methods, or remove the block", s.Name)})
			}
		}
		if api || filepath.Base(p) == service+".thrift" {
			methods += len(f.Methods())
		}
	}
	if methods == 0 && len(out) == 0 {
		want := filepath.ToSlash(filepath.Join("idl", service))
		if !api {
			want = filepath.ToSlash(filepath.Join(want, service+".thrift"))
		}
		out = append(out, Finding{want, 0, idlServiceRule, fmt.Sprintf("there is no service block of %s here, so no rule about the IDL (callers-coverage, request-id, @anonymous, @limit ...) can check it. Is the IDL checkout current (git pull in it)?", service)})
	}
	return files, out
}

// mainIDL is the file an RPC service is generated from, <service>.thrift; nil
// when there is none.
func mainIDL(files []idlFile, service string) *thrift.File {
	for _, f := range files {
		if filepath.Base(f.path) == service+".thrift" {
			return f.File
		}
	}
	return nil
}

// taggedMethods names the methods of f that carry the directive @name.
func taggedMethods(f *thrift.File, name string) map[string]bool {
	out := map[string]bool{}
	for _, m := range f.Methods() {
		if _, ok := m.Tag(name); ok {
			out[m.Name] = true
		}
	}
	return out
}
