package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/devkit-infra/devkit/internal/lint"
	"github.com/devkit-infra/devkit/internal/workspace"
)

var lintCmd = &cobra.Command{
	Use:   "lint",
	Short: "Check the service against the team's rules (the ones in idl/AGENTS.md)",
	Long: `lint checks a service for the team's conventions, whoever (or whatever) wrote
the code. Generic rules, the same in every project: no middleware opened by
hand (rt.DB, rt.Redis, rt.Kafka, rt.S3, rt.Provider instead), request_id on
write methods, a comment on every IDL method, framework files untouched, zlog
for logging, idl.lock current, files as keys (<name>_key in, <name>_url out;
one GetUploadURL per service, nothing uploaded through the gateway),
conf/local.yaml listening on 127.0.0.1 only, no default on a column GORM fills
with the time (the service's structs and its tables in lib/). Project
rules, from <idl>/devkit.yaml:
  lint:
    vendor_service: ser-vendor      # third-party calls only here (rule vendor-only; unset: off)
    report_service: ser-report      # the one service that may open the report database (report-only; unset: off)
    money_words: [wager]            # added to the built-in money words (amount, balance, stake, payout, fee, ...)
    errors_dir: errors              # error-code Thrift files, one per domain (unset: rule off)
    error_ranges: {member: 2000-2999} # the codes each file may declare
    handler_methods: 8              # RPC methods one handler file may hold (handler-split)
    player_gateways: [ser-api]      # RPC methods these may call take the login from ctx, not req.Uid (rpc-uid-from-ctx; unset: off)
    disable: []                     # rules this project does not want (names: devkit lint --rules)
  idl/devkit.yaml and lint.redis_keys are signed (idl/registry.sig, devkit registry sign); rule
  registry-signed fails when they changed without a new signature and cannot be disabled.

Run it inside a service (make lint does), or in the project directory for
every service. A line can opt out of one rule with a comment:
  //devkit:lint-ignore <rule>        (Go)
  // devkit:lint-ignore <rule>       (Thrift)
  # devkit:lint-ignore <rule>        (conf/local.yaml)
Exit status 1 when there are findings, so CI stops.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if lintFlags.rules {
			for _, r := range lint.Rules {
				fmt.Printf("%-24s %s\n", r.Name, r.Summary)
			}
			return nil
		}
		total, err := runLint(cmd.Context())
		if err != nil {
			return err
		}
		if total > 0 {
			fmt.Fprintf(os.Stderr, "\n%d finding(s). Each line says what to do instead; idl/AGENTS.md has the reasons.\n", total)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "lint: no findings")
		return nil
	},
}

// isProjectScopedFile reports whether a Finding.File is already anchored at the
// project directory ("idl/...", "lib/...", "kit-common/...", "devkit.yaml")
// rather than relative to a single service root.
func isProjectScopedFile(file string) bool {
	f := filepath.ToSlash(file)
	return f == workspace.ConfigFile ||
		strings.HasPrefix(f, "idl/") ||
		strings.HasPrefix(f, "lib/") ||
		strings.HasPrefix(f, "kit-common/")
}

// runLint checks the service the command runs in, or every service of the
// project, prints the findings and returns how many there are.
func runLint(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	roots, single, err := updateScope()
	if err != nil {
		return 0, err
	}
	projectDir := workspace.Find(roots[0])
	idlDir := lintFlags.idl
	if idlDir == "" {
		if projectDir != "" {
			idlDir = filepath.Join(projectDir, workspace.IDLDir)
		} else {
			idlDir = filepath.Join(filepath.Dir(roots[0]), workspace.IDLDir)
		}
	}
	if st, err := os.Stat(idlDir); err != nil || !st.IsDir() {
		return 0, fmt.Errorf("IDL directory %s not found: clone the IDL repository there or pass --idl <dir> (refusing to skip IDL and project rules)", idlDir)
	}
	// Project rules live in the IDL repository (idl/devkit.yaml), so the
	// laptop and CI read the same file.
	rules, err := workspace.LoadProjectRules(idlDir)
	if err != nil {
		return 0, err
	}

	type findingKey struct {
		file, rule, msg string
		line            int
	}
	seen := map[findingKey]bool{}
	total := 0
	for i, root := range roots {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		pd := ""
		if i == 0 {
			pd = projectDir // project-level checks run once
		}
		lib := "" // with model_owners each service answers for its own tables, without it the first one for all
		if projectDir != "" && (i == 0 || len(rules.Lint.ModelOwners) > 0) {
			lib = filepath.Join(projectDir, "lib")
		}
		findings, err := lint.Run(lint.Options{
			Root:       root,
			IDLDir:     idlDir,
			ProjectDir: pd,
			LibDir:     lib,
			Rules:      rules.Lint,
		})
		if err != nil {
			return total, err
		}
		for _, f := range findings {
			f.File = filepath.ToSlash(f.File)
			if !single && !isProjectScopedFile(f.File) {
				f.File = filepath.ToSlash(filepath.Join(filepath.Base(root), f.File))
			}
			key := findingKey{file: f.File, line: f.Line, rule: f.Rule, msg: f.Message}
			if seen[key] {
				continue
			}
			seen[key] = true
			fmt.Fprintln(os.Stdout, f.String())
			total++
		}
	}
	return total, nil
}

var lintFlags struct {
	idl   string
	rules bool
}

func init() {
	lintCmd.Flags().StringVar(&lintFlags.idl, "idl", "", "the IDL checkout (default: <project>/idl; CI passes $IDL_DIR)")
	lintCmd.Flags().BoolVar(&lintFlags.rules, "rules", false, "list every rule with one line each (the name goes after //devkit:lint-ignore or in devkit.yaml disable) and exit")
	rootCmd.AddCommand(lintCmd)
}
