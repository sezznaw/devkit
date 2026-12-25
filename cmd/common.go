package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sezznaw/devkit/internal/buildinfo"
	"github.com/sezznaw/devkit/internal/config"
	"github.com/sezznaw/devkit/internal/installer"
	"github.com/sezznaw/devkit/internal/manifest"
	"github.com/sezznaw/devkit/internal/project"
	"github.com/sezznaw/devkit/internal/registry"
	"github.com/sezznaw/devkit/internal/ui"
	"github.com/sezznaw/devkit/internal/workspace"
)

// newInstaller locates the service the current directory belongs to and loads
// config, manifest and registry source for it.
func newInstaller(force, skipHooks bool) (*installer.Installer, error) {
	root, err := project.FindRoot(".")
	if err != nil {
		return nil, err
	}
	return newInstallerAt(root, force, skipHooks)
}

// newInstallerAt builds an installer for the service rooted at root.
func newInstallerAt(root string, force, skipHooks bool) (*installer.Installer, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	src, err := registry.Open(cfg)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Load(root)
	if err != nil {
		return nil, err
	}
	return &installer.Installer{
		Root:      root,
		Source:    src,
		Manifest:  m,
		Force:     force,
		SkipHooks: skipHooks,
		Log:       logf,
		// Hook output (go get, go mod tidy, ...) is secondary: dim it.
		Output: ui.LineWriter(os.Stdout),
	}, nil
}

// teamValues are the template-decided values the project directory depends on.
type teamValues struct {
	CommonVersion string
	GoVersion     string
	// DevkitVersion is the devkit the team's Makefiles run (DEVKIT_VERSION).
	DevkitVersion string
}

func teamValuesOf(comp *registry.Component) teamValues {
	var t teamValues
	if v := comp.VarByName("CommonVersion"); v != nil {
		t.CommonVersion = v.Default
	}
	if v := comp.VarByName("GoVersion"); v != nil {
		t.GoVersion = v.Default
	}
	if v := comp.VarByName("DevkitVersion"); v != nil {
		t.DevkitVersion = v.Default
	}
	return t
}

// refreshSkills brings the project's copies of the AI skills (the ones
// devkit ai put in .agents/skills and .claude/skills) up to date: the
// project's own from idl/skills and the built-in ones from this binary.
// Because the built-in ones come from the binary, a devkit older than the
// team's would write older steps back over the copies; then the copies are
// left alone and the person is told to self-update. teamDevkit may be empty
// (the registry could not be read): the copies are refreshed without the check.
func refreshSkills(project, teamDevkit string, log func(string, ...any)) {
	if project == "" {
		return
	}
	if devkitBehind(buildinfo.Version, teamDevkit) {
		log("warning: this devkit is %s, the team's is %s: run `devkit self-update`, then this command again. The built-in AI skills come from the devkit binary, so %s were left as they are", buildinfo.Version, teamDevkit, strings.Join(workspace.AISkillTargets, " and "))
		return
	}
	w, r, err := workspace.RefreshAISkills(project)
	switch {
	case err != nil:
		log("warning: skills: %v", err)
	case len(w)+len(r) > 0:
		log("AI skills refreshed in %s (%d written, %d removed)", strings.Join(workspace.AISkillTargets, " and "), len(w), len(r))
	}
}

// devkitBehind reports whether the running devkit is older than the team's.
// A build without a release version (go build, "dev") is never behind.
func devkitBehind(have, team string) bool {
	have = strings.TrimPrefix(strings.TrimSpace(have), "v")
	if team == "" || have == "" || have[0] < '0' || have[0] > '9' {
		return false
	}
	return registry.CompareVersions(have, team) < 0
}

// syncProject keeps the two things in the project directory that make the
// common library part of "our code": kit-common/ checked out at the team's
// version, and a go.work that points the Go tools and the IDE at it. Problems
// here are reported, never fatal: the services build without either.
func syncProject(ctx context.Context, cfg *config.Config, project string, team teamValues, skipCommon bool, log func(string, ...any)) *workspace.CommonState {
	var state *workspace.CommonState
	// AI tools read a pointer file in the project directory; devkit writes
	// them on request (devkit ai <tool>), not by itself, so the directory
	// holds only the tools in use.
	if len(workspace.PresentAIPointers(project)) == 0 {
		log("tip: `devkit ai <tool>` writes the file your AI tool reads on start, pointing it at %s (devkit ai lists the tools)", workspace.AIRulesSource)
	}
	// The checkout used to be common/, a name the project needs for itself.
	if moved, err := workspace.MigrateCommonDir(ctx, project, commonURL(cfg, project)); err != nil {
		log("warning: %v", err)
	} else if moved {
		log("common/ was the checkout of the shared library: renamed to %s/, with everything in it. common/ is now yours", workspace.CommonDir)
	}
	if !skipCommon && team.CommonVersion != "" {
		st, err := workspace.SyncCommon(ctx, filepath.Join(project, workspace.CommonDir), commonURL(cfg, project), team.CommonVersion, cfg.GitHubToken, cfg.GitHubHost, log)
		if err != nil {
			log("warning: %v", err)
		} else {
			state = &st
			if st.Dirty {
				log("warning: %s/ has local changes, so it was left at %s. Builds on this machine use those changes; CI and everyone else use %s", workspace.CommonDir, st.Version, st.Want)
			} else if st.Unpushed {
				log("warning: %s/ has local commits at %s not on any tag or remote branch, so it was left alone to avoid losing them; CI and everyone else use %s", workspace.CommonDir, st.Version, st.Want)
			}
		}
	}
	if team.GoVersion != "" {
		services, _ := project2Services(project)
		goLine := team.GoVersion
		if strings.Count(goLine, ".") == 1 {
			goLine += ".0"
		}
		changed, err := workspace.SyncGoWork(project, goLine, services)
		switch {
		case err != nil:
			log("warning: %v", err)
		case changed:
			log("go.work updated: \"go to definition\" on the common library opens %s/", workspace.CommonDir)
		}
	}
	if ws, _ := workspace.LoadConfig(project); ws != nil && ws.GoPrivate && ws.ModulePrefix != "" {
		pattern := workspace.OrgPattern(ws.ModulePrefix)
		if changed, err := workspace.EnsureGoPrivate(ctx, pattern); err != nil {
			log("warning: %v", err)
		} else if changed {
			log("GOPRIVATE now includes %s", pattern)
		}
	}
	return state
}

// commonURL is the address of the shared library's repository for a project.
func commonURL(cfg *config.Config, project string) string {
	repo := workspace.DefaultCommonRepo
	if ws, _ := workspace.LoadConfig(project); ws != nil {
		repo = firstNonEmpty(ws.CommonRepo, cfg.CommonRepo, workspace.DefaultCommonRepo)
	}
	return workspace.RepoURL(cfg.GitHubHost, repo)
}

// project2Services lists the services of a project directory.
func project2Services(dir string) ([]string, error) { return project.Services(dir) }

func parseSet(kvs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --set %q, expected key=value", kv)
		}
		out[k] = v
	}
	return out, nil
}

func logf(format string, args ...any) {
	fmt.Println(ui.Stdout.Line(fmt.Sprintf(format, args...)))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func expandPath(p string) (string, error) {
	if strings.HasPrefix(p, "~/") || p == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return filepath.Abs(p)
}
