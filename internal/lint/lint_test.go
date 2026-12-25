package lint

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestCheckGoFile(t *testing.T) {
	dir := t.TempDir()
	src := `package x
import "net/http"
var c = &http.Client{}          // caught
var r = redis.NewClient(nil)    //devkit:lint-ignore no-direct-middleware
func f() { fmt.Println("x"); zlog.Info("ok") }
type Bet struct { Amount float64; Odds float64 }
var p = rt.Provider("pay")
// fmt.Println in a comment is fine
const ddl = "CREATE TABLE IF NOT EXISTS bet (id BIGINT)"
func m(db *gorm.DB) { _ = db.AutoMigrate(&Bet{}) }
func ok(rt *kitexx.Runtime) { _ = rt.AutoMigrate(Bet{}) }
func (Bet) TableName() string { return "bet" }
`
	os.WriteFile(filepath.Join(dir, "a.go"), []byte(src), 0o644)
	mg, mn := moneyPattern([]string{"odds"})
	fs, err := checkGoFile(dir, "a.go", goCheck{isVendor: false, vendorRule: true, moneyGo: mg})
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, f := range fs {
		rules = append(rules, f.Rule)
	}
	got := strings.Join(rules, ",")
	for _, want := range []string{"no-direct-middleware", "use-zlog", "no-float-money", "vendor-only", "schema-in-lib"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Count(got, "no-direct-middleware") != 1 {
		t.Errorf("the ignored redis line must not count: %s", got)
	}
	if strings.Count(got, "no-float-money") != 1 {
		t.Errorf("one finding per line: %s", got)
	}
	if strings.Count(got, "schema-in-lib") != 3 {
		t.Errorf("DDL string, db.AutoMigrate and TableName are findings, rt.AutoMigrate is not: %s", got)
	}
	_ = mn
	if fs2, _ := checkGoFile(dir, "a.go", goCheck{isVendor: true, vendorRule: true, moneyGo: mg}); strings.Contains(joinRules(fs2), "vendor-only") {
		t.Error("the vendor service may call providers")
	}
}

func joinRules(fs []Finding) string {
	var r []string
	for _, f := range fs {
		r = append(r, f.Rule)
	}
	return strings.Join(r, ",")
}

func TestCheckIDL(t *testing.T) {
	dir := t.TempDir()
	idl := `namespace go x
struct GetProfileReq {
    1: i64 uid
}
struct UpdateNameReq {
    1: string request_id
    2: string name
}
struct TransferReq {
    1: i64 uid
    2: double amount
    3: i64 fee
    4: common.Money stake
    5: list<common.Money> payouts
    6: string currency_note
    7: i64 total
    8: double odds
    9: string fee_rate
    10: common.Decimal fx_rate
    11: i64 duration_ms
    12: string feedback
}
struct Resp {
    1: string result
}
struct UploadAvatarReq {
    1: string request_id
    2: string avatar_url
    3: string callback_url
    4: string logo_key
}
struct ProfileResp {
    1: string avatar_path
    2: string avatar_url
    3: string avatar_key
    4: string download_url
}
service S {
    // 取资料。
    Resp MemberGetProfile(1: GetProfileReq req) (api.post="/v1/member/getProfile")
    // 改名。
    Resp MemberUpdateName(1: UpdateNameReq req) (api.post="/v1/member/updateName")
    Resp WalletTransfer(1: TransferReq req) (api.post="/v1/wallet/transfer")
    // 自检。
    Resp EgressCheck(1: GetProfileReq req)
}
`
	p := filepath.Join(dir, "s.thrift")
	os.WriteFile(p, []byte(idl), 0o644)
	_, mn := moneyPattern(nil)
	tf, err := readIDLFile(p, "")
	if err != nil {
		t.Fatal(err)
	}
	fs := checkIDL(tf, true, mn)
	got := joinRules(fs)
	if strings.Count(got, "request-id") != 1 || !strings.Contains(joinMessages(fs), "WalletTransfer") {
		t.Errorf("only WalletTransfer lacks request_id: %v", fs)
	}
	if strings.Count(got, "method-comment") != 1 {
		t.Errorf("only WalletTransfer lacks a comment: %v", fs)
	}
	if strings.Count(got, "no-float-money") != 2 {
		t.Errorf("amount double and odds double: %v", fs)
	}
	if strings.Count(got, "rate-type") != 1 || !strings.Contains(joinMessages(fs), "TransferReq.fee_rate") {
		t.Errorf("only fee_rate string is the wrong rate type: %v", fs)
	}
	if strings.Count(got, "money-type") != 1 || !strings.Contains(joinMessages(fs), "TransferReq.fee is") {
		t.Errorf("only fee i64 is the wrong money type: %v", fs)
	}
	if msgs := joinMessages(fs); strings.Count(got, "file-field") != 2 || !strings.Contains(msgs, "UploadAvatarReq.avatar_url") || !strings.Contains(msgs, "ProfileResp.avatar_path") {
		t.Errorf("avatar_url in a request and avatar_path anywhere are the file-field findings (callback_url, logo_key, avatar_url / avatar_key / download_url in a response are fine): %v", fs)
	}
	// logo_key is sent in a request, so the service must have GetUploadURL
	if strings.Count(got, "upload-method") != 1 || !strings.Contains(joinMessages(fs), "logo_key") {
		t.Errorf("a request with a file key and no GetUploadURL is one upload-method finding: %v", fs)
	}
}

// TestUploadRules: the file travels outside the request, and a service has
// one upload method with a kind per file.
func TestUploadRules(t *testing.T) {
	dir := t.TempDir()
	idl := `namespace go ser_member
enum UploadKind {
    AVATAR = 1
}
struct GetUploadURLReq {
    1: i64 uid
    2: UploadKind kind
    3: string content_type
}
struct GetUploadURLResp {
    1: string upload_url
    2: string file_key
}
struct UpdateAvatarReq {
    1: string request_id
    2: string avatar_key
}
struct SetBannerReq {
    1: string request_id
    2: binary banner
    3: string logo_data
    4: string cover_base64
    5: string icon
    6: string file_name
    7: string document_type
    8: string export_format
    9: string photo_key
    10: string selfie // devkit:lint-ignore file-field
}
struct GetAvatarUploadReq {
    1: i64 uid
}
struct Resp {
    1: string avatar_url
    2: string avatar_key
}
service S {
    // 申请上传链接。
    GetUploadURLResp GetUploadURL(1: GetUploadURLReq req)
    // 换头像。
    Resp UpdateAvatar(1: UpdateAvatarReq req)
    // 设 banner。
    Resp SetBanner(1: SetBannerReq req)
    // 旧写法：一个字段一个上传接口。
    GetUploadURLResp GetAvatarUpload(1: GetAvatarUploadReq req)
    // 旧写法。
    GetUploadURLResp PresignBannerPut(1: GetAvatarUploadReq req)
}
`
	p := filepath.Join(dir, "ser-member.thrift")
	os.WriteFile(p, []byte(idl), 0o644)
	_, mn := moneyPattern(nil)
	tf, err := readIDLFile(p, "")
	if err != nil {
		t.Fatal(err)
	}
	fs := checkIDL(tf, false, mn)
	got, msgs := joinRules(fs), joinMessages(fs)
	// banner (binary), logo_data, cover_base64, icon (bare): four; file_name, document_type,
	// export_format, photo_key and the ignored selfie are fine
	if strings.Count(got, "file-field") != 4 {
		t.Errorf("file content and bare file fields in a request: %v", fs)
	}
	for _, want := range []string{"SetBannerReq.banner carries", "SetBannerReq.logo_data carries", "SetBannerReq.cover_base64 carries", "SetBannerReq.icon is a bare string"} {
		if !strings.Contains(msgs, want) {
			t.Errorf("missing %q: %v", want, fs)
		}
	}
	for _, fine := range []string{"file_name", "document_type", "export_format", "photo_key", "selfie", "GetUploadURLReq.content_type"} {
		if strings.Contains(msgs, fine+" ") || strings.Contains(msgs, fine+":") {
			t.Errorf("%s must not be a finding: %v", fine, fs)
		}
	}
	// GetAvatarUpload and PresignBannerPut are the per-field methods; GetUploadURL is the one allowed
	if strings.Count(got, "upload-method") != 2 || !strings.Contains(msgs, "GetAvatarUpload:") || !strings.Contains(msgs, "PresignBannerPut:") {
		t.Errorf("per-field upload methods are upload-method findings: %v", fs)
	}

	// an RPC service with keys in requests but no GetUploadURL and no UploadKind
	idl2 := `namespace go ser_x
struct SetLogoReq {
    1: string request_id
    2: string logo_key
}
struct Resp {}
service S {
    // 设 logo。
    Resp SetLogo(1: SetLogoReq req)
}
`
	p2 := filepath.Join(dir, "ser-x.thrift")
	os.WriteFile(p2, []byte(idl2), 0o644)
	tf2, _ := readIDLFile(p2, "")
	fs = checkIDL(tf2, false, mn)
	if strings.Count(joinRules(fs), "upload-method") != 1 || !strings.Contains(joinMessages(fs), "enum UploadKind") || !strings.Contains(joinMessages(fs), "logo_key") {
		t.Errorf("keys without GetUploadURL: %v", fs)
	}
	// GetUploadURL's response carries only upload_url, file_key, expires_in: a file_url is a finding
	idl4 := `namespace go ser_x
enum UploadKind { LOGO = 1 }
struct GetUploadURLReq {
    1: UploadKind kind
    2: string content_type
}
struct GetUploadURLResp {
    1: string upload_url
    2: string file_key
    3: i64 expires_in
    4: optional string file_url
}
service S {
    // 申请上传链接。
    GetUploadURLResp GetUploadURL(1: GetUploadURLReq req)
}
`
	p4 := filepath.Join(dir, "ser-up.thrift")
	os.WriteFile(p4, []byte(idl4), 0o644)
	tf4, _ := readIDLFile(p4, "")
	fs = checkIDL(tf4, false, mn)
	if strings.Count(joinRules(fs), "upload-method") != 1 || !strings.Contains(joinMessages(fs), "GetUploadURLResp.file_url") {
		t.Errorf("a file URL in the upload response is one upload-method finding: %v", fs)
	}
	os.WriteFile(p4, []byte(strings.Replace(idl4, "    4: optional string file_url\n", "", 1)), 0o644)
	tf4, _ = readIDLFile(p4, "")
	fs = checkIDL(tf4, false, mn)
	if strings.Contains(joinRules(fs), "upload-method") {
		t.Errorf("upload_url + file_key + expires_in is the allowed response: %v", fs)
	}

	// the same line-level opt-out on the service line
	idl3 := strings.Replace(idl2, "service S {", "service S { // devkit:lint-ignore upload-method", 1)
	os.WriteFile(p2, []byte(idl3), 0o644)
	tf2, _ = readIDLFile(p2, "")
	fs = checkIDL(tf2, false, mn)
	if strings.Contains(joinRules(fs), "upload-method") {
		t.Errorf("ignored: %v", fs)
	}
}

func TestUploadThroughGatewayRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "handler", "member"), 0o755)
	os.WriteFile(filepath.Join(dir, "handler", "member", "m.go"), []byte("package member\nfunc A(c *app.RequestContext) {\n\tf, _ := c.FormFile(\"avatar\")\n\t_ = deps.Runtime.S3.PutBytes(ctx, key, b, ct)\n\tform, _ := c.MultipartForm()\n\t_ = f\n\t_ = form\n}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "export.go"), []byte("package handler\nfunc B() { _ = rt.S3.PutBytes(ctx, key, b, ct) }\n"), 0o644)
	mg, _ := moneyPattern(nil)
	gw := goCheck{isAPI: true, moneyGo: mg}
	fs, _ := checkGoFile(dir, filepath.Join("handler", "member", "m.go"), gw)
	if strings.Count(joinRules(fs), "upload-through-gateway") != 3 {
		t.Errorf("FormFile, S3.PutBytes and MultipartForm in a gateway handler: %v", fs)
	}
	// an RPC service writing its own export file is fine, and so is a gateway file outside handler/
	fs, _ = checkGoFile(dir, "export.go", goCheck{isAPI: false, moneyGo: mg})
	if strings.Contains(joinRules(fs), "upload-through-gateway") {
		t.Errorf("rpc service: %v", fs)
	}
	fs, _ = checkGoFile(dir, "export.go", gw)
	if strings.Contains(joinRules(fs), "upload-through-gateway") {
		t.Errorf("outside handler/: %v", fs)
	}
}
func TestCheckErrorCodes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "h.go"), []byte("package h\nconst CodeMemberNotFound = 2001\nconst CodeNew = 2009\nvar e = kerrors.NewBizStatusError(5001, \"x\")\nvar f = kerrors.NewBizStatusError(5009, \"y\") //devkit:lint-ignore error-code\n"), 0o644)
	md := filepath.Join(dir, "errors.md")
	os.WriteFile(md, []byte("| code | 含义 |\n|---|---|\n| 2001 | 会员不存在 |\n| 5001 | 下游 |\n"), 0o644)
	fs := checkErrorCodes(dir, []string{"h.go"}, md)
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "2009") {
		t.Errorf("%v", fs)
	}
}

func joinMessages(fs []Finding) string {
	out := ""
	for _, f := range fs {
		out += f.Message + "\n"
	}
	return out
}

func TestOutboxRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "repo"), 0o755)
	os.WriteFile(filepath.Join(dir, "repo", "wallet.go"), []byte(`package repo
func (r *Repo) Debit() error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		_ = r.events.Publish(ctx, "events.wallet", "1", "wallet.debited", d)
		return r.events.PublishTx(ctx, tx, "events.wallet", "1", "wallet.debited", d)
	})
}
`), 0o644)
	os.WriteFile(filepath.Join(dir, "repo", "notify.go"), []byte(`package repo
func (r *Repo) Notify() error { return r.events.Publish(ctx, "events.member", "1", "member.updated", d) }
`), 0o644)
	_, mn := moneyPattern(nil)
	_ = mn
	fs, err := checkGoFile(dir, "repo/wallet.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(joinRules(fs), "outbox") != 1 {
		t.Errorf("Publish inside a transaction file: %v", fs)
	}
	fs, _ = checkGoFile(dir, "repo/notify.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if strings.Contains(joinRules(fs), "outbox") {
		t.Errorf("Publish without a transaction is fine: %v", fs)
	}
}

func TestDelayRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "handler"), 0o755)
	os.WriteFile(filepath.Join(dir, "handler", "h.go"), []byte(`package handler
func A() {
	time.AfterFunc(15*time.Minute, func() { cancel(orderNo) })
	t := time.NewTimer(time.Second) //devkit:lint-ignore delay
	_ = t
	_, _ = s.rt.Delay.Schedule(ctx, tx, "order.cancel-unpaid", orderNo, time.Now().Add(15*time.Minute), p)
}
`), 0o644)
	fs, err := checkGoFile(dir, "handler/h.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(joinRules(fs), "delay") != 1 {
		t.Errorf("one AfterFunc (the ignored NewTimer and Schedule are fine): %v", fs)
	}
}

func TestReportOnlyRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "conf"), 0o755)
	os.WriteFile(filepath.Join(dir, "conf", "dev.yaml"), []byte("mysql:\n  enabled: true\nreport:\n  source: platform\n  enabled: true\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "conf", "local.yaml"), []byte("report:\n  enabled: false\n"), 0o644)
	fs := checkReportOnly(dir, "ser-report")
	if len(fs) != 1 || fs[0].Rule != "report-only" || fs[0].File != "conf/dev.yaml" {
		t.Fatalf("%v", fs)
	}
}

func TestTestsRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "handler", "ser_api"), 0o755)
	os.WriteFile(filepath.Join(dir, "handler", "ser_api", "h.go"), []byte("package ser_api\n"), 0o644)
	if fs := checkTests(dir); len(fs) != 1 || fs[0].Rule != "tests" {
		t.Fatalf("hertz handler package without a test: %v", fs)
	}
	os.WriteFile(filepath.Join(dir, "handler", "ser_api", "h_test.go"), []byte("package ser_api\n"), 0o644)
	if fs := checkTests(dir); len(fs) != 0 {
		t.Fatalf("with a test: %v", fs)
	}
	os.WriteFile(filepath.Join(dir, "handler", "handler.go"), []byte("package handler\n"), 0o644)
	if fs := checkTests(dir); len(fs) != 1 || fs[0].File != "handler" {
		t.Fatalf("kitex handler package without a test: %v", fs)
	}
}

func TestLimitRule(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "ser-api.thrift")
	os.WriteFile(f, []byte(`struct AuthLoginReq { 1: string username }
struct AuthRegisterReq { 1: string request_id }
struct MemberGetProfileReq {}
service S {
    // 登录。
    AuthLoginResp AuthLogin(1: AuthLoginReq req) (api.post="/v1/auth/login")
    // 注册。
    // @limit 10/m
    AuthRegisterResp AuthRegister(1: AuthRegisterReq req) (api.post="/v1/auth/register")
    // 资料。
    MemberGetProfileResp MemberGetProfile(1: MemberGetProfileReq req) (api.post="/v1/member/getProfile")
}
`), 0o644)
	tf, err := readIDLFile(f, "")
	if err != nil {
		t.Fatal(err)
	}
	fs := checkIDL(tf, true, regexp.MustCompile(`$^`))
	if strings.Count(joinRules(fs), "limit") != 1 {
		t.Errorf("login without @limit, register with, profile not sensitive: %v", fs)
	}
	fs = checkIDL(tf, false, regexp.MustCompile(`$^`))
	if strings.Contains(joinRules(fs), "limit") {
		t.Errorf("RPC IDLs have no routes to limit: %v", fs)
	}
}

func TestLockRules(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "handler"), 0o755)
	os.MkdirAll(filepath.Join(dir, "app"), 0o755)
	os.WriteFile(filepath.Join(dir, "handler", "h.go"), []byte(`package handler
type S struct {
	mu sync.Mutex
	ok sync.RWMutex //devkit:lint-ignore mutex
}
func A() {
	ok, _ := rdb.SetNX(ctx, "lock:x", 1, time.Second).Result()
	_ = redisx.WithLock(ctx, rdb, "x", time.Second, fn)
}
`), 0o644)
	os.WriteFile(filepath.Join(dir, "app", "a.go"), []byte(`package app
var mu sync.Mutex
`), 0o644)
	fs, err := checkGoFile(dir, "handler/h.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(joinRules(fs), "mutex") != 1 || strings.Count(joinRules(fs), "lock") != 1 {
		t.Errorf("one mutex, one lock: %v", fs)
	}
	fs, _ = checkGoFile(dir, "app/a.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if strings.Contains(joinRules(fs), "mutex") {
		t.Errorf("a mutex in app/ is fine: %v", fs)
	}
}

func TestBindRule(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "handler"), 0o755)
	os.WriteFile(filepath.Join(dir, "handler", "h.go"), []byte(`package handler
func A(ctx context.Context, c *app.RequestContext) {
	var req X
	if err := c.BindAndValidate(&req); err != nil { return }
}
func B(ctx context.Context, c *app.RequestContext) {
	var req X
	if !hertzx.Bind(c, &req) { return }
}
`), 0o644)
	fs, err := checkGoFile(dir, "handler/h.go", goCheck{moneyGo: regexp.MustCompile(`$^`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(joinRules(fs), "bind") != 1 {
		t.Errorf("one BindAndValidate: %v", fs)
	}
}

func TestPortsTableRule(t *testing.T) {
	idl := t.TempDir()
	os.WriteFile(filepath.Join(idl, "ports.yaml"), []byte("ports:\n  a: 8100\n  b: 8100\n"), 0o644)
	fs := checkPortsTable(idl)
	if len(fs) != 1 || fs[0].Rule != "ports-table" || fs[0].File != "idl/ports.yaml" || fs[0].Line != 3 {
		t.Fatalf("unexpected ports-table findings: %+v", fs)
	}
	os.WriteFile(filepath.Join(idl, "ports.yaml"), []byte("ports:\n  a: 8100\n  b: 8110\n"), 0o644)
	if fs := checkPortsTable(idl); len(fs) != 0 {
		t.Fatalf("expected clean ports-table, got %+v", fs)
	}
}

func TestIsReadMethodLeadingCheckVsWriteVerbs(t *testing.T) {
	for _, rd := range []string{"CheckUpdate", "CheckAppUpdate", "CheckPayPasswordAllowed", "EgressCheck", "GetUploadURL"} {
		if !isReadMethod(rd) {
			t.Errorf("expected %q to be classified as a read method", rd)
		}
	}
	for _, wr := range []string{"CheckIn", "CheckOut", "SendVerifyCode", "SetStatus", "UpdateSiteConfig"} {
		if isReadMethod(wr) {
			t.Errorf("expected %q to be classified as a write method", wr)
		}
	}
}
