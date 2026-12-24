package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

const (
	msgDirectDB      = "do not open the database yourself: mysql.enabled in conf and rt.DB / repo.New(rt)"
	msgDirectRedis   = "do not create a Redis client: redis.enabled in conf and rt.Redis"
	msgDirectKafka   = "do not create a Kafka client: kafka.enabled in conf and rt.Kafka.Publish / Subscribe"
	msgDirectHTTP    = "do not call HTTP APIs yourself: providers.<name> in conf and rt.Provider(name) (ser-vendor only)"
	msgDirectS3      = "do not create an S3 client: s3.enabled in conf and rt.S3"
	msgDirectCron    = "do not schedule work yourself: a job in app/jobs.go (make jobs / make job NAME=...)"
	msgDirectLimiter = "do not install a Kitex limiter yourself: the limits: section in conf (max_in_flight, max_qps, max_connections) refuses with code 5003 and counts rpc_server_rejected_total"
	msgUseZlog       = "log through zlog (zlog.Ctx(ctx).Info(...)), which carries the trace_id; not fmt / log / slog"
	msgErrorMsg      = "the message of a business error is the comment in idl/errors/*.thrift: return errcode.Err(errcode.<Name>) (or errcode.Errf(code, detail) to append a detail), not kerrors.NewBizStatusError with a hand-written string"
	msgAutoMigrate   = "migrate through rt.AutoMigrate(model.X{}, ...) (Redis lock, explicit types, logged differences, off in uat/prod), not GORM's AutoMigrate / Migrator directly"
	msgTableName     = "a table struct belongs in the project's lib/model/mysql (one file per table, TableName there); the service imports it instead of defining its own"
	msgHandLock      = "a lock written by hand (SetNX) has no owner token, no extension and no safe release: use redisx.WithLock(ctx, rt.Redis, name, ttl, fn) (redisx.Wait(d) to wait a little)"
)

var (
	redisConstructors = map[string]bool{
		"NewClient": true, "NewClusterClient": true, "NewFailoverClient": true,
		"NewFailoverClusterClient": true, "NewUniversalClient": true, "NewRing": true,
		"ParseURL": true, "ParseClusterURL": true,
	}
	httpOutboundFuncs = map[string]bool{
		"Get": true, "Head": true, "Post": true, "PostForm": true,
		"NewRequest": true, "NewRequestWithContext": true,
	}
	httpOutboundVars = map[string]bool{
		"DefaultClient": true, "DefaultTransport": true,
	}
	httpOutboundTypes = map[string]bool{
		"Client": true, "Transport": true,
	}
	stdlibLogFuncs = map[string]bool{
		"Print": true, "Printf": true, "Println": true,
		"Fatal": true, "Fatalf": true, "Fatalln": true,
		"Panic": true, "Panicf": true, "Panicln": true,
		"Output": true, "Default": true, "New": true,
	}
	slogFuncs = map[string]bool{
		"Debug": true, "Info": true, "Warn": true, "Error": true, "Log": true, "LogAttrs": true,
		"DebugContext": true, "InfoContext": true, "WarnContext": true, "ErrorContext": true,
		"New": true, "Default": true, "With": true, "SetDefault": true,
	}
	klogHlogFuncs = map[string]bool{
		"Trace": true, "Debug": true, "Info": true, "Notice": true, "Warn": true, "Error": true, "Fatal": true,
		"Tracef": true, "Debugf": true, "Infof": true, "Noticef": true, "Warnf": true, "Errorf": true, "Fatalf": true,
		"CtxTracef": true, "CtxDebugf": true, "CtxInfof": true, "CtxNoticef": true, "CtxWarnf": true, "CtxErrorf": true, "CtxFatalf": true,
	}
)

// importKind classifies an import path into one of the libraries lint cares about.
func importKind(impPath string) (kind, defaultAlias string) {
	switch {
	case impPath == "net/http":
		return "net/http", "http"
	case impPath == "database/sql":
		return "database/sql", "sql"
	case impPath == "gorm.io/gorm":
		return "gorm", "gorm"
	case strings.HasPrefix(impPath, "github.com/redis/go-redis"):
		return "go-redis", "redis"
	case strings.HasPrefix(impPath, "github.com/twmb/franz-go/pkg/kgo"):
		return "kgo", "kgo"
	case impPath == "github.com/IBM/sarama" || impPath == "github.com/Shopify/sarama" || strings.HasSuffix(impPath, "/sarama"):
		return "sarama", "sarama"
	case strings.HasPrefix(impPath, "github.com/go-resty/resty"):
		return "resty", "resty"
	case strings.HasPrefix(impPath, "github.com/aws/aws-sdk-go") && strings.HasSuffix(impPath, "/service/s3"):
		return "s3", "s3"
	case strings.HasPrefix(impPath, "github.com/minio/minio-go"):
		return "minio", "minio"
	case strings.Contains(impPath, "gocron"):
		return "gocron", "gocron"
	case strings.HasPrefix(impPath, "github.com/robfig/cron"):
		return "cron", "cron"
	case impPath == "time":
		return "time", "time"
	case impPath == "fmt":
		return "fmt", "fmt"
	case impPath == "os":
		return "os", "os"
	case impPath == "log":
		return "log", "log"
	case impPath == "log/slog":
		return "slog", "slog"
	case strings.HasSuffix(impPath, "/pkg/klog"):
		return "klog", "klog"
	case strings.HasSuffix(impPath, "/pkg/common/hlog"):
		return "hlog", "hlog"
	case impPath == "github.com/cloudwego/kitex/server":
		return "kitex-server", "server"
	case impPath == "github.com/cloudwego/kitex/pkg/limit":
		return "kitex-limit", "limit"
	case impPath == "github.com/cloudwego/kitex/pkg/kerrors":
		return "kerrors", "kerrors"
	default:
		base := path.Base(impPath)
		if strings.HasPrefix(base, "v") && len(base) > 1 && base[1] >= '0' && base[1] <= '9' {
			base = path.Base(path.Dir(impPath))
		}
		return impPath, base
	}
}

var fallbackPkgKinds = map[string]string{
	"http":    "net/http",
	"sql":     "database/sql",
	"gorm":    "gorm",
	"redis":   "go-redis",
	"goredis": "go-redis",
	"kgo":     "kgo",
	"sarama":  "sarama",
	"resty":   "resty",
	"s3":      "s3",
	"minio":   "minio",
	"gocron":  "gocron",
	"cron":    "cron",
	"time":    "time",
	"fmt":     "fmt",
	"os":      "os",
	"log":     "log",
	"slog":    "slog",
	"klog":    "klog",
	"hlog":    "hlog",
	"server":  "kitex-server",
	"limit":   "kitex-limit",
	"kerrors": "kerrors",
}

// checkGoAST runs import-aware and multiline Go checks on a parsed file.
// emit records a Finding unless any line in [startLine, endLine] ignores its rule.
func checkGoAST(rel string, src []byte, emit func(f Finding, endLine int)) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
	if f == nil {
		_ = err
		return
	}

	importedKinds := map[string]string{} // local alias -> kind
	dotKinds := map[string]bool{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		kind, defAlias := importKind(p)
		alias := defAlias
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		switch alias {
		case "_":
		case ".":
			dotKinds[kind] = true
		default:
			importedKinds[alias] = kind
		}
	}

	// Collect identifier names declared in the file so local variables such as
	// `log := zlog.Ctx(ctx)` or parameters named `http` are never mistaken for
	// unimported standard packages.
	declared := collectDeclaredIdents(f)

	pkgKind := func(name string) string {
		if k, ok := importedKinds[name]; ok {
			return k
		}
		if declared[name] {
			return ""
		}
		return fallbackPkgKinds[name]
	}

	lineRange := func(n ast.Node) (int, int) {
		return fset.Position(n.Pos()).Line, fset.Position(n.End()).Line
	}

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "TableName" {
			continue
		}
		if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 {
			continue
		}
		if fn.Type.Results != nil && len(fn.Type.Results.List) == 1 {
			if id, ok := fn.Type.Results.List[0].Type.(*ast.Ident); ok && id.Name == "string" {
				ln := fset.Position(fn.Pos()).Line
				emit(Finding{rel, ln, "schema-in-lib", msgTableName}, ln)
			}
		}
	}

	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch node := n.(type) {
		case *ast.CompositeLit:
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok {
					k := pkgKind(id.Name)
					ln, end := lineRange(sel)
					if k == "net/http" && httpOutboundTypes[sel.Sel.Name] {
						emit(Finding{rel, ln, "no-direct-middleware", msgDirectHTTP}, end)
					}
					if k == "kitex-limit" && sel.Sel.Name == "Option" {
						emit(Finding{rel, ln, "no-direct-middleware", msgDirectLimiter}, end)
					}
				}
			}

		case *ast.SelectorExpr:
			if id, ok := node.X.(*ast.Ident); ok {
				k := pkgKind(id.Name)
				ln, end := lineRange(node)
				if k == "net/http" && httpOutboundVars[node.Sel.Name] {
					emit(Finding{rel, ln, "no-direct-middleware", msgDirectHTTP}, end)
				}
				if k == "gocron" {
					emit(Finding{rel, ln, "no-direct-middleware", msgDirectCron}, end)
				}
			}

		case *ast.CallExpr:
			start, end := lineRange(node)
			// Built-in print / println or `new(http.Client)`.
			if id, ok := node.Fun.(*ast.Ident); ok {
				if (id.Name == "print" || id.Name == "println") && !declared[id.Name] {
					emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
				}
				if id.Name == "new" && !declared["new"] && len(node.Args) == 1 {
					if sel, ok := node.Args[0].(*ast.SelectorExpr); ok {
						if pkg, ok := sel.X.(*ast.Ident); ok && pkgKind(pkg.Name) == "net/http" && httpOutboundTypes[sel.Sel.Name] {
							emit(Finding{rel, start, "no-direct-middleware", msgDirectHTTP}, end)
						}
					}
				}
				if (id.Name == "NewBizStatusError" || id.Name == "NewBizStatusErrorWithExtra") && dotKinds["kerrors"] && len(node.Args) >= 2 && isHandWrittenErrorMsg(node.Args[1], pkgKind) {
					emit(Finding{rel, start, "error-msg", msgErrorMsg}, end)
				}
			}

			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			selLine := fset.Position(sel.Sel.Pos()).Line
			method := sel.Sel.Name

			// Package-qualified calls (`pkg.Func(...)`).
			if pkg, ok := sel.X.(*ast.Ident); ok {
				switch pkgKind(pkg.Name) {
				case "database/sql", "gorm":
					if method == "Open" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectDB}, end)
					}
				case "go-redis":
					if redisConstructors[method] {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectRedis}, end)
					}
				case "kgo":
					if method == "NewClient" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectKafka}, end)
					}
				case "sarama":
					if strings.HasPrefix(method, "New") {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectKafka}, end)
					}
				case "net/http":
					if httpOutboundFuncs[method] {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectHTTP}, end)
					}
				case "resty":
					if method == "New" || method == "NewWithClient" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectHTTP}, end)
					}
				case "s3":
					if method == "NewFromConfig" || method == "New" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectS3}, end)
					}
				case "minio":
					if method == "New" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectS3}, end)
					}
				case "time":
					if method == "NewTicker" || method == "Tick" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectCron}, end)
					}
				case "cron":
					if method == "New" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectCron}, end)
					}
				case "kitex-server":
					if method == "WithLimit" || method == "WithLimitReporter" {
						emit(Finding{rel, start, "no-direct-middleware", msgDirectLimiter}, end)
					}
				case "fmt":
					if method == "Print" || method == "Println" || method == "Printf" {
						emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
					}
					if (method == "Fprint" || method == "Fprintln" || method == "Fprintf") && len(node.Args) >= 1 && isStdStream(node.Args[0], pkgKind) {
						emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
					}
				case "log":
					if stdlibLogFuncs[method] {
						emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
					}
				case "slog":
					if slogFuncs[method] {
						emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
					}
				case "klog", "hlog":
					if klogHlogFuncs[method] {
						emit(Finding{rel, start, "use-zlog", msgUseZlog}, end)
					}
				}
			}

			// Calls regardless of receiver / package alias:
			if (method == "NewBizStatusError" || method == "NewBizStatusErrorWithExtra") && len(node.Args) >= 2 && isHandWrittenErrorMsg(node.Args[1], pkgKind) {
				emit(Finding{rel, start, "error-msg", msgErrorMsg}, end)
			}
			if method == "Migrator" && len(node.Args) == 0 {
				emit(Finding{rel, selLine, "schema-in-lib", msgAutoMigrate}, end)
			}
			if method == "AutoMigrate" && !isRuntimeReceiver(sel.X) {
				emit(Finding{rel, selLine, "schema-in-lib", msgAutoMigrate}, end)
			}
			if method == "SetNX" {
				emit(Finding{rel, selLine, "lock", msgHandLock}, end)
			}
			if method == "SetArgs" && hasNXModeArg(node.Args) {
				emit(Finding{rel, selLine, "lock", msgHandLock}, end)
			}
		}
		return true
	})
}

func collectDeclaredIdents(f *ast.File) map[string]bool {
	out := map[string]bool{}
	recordFieldList := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, field := range fl.List {
			for _, name := range field.Names {
				if name.Name != "_" {
					out[name.Name] = true
				}
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			if d.Name != nil {
				out[d.Name.Name] = true
			}
			recordFieldList(d.Recv)
			recordFieldList(d.Type.Params)
			recordFieldList(d.Type.Results)
		case *ast.FuncLit:
			recordFieldList(d.Type.Params)
			recordFieldList(d.Type.Results)
		case *ast.ValueSpec:
			for _, name := range d.Names {
				if name.Name != "_" {
					out[name.Name] = true
				}
			}
		case *ast.TypeSpec:
			if d.Name != nil {
				out[d.Name.Name] = true
			}
		case *ast.AssignStmt:
			if d.Tok == token.DEFINE {
				for _, lhs := range d.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						out[id.Name] = true
					}
				}
			}
		case *ast.RangeStmt:
			if d.Tok == token.DEFINE {
				for _, e := range []ast.Expr{d.Key, d.Value} {
					if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
						out[id.Name] = true
					}
				}
			}
		}
		return true
	})
	return out
}

func isStdStream(e ast.Expr, pkgKind func(string) string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || pkgKind(id.Name) != "os" {
		return false
	}
	return sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr"
}

func isHandWrittenErrorMsg(e ast.Expr, pkgKind func(string) string) bool {
	switch v := e.(type) {
	case *ast.BasicLit:
		return v.Kind == token.STRING
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			return isHandWrittenErrorMsg(v.X, pkgKind) || isHandWrittenErrorMsg(v.Y, pkgKind)
		}
	case *ast.CallExpr:
		if sel, ok := v.Fun.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && pkgKind(id.Name) == "fmt" {
				return sel.Sel.Name == "Sprintf" || sel.Sel.Name == "Sprint"
			}
		}
	}
	return false
}

// isRuntimeReceiver reports whether expr is `rt` or `<x>.rt` / `<x>.Runtime`.
func isRuntimeReceiver(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name == "rt" || v.Name == "runtime"
	case *ast.SelectorExpr:
		return v.Sel.Name == "rt" || v.Sel.Name == "Runtime"
	}
	return false
}

func hasNXModeArg(args []ast.Expr) bool {
	for _, arg := range args {
		found := false
		ast.Inspect(arg, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "Mode" {
				return true
			}
			if lit, ok := kv.Value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil && strings.EqualFold(v, "NX") {
					found = true
				}
			}
			return false
		})
		if found {
			return true
		}
	}
	return false
}

// stripLineComment removes a trailing `//` comment from a single line without
// cutting inside `"..."` or “ `...` “ string literals.
func stripLineComment(line string) string {
	inQuote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			if inQuote == '"' && c == '\\' {
				i++
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '`':
			inQuote = c
		case '/':
			if i+1 < len(line) && line[i+1] == '/' {
				return line[:i]
			}
		}
	}
	return line
}
