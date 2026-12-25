// Package lint checks a service against the project's own rules: the ones
// idl/AGENTS.md tells an AI, enforced here regardless of who wrote the code.
// It is not a code-quality linter (go vet does that); every rule below is a
// team convention with a reason, and every finding says what to do instead.
package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/devkit-infra/devkit/internal/manifest"
	"github.com/devkit-infra/devkit/internal/thrift"
	"github.com/devkit-infra/devkit/internal/workspace"
)

const (
	sourceFileRule = "source-file"
	devkitYAMLRule = "devkit-yaml"
	lintIgnoreRule = "lint-ignore"
	portsTableRule = "ports-table"
)

// Finding is one violation.
type Finding struct {
	File    string
	Line    int
	Rule    string
	Message string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: [%s] %s", f.File, f.Line, f.Rule, f.Message)
	}
	return fmt.Sprintf("%s: [%s] %s", f.File, f.Rule, f.Message)
}

// Options of one run.
type Options struct {
	// Root is the service directory (with .devkit/manifest.json).
	Root string
	// IDLDir is the project's idl checkout (for the service's IDL, the error
	// table and idl.lock); "" disables the IDL rules.
	IDLDir string
	// ReportService is the one service allowed to open the report database
	// (report.enabled in conf); "" switches the rule off.
	ReportService string
	// VendorService is the one service allowed to call third parties; ""
	// switches the vendor-only rule off.
	VendorService string
	// MoneyWords extend the built-in list of field names that must not be
	// floats (a betting project adds odds, stake, payout).
	MoneyWords []string
	// ErrorsDir is the directory of error-code Thrift files, relative to
	// IDLDir (rules error-code, error-dup, error-range, error-comment);
	// ErrorRanges maps a file name to its allowed ranges ("1000-1999,5000-5999").
	ErrorsDir   string
	ErrorRanges map[string]string
	// ErrorsFile is the business-code table, relative to IDLDir; "" switches
	// the error-code rule off.
	ErrorsFile string
	// Disable lists rule names to skip.
	Disable []string
	// HandlerMethods is the most RPC methods one handler file may hold
	// (rule handler-split); 0 means the default, 8.
	HandlerMethods int
	// ProjectDir is the project directory holding the kit-common/ checkout;
	// "" skips the common-checkout rule (set it for one service of a run).
	ProjectDir string
	// LibDir is the project's lib/ (the table structs); "" leaves it unread.
	LibDir string
	// PlayerGateways 是玩家网关的服务名（idl/devkit.yaml 的 lint.player_gateways，本项目是 ser-api）：
	// 它们调得到的 RPC 方法不能按请求体的 uid 办事（规则 rpc-uid-from-ctx）。空表示不跑这条规则。
	PlayerGateways []string
	// RedisKeysFile 是 Redis 业务键登记表（idl/devkit.yaml 的 lint.redis_keys，相对 IDLDir）：别的服务登记的前缀和
	// 键构造包本服务不许碰（规则 redis-key-owner）。空表示不跑。
	RedisKeysFile string
	// EventProducers 是主题 → 额外允许的生产者（lint.event_producers）：规则 event-owner 默认只许发 events.<本服务领域>。
	EventProducers map[string][]string
	// ModelOwners 是服务 → 它拥有的 lib 表模型（lint.model_owners）；ModelOwnerExceptions 是服务 → 阶段 1 前暂时允许
	// 引用的别家模型（lint.model_owner_exceptions）。ModelOwners 为空表示规则 model-owner 不跑。
	ModelOwners          map[string][]string
	ModelOwnerExceptions map[string][]string
	// VerifyPermsFile 是部署后检查账号的权限点登记表（lint.verify_perms，相对 IDLDir，每行 `<网关> <权限点>`）：
	// 网关 app/verify.go 调到的 @perm 接口必须登记（规则 verify-perms）。空表示不跑。
	VerifyPermsFile string
	// Rules carries the full project lint rules from <idl>/devkit.yaml; any
	// individual Options field set directly overrides the corresponding field
	// of Rules.
	Rules workspace.LintRules
}

func (o Options) withProjectRules() Options {
	r := o.Rules
	if o.ReportService == "" {
		o.ReportService = r.ReportService
	}
	if o.VendorService == "" {
		o.VendorService = r.VendorService
	}
	if len(o.MoneyWords) == 0 {
		o.MoneyWords = r.MoneyWords
	}
	if o.ErrorsDir == "" {
		o.ErrorsDir = r.ErrorsDir
	}
	if len(o.ErrorRanges) == 0 {
		o.ErrorRanges = r.ErrorRanges
	}
	if o.ErrorsFile == "" {
		o.ErrorsFile = r.ErrorsFile
	}
	if len(o.Disable) == 0 {
		o.Disable = r.Disable
	}
	if o.HandlerMethods == 0 {
		o.HandlerMethods = r.HandlerMethods
	}
	if len(o.PlayerGateways) == 0 {
		o.PlayerGateways = r.PlayerGateways
	}
	if o.RedisKeysFile == "" {
		o.RedisKeysFile = r.RedisKeys
	}
	if len(o.EventProducers) == 0 {
		o.EventProducers = r.EventProducers
	}
	if len(o.ModelOwners) == 0 {
		o.ModelOwners = r.ModelOwners
	}
	if len(o.ModelOwnerExceptions) == 0 {
		o.ModelOwnerExceptions = r.ModelOwnerExceptions
	}
	if o.VerifyPermsFile == "" {
		o.VerifyPermsFile = r.VerifyPerms
	}
	return o
}

var (
	knownRulesOnce sync.Once
	knownRuleMap   map[string]bool
)

func isKnownRule(name string) bool {
	knownRulesOnce.Do(func() {
		knownRuleMap = make(map[string]bool, len(Rules))
		for _, r := range Rules {
			knownRuleMap[r.Name] = true
		}
	})
	return knownRuleMap[name]
}

var ignoreTokenRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*`)

// commentPart returns the comment portion of line (`//...`, `/*...`, or `#...`),
// ignoring markers inside string literals.
func commentPart(line string) string {
	inQuote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			if (inQuote == '"' || inQuote == '\'') && c == '\\' {
				i++
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '`', '\'':
			inQuote = c
		case '#':
			return line[i:]
		case '/':
			if i+1 < len(line) && (line[i+1] == '/' || line[i+1] == '*') {
				return line[i:]
			}
		}
	}
	return ""
}

// parseIgnoreLine extracts every rule name listed after `devkit:lint-ignore` in
// line's comment (supporting `devkit:lint-ignore a, b` and multiple directives
// on one line). missing is true when a directive names no rule at all.
func parseIgnoreLine(line string) (names []string, missing bool) {
	const tag = "devkit:lint-ignore"
	rest := commentPart(line)
	if rest == "" {
		// Multi-line text (e.g. Method.Source) may span several lines.
		if strings.Contains(line, "\n") {
			for _, sub := range strings.Split(line, "\n") {
				ns, miss := parseIgnoreLine(sub)
				names = append(names, ns...)
				missing = missing || miss
			}
		}
		return names, missing
	}
	for {
		idx := strings.Index(rest, tag)
		if idx < 0 {
			return names, missing
		}
		rest = rest[idx+len(tag):]
		rest = strings.TrimLeft(rest, " \t")
		m := ignoreTokenRE.FindString(rest)
		if m == "" {
			missing = true
			continue
		}
		names = append(names, m)
		rest = rest[len(m):]
		for {
			trimmed := strings.TrimLeft(rest, " \t")
			if !strings.HasPrefix(trimmed, ",") {
				break
			}
			rest = strings.TrimLeft(trimmed[1:], " \t")
			next := ignoreTokenRE.FindString(rest)
			if next == "" {
				missing = true
				break
			}
			names = append(names, next)
			rest = rest[len(next):]
		}
	}
}

// Ignore marks a line a rule must skip: `//devkit:lint-ignore <rule>` (Go)
// or `# devkit:lint-ignore <rule>` / `// devkit:lint-ignore <rule>` (Thrift/YAML).
// There is no `all` wildcard; only known rules match.
func ignored(line, rule string) bool {
	if !isKnownRule(rule) {
		return false
	}
	names, _ := parseIgnoreLine(line)
	return slices.Contains(names, rule)
}

func ignoredLines(lines []string, from, to int, rule string) bool {
	from = max(1, from)
	to = min(len(lines), max(from, to))
	for i := from; i <= to; i++ {
		if ignored(lines[i-1], rule) {
			return true
		}
	}
	return false
}

// checkIgnoreDirectives reports unknown or missing rule names after devkit:lint-ignore.
func checkIgnoreDirectives(rel string, lines []string) []Finding {
	var out []Finding
	for i, line := range lines {
		names, missing := parseIgnoreLine(line)
		if missing {
			out = append(out, Finding{rel, i + 1, lintIgnoreRule, "devkit:lint-ignore needs a rule name from `devkit lint --rules`"})
		}
		for _, name := range names {
			if !isKnownRule(name) {
				hint := "run `devkit lint --rules` for the valid rule names"
				if name == "all" {
					hint = "`all` is not supported: name the specific rule(s) to ignore (comma-separated when more than one)"
				}
				out = append(out, Finding{rel, i + 1, lintIgnoreRule, fmt.Sprintf("unknown rule %q in devkit:lint-ignore: %s", name, hint)})
			}
		}
	}
	return out
}

func checkDevkitYAML(projectDir, idlDir string, disable []string) []Finding {
	var out []Finding
	if idlDir != "" {
		if err := workspace.CheckProjectRules(idlDir); err != nil {
			msg := strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "\n", "; ")), " ")
			out = append(out, Finding{"idl/devkit.yaml", firstYAMLLine(err), devkitYAMLRule, fmt.Sprintf("invalid setting in idl/devkit.yaml: %s", msg)})
		}
		for _, name := range disable {
			name = strings.TrimSpace(name)
			if name != "" && !isKnownRule(name) {
				out = append(out, Finding{"idl/devkit.yaml", 0, devkitYAMLRule, fmt.Sprintf("lint.disable names unknown rule %q: run `devkit lint --rules` for the valid rule names", name)})
			}
		}
	}
	if projectDir != "" {
		if err := workspace.CheckConfig(projectDir); err != nil {
			msg := strings.Join(strings.Fields(strings.ReplaceAll(err.Error(), "\n", "; ")), " ")
			out = append(out, Finding{"devkit.yaml", firstYAMLLine(err), devkitYAMLRule, fmt.Sprintf("invalid setting in devkit.yaml: %s", msg)})
		}
	}
	return out
}

func checkPortsTable(idlDir string) []Finding {
	if idlDir == "" {
		return nil
	}
	if _, err := workspace.LoadPorts(idlDir); err != nil {
		line := 0
		prefix := workspace.PortsFile + ":"
		if rest, ok := strings.CutPrefix(err.Error(), prefix); ok {
			if num, _, ok := strings.Cut(rest, ":"); ok {
				for _, ch := range num {
					if ch < '0' || ch > '9' {
						line = 0
						break
					}
					line = line*10 + int(ch-'0')
				}
			}
		}
		return []Finding{{"idl/" + workspace.PortsFile, line, portsTableRule, err.Error()}}
	}
	return nil
}

// Run applies every rule and returns the findings, sorted.
func Run(o Options) ([]Finding, error) {
	o = o.withProjectRules()
	var out []Finding
	m, err := manifest.Load(o.Root)
	if err != nil {
		return nil, fmt.Errorf("%s is not a service created by devkit: %w", o.Root, err)
	}
	service := serviceName(m)
	goFiles, walkFindings, err := businessGoFilesWithFindings(o.Root)
	if err != nil {
		return nil, err
	}
	out = append(out, walkFindings...)
	out = append(out, checkDevkitYAML(o.ProjectDir, o.IDLDir, o.Disable)...)
	moneyGo, moneyName := moneyPattern(o.MoneyWords)
	gc := goCheck{isVendor: service == o.VendorService, vendorRule: o.VendorService != "", isAPI: isAPIService(m), moneyGo: moneyGo}
	for _, f := range goFiles {
		fs, err := checkGoFile(o.Root, f, gc)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	out = append(out, checkRedisPubSub(o.Root, goFiles)...)
	out = append(out, checkEventOwner(o.Root, service, o.VendorService, goFiles, o.EventProducers)...)
	out = append(out, checkModelOwner(o.Root, service, goFiles, o.ModelOwners, o.ModelOwnerExceptions)...)
	if o.IDLDir != "" && o.RedisKeysFile != "" {
		reg := loadKeyRegistry(filepath.Join(o.IDLDir, o.RedisKeysFile), filepath.ToSlash(filepath.Join("idl", o.RedisKeysFile)))
		out = append(out, reg.errs...)
		out = append(out, checkRedisKeyOwner(o.Root, service, goFiles, reg)...)
	}
	out = append(out, checkFrameworkFiles(o.Root, m)...)
	out = append(out, checkConfYAML(o.Root)...)
	out = append(out, checkLocalLoopback(o.Root)...)
	out = append(out, checkAutoTimeDefault(o.Root, o.LibDir, service, goFiles, o.ModelOwners)...)
	out = append(out, checkCommonVersion(o.Root, m)...)
	out = append(out, checkCommonCheckout(o.ProjectDir)...)
	out = append(out, checkTests(o.Root)...)
	if !isAPIService(m) {
		out = append(out, checkHandlerSplit(o.Root, o.HandlerMethods)...)
	}
	if o.ReportService != "" && service != o.ReportService {
		out = append(out, checkReportOnly(o.Root, o.ReportService)...)
	}
	if o.IDLDir != "" {
		out = append(out, checkPortsTable(o.IDLDir)...)
		idl, fs := serviceIDL(o.IDLDir, service, isAPIService(m))
		out = append(out, fs...)
		for _, f := range idl {
			out = append(out, checkIDL(f, isAPIService(m), moneyName)...)
		}
		if o.ErrorsDir != "" {
			out = append(out, checkErrorDir(o.Root, goFiles, filepath.Join(o.IDLDir, o.ErrorsDir), o.ErrorRanges)...)
		} else if o.ErrorsFile != "" {
			out = append(out, checkErrorCodes(o.Root, goFiles, filepath.Join(o.IDLDir, o.ErrorsFile))...)
		}
		if !isAPIService(m) {
			main := mainIDL(idl, service)
			out = append(out, checkCallers(o.Root, main)...)
			out = append(out, checkUIDFromCtx(o.Root, goFiles, main, o.PlayerGateways)...)
			out = append(out, checkAnonymousCoverage(o.Root, main)...)
		} else {
			out = append(out, checkPublicAnonymous(o.Root, o.IDLDir, idl, goFiles)...)
			if o.VerifyPermsFile != "" {
				out = append(out, checkVerifyPerms(o.Root, o.IDLDir, service, o.VerifyPermsFile, idl)...)
			}
		}
		out = append(out, checkIDLLock(o.Root, o.IDLDir, service)...)
		out = append(out, checkIDLDeps(o.Root, o.IDLDir)...)
		out = append(out, checkRegistrySigned(o.IDLDir)...)
	}
	if len(o.Disable) > 0 {
		off := map[string]bool{}
		for _, r := range o.Disable {
			off[r] = true
		}
		// registry-signed cannot be switched off from devkit.yaml: that file is
		// one of the signed registries, so disabling it there would be the bypass.
		delete(off, registrySignedRule)
		kept := out[:0]
		for _, f := range out {
			if !off[f.Rule] {
				kept = append(kept, f)
			}
		}
		out = kept
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out, nil
}

func serviceName(m *manifest.Manifest) string {
	for _, c := range m.Components {
		if v := c.Vars["Service"]; v != "" {
			return v
		}
	}
	return ""
}

func isAPIService(m *manifest.Manifest) bool {
	_, ok := m.Components["hertz-service"]
	return ok
}

// generatedDirs are not the colleague's code.
var generatedDirs = map[string]bool{"kitex_gen": true, "hertz_gen": true, "router": true, "bin": true, "output": true, "vendor": true}

// businessGoFiles are the service's own .go files: not generated, not the
// framework's main.go, not tests (tests may fake a client).
func businessGoFiles(root string) ([]string, error) {
	files, _, err := businessGoFilesWithFindings(root)
	return files, err
}

func businessGoFilesWithFindings(root string) ([]string, []Finding, error) {
	var files []string
	var findings []Finding
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			findings = append(findings, Finding{filepath.ToSlash(rel), 0, sourceFileRule, fmt.Sprintf("cannot access %s: %v", filepath.ToSlash(rel), err)})
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || generatedDirs[d.Name()]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		if strings.HasPrefix(rel, "cmd"+string(filepath.Separator)) && filepath.Base(p) == "main.go" {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files, findings, err
}

type pattern struct {
	re      *regexp.Regexp
	rule    string
	message string
}

var goPatterns = []pattern{
	{regexp.MustCompile(`\b(sql|gorm)\.Open\(`), "no-direct-middleware", "do not open the database yourself: mysql.enabled in conf and rt.DB / repo.New(rt)"},
	{regexp.MustCompile(`\bredis\.NewClient\(|\bredis\.NewClusterClient\(`), "no-direct-middleware", "do not create a Redis client: redis.enabled in conf and rt.Redis"},
	{regexp.MustCompile(`\bkgo\.NewClient\(|\bsarama\.New`), "no-direct-middleware", "do not create a Kafka client: kafka.enabled in conf and rt.Kafka.Publish / Subscribe"},
	{regexp.MustCompile(`\bhttp\.Client\{|\bhttp\.Get\(|\bhttp\.Post\(|\bhttp\.PostForm\(|\bresty\.New\(`), "no-direct-middleware", "do not call HTTP APIs yourself: providers.<name> in conf and rt.Provider(name) (ser-vendor only)"},
	{regexp.MustCompile(`\bs3\.NewFromConfig\(|\bs3\.New\(|\bminio\.New\(`), "no-direct-middleware", "do not create an S3 client: s3.enabled in conf and rt.S3"},
	{regexp.MustCompile(`\bgocron\.|\bcron\.New\(|\btime\.NewTicker\(`), "no-direct-middleware", "do not schedule work yourself: a job in app/jobs.go (make jobs / make job NAME=...)"},
	{regexp.MustCompile(`\bserver\.WithLimit\(|\bserver\.WithLimitReporter\(|\blimit\.Option\{`), "no-direct-middleware", "do not install a Kitex limiter yourself: the limits: section in conf (max_in_flight, max_qps, max_connections) refuses with code 5003 and counts rpc_server_rejected_total"},
	{regexp.MustCompile(`\bfmt\.Print(ln|f)?\(|\blog\.(Print|Printf|Println|Fatal|Fatalf|Fatalln|Panic|Panicf)\(`), "use-zlog", "log through zlog (zlog.Ctx(ctx).Info(...)), which carries the trace_id; not fmt / log"},
	// The schema lives in the project's lib/model/mysql and the owning service applies it with rt.AutoMigrate.
	{regexp.MustCompile(`(?i)\bCREATE\s+TABLE\b|\bALTER\s+TABLE\b|\bDROP\s+TABLE\b`), "schema-in-lib", "no DDL in a service: the table is a struct in the project's lib/model/mysql (column and type on every field) and app.Setup calls rt.AutoMigrate(model.X{}) for the tables this service owns"},
	{regexp.MustCompile(`([^t]|[^r]t)\.AutoMigrate\(|\.Migrator\(\)`), "schema-in-lib", "migrate through rt.AutoMigrate(model.X{}, ...) (Redis lock, explicit types, logged differences, off in uat/prod), not GORM's AutoMigrate / Migrator directly"},
	{regexp.MustCompile(`^func \(\w+ ?\*?\w+\) TableName\(\) string`), "schema-in-lib", "a table struct belongs in the project's lib/model/mysql (one file per table, TableName there); the service imports it instead of defining its own"},
}

var vendorOnly = regexp.MustCompile(`\.Provider\(|\bwebhookx\.`)

// gatewayFileIn: a gateway handler reading an uploaded file out of the
// request (multipart), or writing a body into S3 itself. Files never pass
// through the gateway (1 MiB body limit): the service presigns a PUT link
// (GetUploadURL), the client uploads to S3 directly and submits the key.
var gatewayFileIn = regexp.MustCompile(`\bc\.(FormFile|MultipartForm)\(|\bmultipart\.(NewReader|File)\b|\.S3\.(Put|PutBytes)\(|\.S3\.Public\(\)\.(Put|PutBytes)\(`)

// baseMoneyWords are field names that are money in any project.
var baseMoneyWords = []string{"amount", "balance", "price", "fee", "total", "credit", "debit", "money", "stake", "payout", "bonus", "turnover", "commission"}

// baseRateWords are field names that are a ratio in any project: odds, a
// fee rate, an FX rate, a percentage. They are common.Decimal (a string),
// never double and never Money.
var baseRateWords = []string{"odds", "rate", "ratio", "percent", "pct", "multiplier"}

// Field names are matched as snake-case words, not substrings: "duration_ms"
// is not a ratio and "feedback" is not a fee.
var rateName = regexp.MustCompile(`(?i)(^|_)(` + strings.Join(baseRateWords, "|") + `)(_|$)`)

// fileWords are the words that make a field about a file (an image, a
// document, an export...).
const fileWords = `image|img|file|avatar|logo|icon|photo|picture|pic|banner|cover|thumb|thumbnail|doc|document|attachment|video|audio|media|cert|certificate|license|licence|receipt|voucher|qrcode|qr|kyc|idcard|id_card|passport|selfie|export|upload|download`

// fileWord: a field about a file. Rule file-field: such a field is
// `<name>_key` in a request and `<name>_url` in a response; never `_path`,
// never `_url` in a request, and never the content itself in a request
// (binary, or a `_data` / `_base64` / `_content` / `_bytes` / `_blob`
// string, or a bare `avatar` string): the client uploads to S3 through the
// link GetUploadURL gives it and sends the key.
var fileWord = regexp.MustCompile(`(?i)(^|_)(` + fileWords + `)(_|$)`)

// fileLastWord: the field's last word is a file word (`avatar`,
// `kyc_passport`), so the field is the file itself rather than something
// about it (`file_name`, `document_type`, `export_format`).
var fileLastWord = regexp.MustCompile(`(?i)(^|_)(` + fileWords + `)$`)

// fileContentSuffix: a request field carrying the bytes of a file.
var fileContentSuffix = regexp.MustCompile(`(?i)_(data|base64|content|bytes|blob)$`)

// uploadMethod: a method name that says "upload" without being the one
// upload method a service has (GetUploadURL, kind in the request).
var uploadMethod = regexp.MustCompile(`(?i)upload|presign`)

// uploadRespFields is all that GetUploadURL's response may carry.
var uploadRespFields = map[string]bool{"upload_url": true, "file_key": true, "expires_in": true}

func sortedFields(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// isRateType: common.Decimal / Decimal, or a container of it.
func isRateType(typ string) bool {
	t := strings.TrimSpace(typ)
	if strings.HasSuffix(t, ".Decimal") || t == "Decimal" {
		return true
	}
	if i := strings.Index(t, "<"); i >= 0 && strings.HasSuffix(t, ">") {
		inner := strings.TrimSpace(t[i+1 : len(t)-1])
		if j := strings.LastIndex(inner, ","); j >= 0 {
			inner = strings.TrimSpace(inner[j+1:])
		}
		return isRateType(inner)
	}
	return false
}

// moneyPattern matches a Go field "<money word>... float64" or a Thrift
// field name, built from the base words plus the project's.
func moneyPattern(extra []string) (goField, name *regexp.Regexp) {
	words := append(append([]string{}, baseMoneyWords...), extra...)
	alt := strings.Join(words, "|")
	return regexp.MustCompile(`(?i)\b(` + alt + `)\w*\s+float(32|64)\b`), regexp.MustCompile(`(?i)(^|_)(` + alt + `)(_|$)`)
}

// countField: "total" and "count" style names are row counts, not money,
// unless the name says otherwise (total_amount, total_stake).
func countField(name string) bool {
	n := strings.ToLower(name)
	return n == "total" || n == "count" || strings.HasSuffix(n, "_total") || strings.HasSuffix(n, "_count") || strings.HasSuffix(n, "total") && !strings.Contains(n, "_")
}

// isMoneyType: common.Money, Money, or a container of it. A bare i64 named
// like money (amount, balance, stake...) is the mistake the rule exists for.
func isMoneyType(typ string) bool {
	t := strings.TrimSpace(typ)
	if strings.HasSuffix(t, ".Money") || t == "Money" {
		return true
	}
	if i := strings.Index(t, "<"); i >= 0 && strings.HasSuffix(t, ">") {
		inner := strings.TrimSpace(t[i+1 : len(t)-1])
		if j := strings.LastIndex(inner, ","); j >= 0 {
			inner = strings.TrimSpace(inner[j+1:])
		}
		return isMoneyType(inner)
	}
	return false
}

type goCheck struct {
	isVendor   bool
	vendorRule bool
	isAPI      bool
	moneyGo    *regexp.Regexp
}

// directPublish is rt.Kafka.Publish / s.events.Publish: fine on its own,
// wrong inside code that also runs a database transaction (the event
// belongs in it: PublishTx).
var directPublish = regexp.MustCompile(`\b(Kafka|events|Events|kafka|producer|Producer)\.Publish\(`)

var runsTransaction = regexp.MustCompile(`\.Transaction\(|WithTx\(`)

// handRolledLock is SetNX in service code: a lock written by hand misses
// the token, the extension and the release; redisx.WithLock has them.
var handRolledLock = regexp.MustCompile(`\.SetNX\(`)

// localMutex in handler/ or repo/ code: it locks one replica only.
var localMutex = regexp.MustCompile(`\bsync\.(RW)?Mutex\b`)

// inProcessTimer is a timer that dies with the process: a business delay
// ("cancel in 15 minutes") belongs in rt.Delay.Schedule, a repeat in a job.
var inProcessTimer = regexp.MustCompile(`\btime\.(AfterFunc|NewTimer)\(`)

func checkGoFile(root, rel string, c goCheck) ([]Finding, error) {
	slashRel := filepath.ToSlash(rel)
	whole, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return []Finding{{slashRel, 0, sourceFileRule, fmt.Sprintf("cannot read file: %v", err)}}, nil
	}
	inTx := runsTransaction.Match(whole)
	lines := strings.Split(string(whole), "\n")
	var out []Finding
	out = append(out, checkIgnoreDirectives(slashRel, lines)...)

	type lineRule struct {
		line int
		name string
	}
	emitted := map[lineRule]bool{}
	emit := func(f Finding, endLine int) {
		if endLine < f.Line {
			endLine = f.Line
		}
		if ignoredLines(lines, f.Line, endLine, f.Rule) {
			return
		}
		key := lineRule{f.Line, f.Rule}
		if emitted[key] {
			return
		}
		emitted[key] = true
		f.File = slashRel
		out = append(out, f)
	}

	checkGoAST(slashRel, whole, emit)

	for i, line := range lines {
		n := i + 1
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || t == "" {
			continue
		}
		code := stripLineComment(line)
		for _, p := range goPatterns {
			if p.re.MatchString(code) {
				emit(Finding{slashRel, n, p.rule, p.message}, n)
			}
		}
		if bizLiteral.MatchString(code) {
			emit(Finding{slashRel, n, "error-msg", msgErrorMsg}, n)
		}
		if c.isAPI && strings.HasPrefix(slashRel, "handler/") && (strings.Contains(code, "c.JSON(") || strings.Contains(code, "c.String(") || strings.Contains(code, "c.AbortWithStatusJSON(")) {
			emit(Finding{slashRel, n, "envelope-write", "answer with hertzx.OK(c, &data) / hertzx.Fail(ctx, c, err) / hertzx.FailCode(c, code, msg): they add the {code, msg, data} envelope once, so every endpoint looks the same (hz's generated c.JSON(consts.StatusOK, resp) is the stub to replace)"}, n)
		}
		if strings.Contains(code, "c.BindAndValidate(") {
			emit(Finding{slashRel, n, "bind", "use hertzx.Bind(c, &req) (returns false after answering {code:1001, msg:\"<field>: <rule>\"}) instead of c.BindAndValidate: every parameter error must look the same; the IDL's api.vd rules are checked by it"}, n)
		}
		if handRolledLock.MatchString(code) {
			emit(Finding{slashRel, n, "lock", msgHandLock}, n)
		}
		if (strings.HasPrefix(slashRel, "handler/") || strings.HasPrefix(slashRel, "repo/")) && localMutex.MatchString(code) {
			emit(Finding{slashRel, n, "mutex", "a sync.Mutex locks this replica only; the service runs several, so exclusion across them is redisx.WithLock(ctx, rt.Redis, name, ttl, fn) (a mutex that only guards in-process state: //devkit:lint-ignore mutex)"}, n)
		}
		if v, bad := checkRequestIDSource(slashRel, code); bad {
			emit(Finding{slashRel, n, "request-id-source", "request_id set from " + v + ": a write call made while handling a request passes that request's id, req.RequestId / kitexx.RequestID(ctx), or kitexx.SubRequestID(ctx, part) for several calls of one method; a new id (UUID, time, counter) makes a retry run the write again. A job or consumer sets its own repeatable id once with ctx = kitexx.WithRequestID(ctx, \"settle:\"+key) and passes kitexx.RequestID(ctx)"}, n)
		}
		if inProcessTimer.MatchString(code) {
			emit(Finding{slashRel, n, "delay", "a timer dies with the process: something to run at a time (cancel an unpaid order, close bets at kick-off) is rt.Delay.Schedule(ctx, tx, kind, key, at, payload) with rt.Delay.Handle(kind, fn) in app.Setup; repeating work is a job (--job)"}, n)
		}
		if inTx && directPublish.MatchString(code) {
			emit(Finding{slashRel, n, "outbox", "this file runs a database transaction: an event that belongs with the change goes through rt.Kafka.PublishTx(ctx, tx, ...) inside it (the outbox), not Publish; keep Publish only for events without a transaction behind them"}, n)
		}
		if c.moneyGo.MatchString(code) {
			emit(Finding{slashRel, n, "no-float-money", "money is never a float: common.Money in the IDL (a decimal string plus a currency code) and moneyx.Money in Go (ask before adding a money field)"}, n)
		}
		if c.isAPI && strings.HasPrefix(slashRel, "handler/") && gatewayFileIn.MatchString(code) {
			emit(Finding{slashRel, n, "upload-through-gateway", "a file never passes through the gateway (the body limit is 1 MiB): the owning RPC service presigns a PUT link (its GetUploadURL method, one per service, kind says which file), the client uploads to S3 directly and submits the key to the write endpoint (`<name>_key`); the gateway only forwards"}, n)
		}
		if c.vendorRule && !c.isVendor && vendorOnly.MatchString(code) {
			emit(Finding{slashRel, n, "vendor-only", "third-party calls and callbacks live in the vendor service only (the one that may leave the cluster); move this to ser-vendor and expose an RPC"}, n)
		}
	}
	return out, nil
}

var reportEnabled = regexp.MustCompile(`(?m)^report:\s*\n(?:[ \t]+.*\n)*?[ \t]+enabled:[ \t]*true\b`)

// checkReportOnly: only the report service reads the report database (a
// copy a few seconds behind); any other service with report.enabled is
// about to decide something on stale data.
func checkReportOnly(root, reportService string) []Finding {
	var out []Finding
	files, _ := filepath.Glob(filepath.Join(root, "conf", "*.yaml"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if reportEnabled.Match(b) {
			rel, _ := filepath.Rel(root, f)
			out = append(out, Finding{rel, 0, "report-only", fmt.Sprintf("report.enabled is on: only %s reads the report database (StarRocks, a copy a few seconds behind); other services read MySQL through the service that owns the table, and ask %s for statistics", reportService, reportService)})
		}
	}
	return out
}

// checkTests: a handler package with code but no test at all. One test that
// builds the testx Runtime and calls the handler is the floor.
func checkTests(root string) []Finding {
	var out []Finding
	dirs, _ := filepath.Glob(filepath.Join(root, "handler"))
	sub, _ := filepath.Glob(filepath.Join(root, "handler", "*"))
	for _, d := range sub {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		goFiles, _ := filepath.Glob(filepath.Join(d, "*.go"))
		code, tests := 0, 0
		for _, f := range goFiles {
			if strings.HasSuffix(f, "_test.go") {
				tests++
			} else {
				code++
			}
		}
		if code > 0 && tests == 0 {
			rel, _ := filepath.Rel(root, d)
			out = append(out, Finding{rel, 0, "tests", "no test in this handler package: add one that builds testx.New(t, service, ...) and calls a handler (see idl/AGENTS.md 写测试); run it with make test"})
		}
	}
	return out
}

// checkFrameworkFiles: a managed file that differs from what devkit wrote
// cannot be upgraded any more.
func checkFrameworkFiles(root string, m *manifest.Manifest) []Finding {
	var out []Finding
	for name := range m.Components {
		states, err := m.CheckFiles(root, name)
		if err != nil {
			continue
		}
		for rel, st := range states {
			if st != manifest.Unchanged {
				out = append(out, Finding{rel, 0, "framework-file", fmt.Sprintf("%s: this file belongs to the framework (%s) and is replaced by devkit update; put service code in app/, handler/, repo/ instead, or run devkit update --force to restore it", st, name)})
			}
		}
	}
	return out
}

// strictReadVerbs are unambiguous query verbs: when one appears before any
// write verb (`GetUploadURL`, `ListRefunds`, `QueryPayStatus`), the method is a
// read even if its object noun mentions a write action.
var strictReadVerbs = map[string]bool{
	"Get": true, "List": true, "Query": true, "Find": true, "Search": true,
	"Count": true, "Describe": true, "Fetch": true, "Has": true, "Is": true,
	"Exists": true, "Can": true, "Preview": true, "Calc": true, "Calculate": true,
	"Validate": true, "Download": true,
}

// readWords also exempt a method when no write verb appears (`EgressCheck`,
// `Health`, `Version`, `RefreshToken`). Nouns like `Status`, `Config`, `Token`,
// `History`, `Export` or `Verify` do NOT exempt a method that carries a write
// verb (`SetStatus`, `UpdateSiteConfig`, `SendVerifyCode`, `RevokeToken`).
var readWords = map[string]bool{
	"Check": true, "Ping": true, "Verify": true, "Health": true,
	"Stat": true, "Stats": true, "Version": true, "Info": true,
	"Status": true, "History": true, "Config": true, "Token": true,
	"Export": true,
}

// writeVerbs are verbs that mutate state and therefore require request_id
// unless preceded by a strictReadVerb.
var writeVerbs = map[string]bool{
	"Set": true, "Update": true, "Create": true, "Add": true, "Delete": true,
	"Remove": true, "Save": true, "Write": true, "Send": true, "Bind": true,
	"Unbind": true, "Reset": true, "Change": true, "Grant": true, "Revoke": true,
	"Cancel": true, "Submit": true, "Approve": true, "Reject": true, "Enable": true,
	"Disable": true, "Lock": true, "Unlock": true, "Pay": true, "Refund": true,
	"Transfer": true, "Settle": true, "Publish": true, "Upload": true, "Import": true,
	"Edit": true, "Modify": true, "Patch": true, "Put": true, "Post": true,
	"Insert": true, "Upsert": true, "Append": true, "Clear": true, "Clean": true,
	"Purge": true, "Drop": true, "Close": true, "Open": true, "Start": true,
	"Stop": true, "Pause": true, "Resume": true, "Trigger": true, "Run": true,
	"Exec": true, "Execute": true, "Apply": true, "Assign": true, "Unassign": true,
	"Freeze": true, "Unfreeze": true, "Ban": true, "Unban": true, "Block": true,
	"Unblock": true, "Mute": true, "Unmute": true, "Mark": true, "Ack": true,
	"Confirm": true, "Complete": true, "Finish": true, "Abort": true, "Retry": true,
	"Replay": true, "Sync": true, "Push": true, "Pull": true, "Withdraw": true,
	"Deposit": true, "Debit": true, "Credit": true, "Charge": true, "Consume": true,
	"Deduct": true, "Adjust": true, "Exchange": true, "Convert": true, "Redeem": true,
	"Claim": true, "Register": true, "Unregister": true, "Logout": true, "Kick": true,
	"Archive": true, "Restore": true, "Recover": true, "Rotate": true, "Switch": true,
	"Toggle": true, "Move": true, "Copy": true, "Clone": true, "Merge": true,
	"Split": true, "Rename": true,
}

func isReadMethod(method string) bool {
	words := camelWords(method)
	hasRead := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		// CheckIn / CheckOut are writes ("签到"), not health checks.
		if w == "Check" && i+1 < len(words) && (words[i+1] == "In" || words[i+1] == "Out") {
			return false
		}
		if i == 0 && w == "Check" {
			return true
		}
		if strictReadVerbs[w] {
			return true
		}
		if writeVerbs[w] {
			return false
		}
		if readWords[w] {
			hasRead = true
		}
	}
	return hasRead
}

func camelWords(s string) []string {
	var out []string
	for _, part := range strings.Split(s, "_") {
		if part == "" {
			continue
		}
		runes := []rune(part)
		start := 0
		for i := 1; i < len(runes); i++ {
			prev, cur := runes[i-1], runes[i]
			prevUp := prev >= 'A' && prev <= 'Z'
			curUp := cur >= 'A' && cur <= 'Z'
			prevLowOrDig := (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9')
			nextLow := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if (curUp && prevLowOrDig) || (curUp && prevUp && nextLow) {
				out = append(out, string(runes[start:i]))
				start = i
			}
		}
		out = append(out, string(runes[start:]))
	}
	return out
}

// checkIDL reads the service's Thrift: money fields as double, write methods
// without request_id, methods without a comment.
func checkIDL(f idlFile, api bool, moneyName *regexp.Regexp) []Finding {
	rel := f.rel
	if rel == "" {
		rel = f.path
	}
	var out []Finding
	out = append(out, checkIgnoreDirectives(rel, f.Lines)...)
	isCommonFile := filepath.Base(filepath.Dir(f.path)) == "common"
	var keyReqs []string // file `<name>_key` fields in requests: this IDL needs the upload method
	if api {
		out = append(out, checkDomainFile(f)...)
	}
	// First pass: struct fields.
	fields := map[string]map[string]bool{} // struct -> field names
	for _, st := range f.Structs {
		cur := st.Name
		fields[cur] = map[string]bool{}
		var total *thrift.Field // a list response's total belongs in common.PageInfo
		list := false
		for i, fd := range st.Fields {
			typ, name, line := fd.Type, fd.Name, fd.Source
			fields[cur][name] = true
			if !isCommonFile && (name == "page_size" || (name == "page" && typ != "common.PageReq" && typ != "common.PageInfo")) && !ignored(line, "paging") {
				out = append(out, Finding{rel, fd.Line, "paging", fmt.Sprintf("%s.%s: paging is `common.PageReq page` in a request and `common.PageInfo page` in a response (include \"../common/common.thrift\"; the service applies the defaults with pagex.Normalize), not loose page / page_size fields", cur, name)})
			}
			if !isCommonFile && name == "total" {
				total = &st.Fields[i]
			}
			if !isCommonFile && name == "items" && strings.HasPrefix(typ, "list<") {
				list = true
			}
			if !isCommonFile && fileWord.MatchString(name) && !ignored(line, "file-field") {
				isReq := isReqStruct(cur)
				plain := typ == "string" || typ == "binary"
				switch {
				case strings.HasSuffix(name, "_path"):
					out = append(out, Finding{rel, fd.Line, "file-field", fmt.Sprintf("%s.%s: a file is `<name>_key` in a request (the key the client got with its upload link) and `<name>_url` in a response (the service builds the URL: rt.S3.Public().URL(key) for a public file, rt.S3.PresignGet for a private one); the database stores the key; nothing is a path for a client to complete", cur, name)})
				case strings.HasSuffix(name, "_url") && isReq:
					out = append(out, Finding{rel, fd.Line, "file-field", fmt.Sprintf("%s.%s: a client sends the key of the file it uploaded (`%s_key`), not a URL; the URL is built by the service when it answers", cur, name, strings.TrimSuffix(name, "_url"))})
				case isReq && (typ == "binary" || (plain && fileContentSuffix.MatchString(name))):
					out = append(out, Finding{rel, fd.Line, "file-field", fmt.Sprintf("%s.%s carries the file's content: a file never travels in a request (the gateway body limit is 1 MiB and nothing should buffer it). The client asks the service's GetUploadURL for a presigned PUT link, uploads to S3 itself, and sends the key as `%s_key`", cur, name, fileContentSuffix.ReplaceAllString(name, ""))})
				case isReq && plain && fileLastWord.MatchString(name):
					out = append(out, Finding{rel, fd.Line, "file-field", fmt.Sprintf("%s.%s is a bare %s field: if it is the file, the client sends the key it got from GetUploadURL as `%s_key` (never the content, never a URL); if it is something about the file, say what (`%s_name`, `%s_type`), or mark the line `// devkit:lint-ignore file-field`", cur, name, typ, name, name, name)})
				}
			}
			if !isCommonFile && isReqStruct(cur) && fileWord.MatchString(name) && strings.HasSuffix(name, "_key") {
				keyReqs = append(keyReqs, name)
			}
			isRate := rateName.MatchString(name)
			isMoney := moneyName.MatchString(name) && !countField(name) && !isRate
			switch {
			case typ == "double" && (isMoney || isRate) && !ignored(line, "no-float-money"):
				out = append(out, Finding{rel, fd.Line, "no-float-money", fmt.Sprintf("%s.%s is double: money is common.Money and a rate is common.Decimal (strings; floats cannot hold 0.1)", cur, name)})
			case isMoney && !isMoneyType(typ) && !ignored(line, "money-type"):
				out = append(out, Finding{rel, fd.Line, "money-type", fmt.Sprintf("%s.%s is %s: a money field is common.Money (include \"../common/common.thrift\"; a decimal amount string plus a currency code), or list<common.Money>", cur, name, typ)})
			case isRate && !isRateType(typ) && !ignored(line, "rate-type"):
				out = append(out, Finding{rel, fd.Line, "rate-type", fmt.Sprintf("%s.%s is %s: odds, fee rates, FX rates and percentages are common.Decimal (include \"../common/common.thrift\"; a decimal string like \"1.85\")", cur, name, typ)})
			}
		}
		if total != nil && list && !ignored(total.Source, "paging") {
			out = append(out, Finding{rel, total.Line, "paging", fmt.Sprintf("%s.total: a list response carries `common.PageInfo page` (page, page_size, total) next to its items, not a loose total", cur)})
		}
	}
	// Second pass: methods.
	returns := map[string]bool{} // struct names a method returns
	hasGetUploadURL := false
	for _, m := range f.Methods() {
		method, line := m.Name, m.Source
		returns[strings.TrimPrefix(m.Returns, "common.")] = true
		returns[m.Returns] = true
		if method == "GetUploadURL" {
			hasGetUploadURL = true
			// Its response is upload_url + file_key + expires_in and nothing else: a file URL in it ends
			// up written into a JSON config or sent back in a request, and the database then holds an
			// address that a change of domain, bucket or CDN cannot follow (the key is what is stored;
			// read endpoints build the URL).
			if !ignored(line, "upload-method") {
				for _, f := range sortedFields(fields[strings.TrimPrefix(m.Returns, "common.")]) {
					if !uploadRespFields[f] {
						out = append(out, Finding{rel, m.Line, "upload-method", fmt.Sprintf("GetUploadURL returns %s.%s: the response carries only upload_url, file_key and expires_in. A file URL here gets written into JSON configs or sent back in requests, and the database ends up holding addresses; store the key (`<name>_key`, also inside JSON) and let the read endpoint build the URL", m.Returns, f)})
					}
				}
			}
		} else if !isCommonFile && uploadMethod.MatchString(method) && !ignored(line, "upload-method") {
			out = append(out, Finding{rel, m.Line, "upload-method", fmt.Sprintf("%s: a service has one upload method, GetUploadURL(kind, content_type) → upload_url + file_key, and a kind per file (enum UploadKind in an RPC service, a string in a gateway); not one method per file field. Add a kind instead of this method", method)})
		}
		if !m.Commented && !ignored(line, "method-comment") {
			out = append(out, Finding{rel, m.Line, "method-comment", fmt.Sprintf("%s has no comment: the first sentence is the endpoint's title in /docs", method)})
		}
		// the first sentence of the comment is the /docs sidebar entry: short, no punctuation
		if api && !ignored(line, "method-title") {
			if title, ok := methodTitle(m.Comment); ok {
				if n := len([]rune(title)); n > maxTitleRunes {
					out = append(out, Finding{rel, m.Line, "method-title", fmt.Sprintf("%s: its title %q is %d characters, at most %d: the first sentence of the comment is the entry in the /docs sidebar, so keep it a short noun phrase (登录, 角色列表, 找回密码 1 核对账号) and put rules, codes and details after the first 。", method, title, n, maxTitleRunes)})
				} else if titlePunct.MatchString(title) {
					out = append(out, Finding{rel, m.Line, "method-title", fmt.Sprintf("%s: its title %q contains punctuation: the first sentence of the comment is the entry in the /docs sidebar, a short noun phrase without ，、；：（）; put details after the first 。 and prefix a group with · or a number (验证码·查询, 找回密码 1 核对账号), not ：, which apidoc treats as the end of the title", method, title)})
				}
			}
		}
		// a brute-force surface needs its own request-rate limit
		where, isGet := method, false
		for _, r := range m.Routes {
			where += " " + r.Path
			isGet = isGet || r.Verb == "get"
		}
		if limit, _ := m.Tag("limit"); api && sensitiveMethod.MatchString(where) && limit == "" && !ignored(line, "limit") {
			out = append(out, Finding{rel, m.Line, "limit", fmt.Sprintf("%s takes credentials or codes: add `// @limit <count>/m` above it (per client IP; the gateway's guard enforces it), for example `// @limit 30/m`", method)})
		}
		if isReadMethod(method) || isGet || ignored(line, "request-id") {
			continue
		}
		if !fields[m.Request]["request_id"] {
			what, req := "RPC method", m.Request
			if api {
				what = "POST endpoint"
			}
			if req == "" {
				req = "a method without a request"
			}
			out = append(out, Finding{rel, m.Line, "request-id", fmt.Sprintf("%s %s looks like a write (name does not read like a query) but %s has no request_id field; add `1: string request_id` so the framework makes it idempotent, or mark the line `// devkit:lint-ignore request-id` if it truly changes nothing", what, method, req)})
		}
	}
	if len(keyReqs) > 0 && !hasGetUploadURL && len(f.Services) > 0 {
		if svc := f.Services[len(f.Services)-1]; !ignored(svc.Source, "upload-method") {
			what := "the one upload method GetUploadURL(kind, content_type) → upload_url + file_key"
			if !api && !slices.Contains(f.Enums, "UploadKind") {
				what += " and an enum UploadKind listing the kinds of file it signs links for"
			}
			out = append(out, Finding{rel, svc.Line, "upload-method", fmt.Sprintf("requests carry file keys (%s) but this service has no GetUploadURL: the client must get each key from %s, and the write method checks the key is the caller's and the object exists (Stat) before storing it", strings.Join(keyReqs, ", "), what)})
		}
	}
	var responses []thrift.Struct
	for _, st := range f.Structs {
		if returns[st.Name] || strings.HasSuffix(st.Name, "Resp") {
			responses = append(responses, st)
		}
	}
	return append(out, checkRespShapes(rel, responses, api)...)
}

// isReqStruct: a request struct (the input of a method).
func isReqStruct(name string) bool { return strings.HasSuffix(name, "Req") }

// sensitiveMethod: a method name or path that takes credentials or
// one-time codes, which someone will try to guess.
var sensitiveMethod = regexp.MustCompile(`(?i)login|register|signup|password|passwd|otp|captcha|verifycode|sendcode|sms|resetpwd|forgot`)

// maxTitleRunes: a method title is a menu entry, not a sentence.
const maxTitleRunes = 12

// titlePunct: punctuation that means the title is carrying details (or a
// group prefix written with ：, which apidoc cuts the title at).
var titlePunct = regexp.MustCompile(`[，、；：（）,;:()]`)

// methodTitle returns the title apidoc shows for a method: the first sentence
// (up to the first 。 or ". ") of the first line of the comment above it that
// is not a directive (@public, @perm, ...). ok is false when there is no such
// line (method-comment reports that).
func methodTitle(comment []string) (title string, ok bool) {
	for _, t := range comment {
		t = strings.TrimSpace(strings.TrimLeft(t, "/* "))
		if t == "" || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "devkit:") {
			continue
		}
		for _, sep := range []string{"。", ". "} {
			if k := strings.Index(t, sep); k > 0 {
				t = t[:k]
			}
		}
		return strings.TrimSpace(t), true
	}
	return "", false
}

// bizLiteral: NewBizStatusError(<anything>, "...") with a string literal as the message.
var bizLiteral = regexp.MustCompile(`NewBizStatusError\([^,]+,\s*"`)

var bizCodeRE = regexp.MustCompile(`NewBizStatusError\(\s*(\d{3,5})\s*,|\bCode\w*\s*=\s*(\d{3,5})\b`)

// checkErrorCodes: every business code used in Go is a row of idl/errors.md.
func checkErrorCodes(root string, goFiles []string, errorsMD string) []Finding {
	data, err := os.ReadFile(errorsMD)
	if err != nil {
		return nil
	}
	registered := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\|\s*(\d{3,5})\s*\|`).FindAllStringSubmatch(string(data), -1) {
		registered[m[1]] = true
	}
	var out []Finding
	for _, rel := range goFiles {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, m := range bizCodeRE.FindAllStringSubmatch(line, -1) {
				code := m[1]
				if code == "" {
					code = m[2]
				}
				if code == "0" || registered[code] || ignored(line, "error-code") {
					continue
				}
				out = append(out, Finding{rel, i + 1, "error-code", fmt.Sprintf("business code %s is not in idl/errors.md; register it there first (one meaning per code, never reused)", code)})
			}
		}
	}
	return out
}
