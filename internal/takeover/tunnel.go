package takeover

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Tunnel is the one ssh connection to the node: a control master with the
// local forwards (-L, cluster addresses) and one remote forward (-R, the
// node's port that reaches the local service). The system ssh is used so
// the developer's keys, agent and ~/.ssh/config apply.
type Tunnel struct {
	Target     string // takeover@host
	sock       string
	recordPath string
	ports      []int
	cmd        *exec.Cmd
	stderr     bytes.Buffer
	done       chan error
}

var (
	sshTargetRE   = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:]+\])$`)
	serviceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// ValidateSSHTarget rejects leading dashes, whitespace and shell metacharacters
// so an untrusted takeover_ssh in devkit.yaml can never inject ssh flags like
// -oProxyCommand=...
func ValidateSSHTarget(target string) error {
	if target == "" {
		return fmt.Errorf("takeover: empty ssh target")
	}
	if len(target) > 253 || strings.HasPrefix(target, "-") || !sshTargetRE.MatchString(target) {
		return fmt.Errorf("takeover: invalid ssh target %q (expected [user@]host without leading '-' or spaces)", target)
	}
	if _, host, ok := strings.Cut(target, "@"); ok && strings.HasPrefix(host, "-") {
		return fmt.Errorf("takeover: invalid ssh host in %q", target)
	}
	return nil
}

// ValidServiceName reports whether name is a safe service identifier.
func ValidServiceName(name string) bool {
	return serviceNameRE.MatchString(name)
}

// ValidateServiceArg validates the optional service argument sent over ssh.
func ValidateServiceArg(service string) error {
	if service == "" || service == AllServices {
		return nil
	}
	if !ValidServiceName(service) {
		return fmt.Errorf("takeover: invalid service name %q", service)
	}
	return nil
}

// ForwardRecord mirrors $HOME/.devkit/forwards/<pid>.json read by kit-common's
// nacosx.CheckRegistration to refuse local registration through a dev tunnel.
type ForwardRecord struct {
	PID    int    `json:"pid"`
	Target string `json:"target"`
	Ports  []int  `json:"ports"`
}

// WriteForwardRecord atomically records the local TCP ports forwarded by this
// process under ~/.devkit/forwards/<pid>.json (mode 0600) and sweeps records
// left behind by dead processes.
func WriteForwardRecord(target string, forwards []Forward) (string, []int, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", nil, err
	}
	dir := filepath.Join(home, ".devkit", "forwards")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	// Sweep records left by crashed processes.
	if existing, err := filepath.Glob(filepath.Join(dir, "*.json")); err == nil {
		for _, f := range existing {
			var rec ForwardRecord
			if b, rerr := os.ReadFile(f); rerr == nil && json.Unmarshal(b, &rec) == nil {
				if rec.PID > 0 && !processAlive(rec.PID) {
					_ = os.Remove(f)
				}
			}
		}
	}
	seen := map[int]bool{}
	ports := make([]int, 0, len(forwards))
	for _, f := range forwards {
		if f.LocalPort > 0 && f.Target != "" && !seen[f.LocalPort] {
			seen[f.LocalPort] = true
			ports = append(ports, f.LocalPort)
		}
	}
	sort.Ints(ports)
	rec := ForwardRecord{PID: os.Getpid(), Target: target, Ports: ports}
	b, err := json.Marshal(rec)
	if err != nil {
		return "", nil, err
	}
	p := filepath.Join(dir, fmt.Sprintf("%d.json", rec.PID))
	return p, ports, writeAtomic0600(p, b)
}

// Reverse is the -R: nodeIP:RemotePort -> 127.0.0.1:LocalPort. A zero
// RemotePort means no -R (devkit tunnel).
type Reverse struct {
	NodeIP     string
	RemotePort int
	LocalPort  int
}

// errRemotePortTaken is what ssh says when the -R port is in use on the node.
const errRemotePortTaken = "remote port forwarding failed"

// Open starts the connection and waits until it answers; it returns an error
// naming the ssh output when it does not. ok=false with a nil error means
// the remote port was taken (try another).
//
// target may be an alias of ~/.ssh/config, but one without LocalForward /
// RemoteForward lines of its own: ExitOnForwardFailure makes any forward
// that cannot be set up fatal, and ClearAllForwardings would drop ours too.
func Open(ctx context.Context, target, name string, forwards []Forward, rev Reverse) (t *Tunnel, taken bool, err error) {
	if err := ValidateSSHTarget(target); err != nil {
		return nil, false, err
	}
	if !ValidServiceName(name) {
		return nil, false, fmt.Errorf("takeover: invalid tunnel name %q", name)
	}
	// One control socket per service, not per process: a tool that died
	// without cleaning up (kill -9) leaves its ssh behind, and the next run
	// for the same service finds and ends it here; one still alive is refused.
	if err := EndStale(target, name); err != nil {
		return nil, false, err
	}
	sock, err := sockPath(name)
	if err != nil {
		return nil, false, err
	}
	args := []string{"-N", "-M", "-S", sock,
		"-o", "ControlPersist=no", "-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2",
		"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new"}
	for _, f := range forwards {
		if f.Target == "" {
			continue
		}
		args = append(args, "-L", fmt.Sprintf("127.0.0.1:%d:%s", f.LocalPort, f.Target))
	}
	if rev.RemotePort > 0 {
		args = append(args, "-R", fmt.Sprintf("%s:%d:127.0.0.1:%d", rev.NodeIP, rev.RemotePort, rev.LocalPort))
	}
	args = append(args, "--", target)
	t = &Tunnel{Target: target, sock: sock, done: make(chan error, 1)}
	t.cmd = exec.Command("ssh", args...)
	t.cmd.Stderr = &t.stderr
	// Its own process group: a Ctrl+C in the terminal must reach devkit,
	// which deregisters and removes the marker, not ssh first.
	t.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := t.cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("takeover: start ssh: %w", err)
	}
	go func() { t.done <- t.cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			t.Close()
			return nil, false, ctx.Err()
		case err := <-t.done:
			out := strings.TrimSpace(t.stderr.String())
			if strings.Contains(out, errRemotePortTaken) {
				return nil, true, nil
			}
			return nil, false, fmt.Errorf("takeover: ssh %s exited: %v\n%s", target, err, out)
		default:
		}
		if t.alive() {
			if recPath, ports, rerr := WriteForwardRecord(target, forwards); rerr == nil {
				t.recordPath = recPath
				t.ports = ports
			}
			return t, false, nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Close()
	return nil, false, fmt.Errorf("takeover: ssh %s did not come up in 20s\n%s", target, strings.TrimSpace(t.stderr.String()))
}

// maxControlSockLen keeps ControlPath plus OpenSSH's 17-byte ".XXXXXXXXXXXXXXXX"
// temporary bind suffix well below Darwin's 104-byte sockaddr_un.sun_path limit.
const maxControlSockLen = 84

func sockPath(name string) (string, error) {
	sum := sha256.Sum256([]byte(name))
	short := hex.EncodeToString(sum[:])[:12]
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		runDir := filepath.Join(home, ".devkit", "run")
		cand := filepath.Join(runDir, short+".sock")
		if len(cand) <= maxControlSockLen {
			if err := os.MkdirAll(runDir, 0o700); err != nil {
				return "", err
			}
			return cand, nil
		}
	}
	// Fallback when $HOME itself is unusually long (e.g. deeply nested test dirs):
	// private 0700 directory under /tmp verified to belong to our uid.
	fallbackDir := fmt.Sprintf("/tmp/devkit-%d", os.Getuid())
	if err := os.MkdirAll(fallbackDir, 0o700); err != nil {
		return "", err
	}
	st, err := os.Lstat(fallbackDir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("takeover: unsafe socket directory %s", fallbackDir)
	}
	if stat, ok := st.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Getuid() {
		return "", fmt.Errorf("takeover: socket directory %s is not owned by uid %d", fallbackDir, os.Getuid())
	}
	_ = os.Chmod(fallbackDir, 0o700)
	return filepath.Join(fallbackDir, short+".sock"), nil
}

var masterPID = regexp.MustCompile(`pid=(\d+)`)

// EndStale ends the ssh a previous run for name left behind (kill -9 does
// not clean up). A master whose devkit is still alive is not stale: then
// another devkit is running for the same name and this one refuses. Run it
// before planning ports, so the old forwards do not count as taken.
func EndStale(target, name string) error {
	if err := ValidateSSHTarget(target); err != nil {
		return err
	}
	sock, err := sockPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(sock); err != nil {
		return nil
	}
	out, err := exec.Command("ssh", "-S", sock, "-O", "check", "--", target).CombinedOutput()
	if err == nil {
		if m := masterPID.FindStringSubmatch(string(out)); m != nil {
			if pid, _ := strconv.Atoi(m[1]); pid > 0 && parentAlive(pid) {
				return fmt.Errorf("takeover: another devkit %s is running on this machine (ssh pid %d); stop it first", name, pid)
			}
		}
		_ = exec.Command("ssh", "-S", sock, "-O", "exit", "--", target).Run()
		time.Sleep(300 * time.Millisecond)
	}
	os.Remove(sock)
	return nil
}

// parentAlive says whether the parent of pid (the devkit that started this
// ssh) is still running; an orphaned ssh has init as parent.
func parentAlive(pid int) bool {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	ppid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if ppid <= 1 {
		return false
	}
	return syscall.Kill(ppid, 0) == nil
}

// alive asks the control master.
func (t *Tunnel) alive() bool {
	return exec.Command("ssh", "-S", t.sock, "-O", "check", "--", t.Target).Run() == nil
}

// Done is closed with ssh's exit error when the connection ends.
func (t *Tunnel) Done() <-chan error { return t.done }

// Forward adds a -L while running.
func (t *Tunnel) Forward(f Forward) error {
	if err := t.control("forward", "-L", fmt.Sprintf("127.0.0.1:%d:%s", f.LocalPort, f.Target)); err != nil {
		return err
	}
	if f.LocalPort > 0 && !slices.Contains(t.ports, f.LocalPort) {
		t.ports = append(t.ports, f.LocalPort)
		sort.Ints(t.ports)
		t.syncForwardRecord()
	}
	return nil
}

// Cancel removes a -L while running.
func (t *Tunnel) Cancel(f Forward) error {
	err := t.control("cancel", "-L", fmt.Sprintf("127.0.0.1:%d:%s", f.LocalPort, f.Target))
	if idx := slices.Index(t.ports, f.LocalPort); idx >= 0 {
		t.ports = slices.Delete(t.ports, idx, idx+1)
		t.syncForwardRecord()
	}
	return err
}

func (t *Tunnel) syncForwardRecord() {
	if t == nil || t.recordPath == "" {
		return
	}
	rec := ForwardRecord{PID: os.Getpid(), Target: t.Target, Ports: t.ports}
	if b, err := json.Marshal(rec); err == nil {
		_ = writeAtomic0600(t.recordPath, b)
	}
}

func (t *Tunnel) control(op string, spec ...string) error {
	if err := ValidateSSHTarget(t.Target); err != nil {
		return err
	}
	args := append([]string{"-S", t.sock, "-O", op}, spec...)
	args = append(args, "--", t.Target)
	if out, err := exec.Command("ssh", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("ssh -O %s: %v %s", op, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Close ends the connection and removes the forwarded-port record.
func (t *Tunnel) Close() {
	if t == nil {
		return
	}
	if t.recordPath != "" {
		_ = os.Remove(t.recordPath)
		t.recordPath = ""
	}
	if t.cmd == nil {
		return
	}
	_ = exec.Command("ssh", "-S", t.sock, "-O", "exit", "--", t.Target).Run()
	select {
	case <-t.done:
	case <-time.After(2 * time.Second):
		if t.cmd.Process != nil {
			_ = syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
			_ = t.cmd.Process.Kill()
		}
	}
	os.Remove(t.sock)
}

// FetchEnv runs the node side: `ssh -- target <service>`; the ForceCommand of
// the takeover account answers with Env and ignores anything else.
func FetchEnv(ctx context.Context, target, service string) (*Env, error) {
	if err := ValidateSSHTarget(target); err != nil {
		return nil, err
	}
	if err := ValidateServiceArg(service); err != nil {
		return nil, err
	}
	sshArgs := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", "-o", "ClearAllForwardings=yes", "--", target}
	if service != "" {
		sshArgs = append(sshArgs, service)
	}
	cmd := exec.CommandContext(ctx, "ssh", sshArgs...) // env fetch: no forwards wanted
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("takeover: ssh %s: %v\n%s\n(is your public key in the takeover account? ask the person who runs the environment)", target, err, strings.TrimSpace(stderr.String()))
	}
	var env Env
	if err := decodeJSON(out, &env); err != nil {
		return nil, fmt.Errorf("takeover: the node answered with something that is not the environment description (%d bytes, %w); run `ssh %s` by hand and look at its first line (not shown here: it may hold credentials)", len(out), err, target)
	}
	if env.Version != 1 {
		return nil, fmt.Errorf("takeover: node side speaks version %d, this devkit expects 1; update devkit on one side", env.Version)
	}
	for _, k := range []string{"NACOS_NAMESPACE", "NACOS_USERNAME", "NACOS_PASSWORD"} {
		if env.EnvVars[k] == "" {
			return nil, fmt.Errorf("takeover: the node side did not return %s (its --secret / deployments give it); check the ForceCommand flags and RBAC on the node", k)
		}
	}
	return &env, nil
}

// PortOf parses a service.addr ("8100", ":8100", "0.0.0.0:8100").
func PortOf(addr string) (int, error) {
	addr = strings.TrimSpace(addr)
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		addr = addr[i+1:]
	}
	n, err := strconv.Atoi(addr)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("takeover: cannot read a port from service.addr %q", addr)
	}
	return n, nil
}
