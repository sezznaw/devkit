package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/devkit-infra/devkit/internal/thrift"
)

// Business codes are declared once, in the IDL repository's errors/
// directory: one Thrift file per domain, `const i32 Name = code` with a
// comment line above it. make gen turns them into every service's
// kitex_gen/errcode constants and apidoc writes the table into the
// gateway's OpenAPI document for the front ends. These rules keep that
// directory sound and keep bare numbers out of the Go code.

var (
	bareBizCode  = regexp.MustCompile(`NewBizStatusError\(\s*(\d{3,5})\s*,`)
	bareCodeDecl = regexp.MustCompile(`\bCode\w*\s*(?:int32\s*)?=\s*(\d{3,5})\b`)
)

type errCode struct {
	name, file string
	line       int
}

func checkErrorDir(root string, goFiles []string, dir string, ranges map[string]string) []Finding {
	var out []Finding
	// Validate every configured range syntax upfront so non-ASCII dashes like
	// `2000–2999` never silently turn range checks off.
	rangeNames := make([]string, 0, len(ranges))
	for k := range ranges {
		rangeNames = append(rangeNames, k)
	}
	sort.Strings(rangeNames)
	for _, domain := range rangeNames {
		if _, _, valid := parseRangesStrict(ranges[domain]); !valid {
			out = append(out, Finding{"idl/devkit.yaml", 0, "error-range",
				fmt.Sprintf("lint.error_ranges.%s %q is invalid: write ASCII `lo-hi` (for example `2000-2999`), comma-separated", domain, ranges[domain])})
		}
	}

	files, _ := filepath.Glob(filepath.Join(dir, "*.thrift"))
	sort.Strings(files)
	if len(files) == 0 {
		relDir := filepath.ToSlash(filepath.Join("idl", filepath.Base(dir)))
		out = append(out, Finding{relDir, 0, "error-code",
			fmt.Sprintf("lint.errors_dir (%s) does not exist or holds no .thrift files: check errors_dir in idl/devkit.yaml", relDir)})
	}

	codes := map[int]errCode{}
	for _, f := range files {
		tf, err := thrift.Read(f)
		if err != nil {
			continue
		}
		base := strings.TrimSuffix(filepath.Base(f), ".thrift")
		rel := filepath.ToSlash(filepath.Join("idl", filepath.Base(dir), filepath.Base(f)))
		out = append(out, checkIgnoreDirectives(rel, tf.Lines)...)
		allowed, hasRange, validRange := parseRangesStrict(ranges[base])
		for _, c := range tf.Consts {
			if c.Type != "i32" {
				continue
			}
			code, err := strconv.Atoi(c.Value)
			if err != nil {
				continue
			}
			if prev, dup := codes[code]; dup && !ignored(c.Source, "error-dup") {
				out = append(out, Finding{rel, c.Line, "error-dup", fmt.Sprintf("%d is already %s in %s: one meaning per code, never reused", code, prev.name, prev.file)})
			} else {
				codes[code] = errCode{c.Name, rel, c.Line}
			}
			if validRange && hasRange && !inRanges(code, allowed) && !ignored(c.Source, "error-range") {
				out = append(out, Finding{rel, c.Line, "error-range", fmt.Sprintf("%s = %d is outside this file's range %s (lint.error_ranges in idl/devkit.yaml): a code of another domain goes to that domain's file", c.Name, code, ranges[base])})
			}
			hasComment := len(c.Comment) > 0 && strings.HasPrefix(c.Comment[len(c.Comment)-1], "//")
			if !hasComment && !ignored(c.Source, "error-comment") {
				out = append(out, Finding{rel, c.Line, "error-comment", fmt.Sprintf("%s has no comment line above it: the comment is the message the front end shows and the documentation prints", c.Name)})
			}
		}
	}
	// Bare numbers in Go: the code exists as a generated constant, use it.
	for _, rel := range goFiles {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		slashRel := filepath.ToSlash(rel)
		for i, line := range strings.Split(string(b), "\n") {
			if ignored(line, "error-code") {
				continue
			}
			codeLine := stripLineComment(line)
			for _, re := range []*regexp.Regexp{bareBizCode, bareCodeDecl} {
				for _, m := range re.FindAllStringSubmatch(codeLine, -1) {
					n, _ := strconv.Atoi(m[1])
					if c, ok := codes[n]; ok {
						out = append(out, Finding{slashRel, i + 1, "error-code", fmt.Sprintf("%d is errcode.%s (%s): use the generated constant, not the number", n, c.name, c.file)})
					} else {
						out = append(out, Finding{slashRel, i + 1, "error-code", fmt.Sprintf("business code %d is not declared: add `const i32 <Name> = %d` with a comment to idl/%s/<domain>.thrift (one meaning per code, never reused), run make gen, use errcode.<Name>", n, n, filepath.Base(dir))})
					}
				}
			}
		}
	}
	return out
}

type codeRange struct{ lo, hi int }

func parseRanges(spec string) ([]codeRange, bool) {
	rs, has, valid := parseRangesStrict(spec)
	if !valid {
		return nil, false
	}
	return rs, has
}

func parseRangesStrict(spec string) (out []codeRange, hasRange bool, valid bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, false, true
	}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false, false
		}
		lohi := strings.Split(part, "-")
		if len(lohi) != 2 {
			return nil, false, false
		}
		lo, err1 := strconv.Atoi(strings.TrimSpace(lohi[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(lohi[1]))
		if err1 != nil || err2 != nil || lo < 0 || lo > hi {
			return nil, false, false
		}
		out = append(out, codeRange{lo, hi})
	}
	return out, len(out) > 0, true
}

func inRanges(code int, rs []codeRange) bool {
	for _, r := range rs {
		if code >= r.lo && code <= r.hi {
			return true
		}
	}
	return false
}
