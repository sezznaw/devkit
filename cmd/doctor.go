package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/devkit-infra/devkit/internal/config"
	"github.com/devkit-infra/devkit/internal/deps"
	"github.com/devkit-infra/devkit/internal/installer"
	"github.com/devkit-infra/devkit/internal/registry"
	"github.com/devkit-infra/devkit/internal/ui"
)

var doctorFlags struct {
	fix bool
}

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check (and with --fix install) the tools needed to build services: git, Go, kitex, thriftgo, hz",
	Long: `doctor reports the state of git, Go and the code generators: kitex and
thriftgo for RPC services, hz for API services. Their versions are the team's,
taken from the service templates, and a tool of another version counts as a
problem. With --fix it installs or replaces
what is needed: Go from go.dev into ~/.devkit/go (only when no Go is present),
the generators with go install. It also asks go.dev whether the Go on this
machine is behind the newest patch release of its version: those releases are
security fixes of the standard library, and --fix does not apply them, it
names the command. Installed tools are put on PATH through
~/.devkit/env, and your shell profile (~/.zshrc, or ~/.bashrc / ~/.bash_profile
for bash) is made to source it; restart the shell afterwards. 'devkit ngs' runs
the same check automatically, and so does 'devkit nas'.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		want, source := teamVersions(cmd)
		if !doctorFlags.fix {
			problems := 0
			patch, patchErr := deps.CheckGoPatch(cmd.Context())
			for _, s := range deps.Check(cmd.Context(), want) {
				state := ui.Stdout.Green("ok     ") + " " + s.Version
				switch {
				case s.Name == "go" && !s.Missing && patch.Newest != "":
					state = ui.Stdout.Attention("OLD    ") + " " + s.Version + ui.Stdout.Yellow("  the newest "+goMinor(s.Version)+" is "+patch.Newest)
				case s.Name == "go" && !s.Missing && patch.Unsupported:
					state = ui.Stdout.Attention("OLD    ") + " " + s.Version + ui.Stdout.Yellow("  gets no security fixes any more; maintained: "+strings.Join(patch.Supported, ", "))
				case s.Missing:
					problems++
					state = ui.Stdout.Failure("MISSING")
					if s.Hint != "" {
						state += "  " + s.Hint
					}
				case s.Wanted != "":
					problems++
					state = ui.Stdout.Attention("WRONG  ") + " " + s.Version + ui.Stdout.Yellow("  the team uses "+s.Wanted)
				}
				fmt.Printf("%-10s %s\n", s.Name, state)
			}
			versions := "kitex " + want.KitexVersion + ", thriftgo " + want.ThriftgoVersion
			if want.HzVersion != "" {
				versions += ", hz " + want.HzVersion
			}
			fmt.Println(ui.Stdout.Dim("team versions from " + source + ": " + versions))
			if problems > 0 {
				fmt.Printf("\n%s; run `devkit doctor --fix`\n", ui.Stdout.Attention(fmt.Sprintf("%d problem(s)", problems)))
			}
			// Not one of the problems above: --fix does not touch the Go of the machine.
			switch {
			case patch.Newest != "":
				fmt.Printf("\n%s\n", ui.Stdout.Attention("Go "+patch.Installed+" is behind "+patch.Newest+": patch releases fix security holes in the standard library."))
				fmt.Println("  go env -w GOTOOLCHAIN=go" + patch.Newest + "    (or install that release); `make vuln` in a service shows what the old one is open to")
			case patch.Unsupported:
				fmt.Printf("\n%s\n", ui.Stdout.Attention("Go "+goMinor(patch.Installed)+" gets no security fixes any more."))
				fmt.Println("  the Go version of a team is GoVersion in the service templates; go.dev maintains " + strings.Join(patch.Supported, ", "))
			case patchErr != nil:
				fmt.Println(ui.Stdout.Dim("could not ask go.dev whether a newer Go patch release exists (offline?)"))
			}
			return nil
		}
		r := ui.New(1)
		var statuses []deps.Status
		err := r.Step("Checking and installing tools", func(s *ui.Step) error {
			var err error
			statuses, err = deps.Ensure(cmd.Context(), want, s)
			return err
		})
		if err != nil {
			r.Failed(err)
			return err
		}
		r.Done("all tools ready")
		if hint := deps.PathHint(statuses); hint != "" {
			fmt.Println(hint)
		}
		return nil
	},
}

// goMinor is "1.26" for "1.26.8".
func goMinor(v string) string {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return v
	}
	return parts[0] + "." + parts[1]
}

// teamVersions reads the tool versions every service uses from the newest
// service template. Offline, the versions known when this devkit was built
// are used and named as such.
func teamVersions(cmd *cobra.Command) (deps.Want, string) {
	fallback := deps.Want{KitexVersion: deps.DefaultKitexVersion, ThriftgoVersion: deps.DefaultThriftgoVersion}
	cfg, err := config.Load()
	if err != nil {
		return fallback, "this devkit build (config unreadable)"
	}
	src, err := registry.Open(cfg)
	if err != nil {
		return fallback, "this devkit build (no registry configured)"
	}
	in := &installer.Installer{Source: src, Log: func(string, ...any) {}}
	comp, err := in.Latest(cmd.Context(), serviceComponent)
	if err != nil {
		return fallback, "this devkit build (registry unreachable)"
	}
	want := fallback
	if v := comp.VarByName("KitexVersion"); v != nil && v.Default != "" {
		want.KitexVersion = v.Default
	}
	if v := comp.VarByName("ThriftgoVersion"); v != nil && v.Default != "" {
		want.ThriftgoVersion = v.Default
	}
	source := "template " + comp.Name + "@" + comp.Version
	// hz comes from the API template. A registry without it (an older one, or
	// a team that has no API services) simply has no hz to check.
	if api, err := in.Latest(cmd.Context(), apiComponent); err == nil {
		if v := api.VarByName("HzVersion"); v != nil && v.Default != "" {
			want.HzVersion = v.Default
			source = "templates " + comp.Name + "@" + comp.Version + " and " + api.Name + "@" + api.Version
		}
	}
	return want, source
}

func init() {
	doctorCmd.Flags().BoolVar(&doctorFlags.fix, "fix", false, "install missing tools and replace ones of another version")
	rootCmd.AddCommand(doctorCmd)
}
