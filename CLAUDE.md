# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`devkit` is a Go CLI (cobra). Its first job is one user flow: `curl install.sh | sh`,
`cd` into the project directory, `devkit ngs <service>` (or `devkit nas <service>` for an
HTTP API service) produces a complete runnable service with all tools installed. It needs zero
configuration; `devkit.yaml` in the project directory is optional. `devkit update` later upgrades the scaffolding. Templates
live in a separate git repo, `devkit-registry` (sibling checkout at
`../devkit-registry`), fetched from GitHub; shared runtime code is the Go
module `github.com/devkit-infra/devkit-common` (GitHub repo `devkit-infra/devkit-common`,
sibling checkout at `../devkit-common` (renamed from `../common` on 2026-10-08, so the local directory name now matches the
repo name).

Around that flow the CLI grew, one command at a time and each on request, into what a developer
of a project uses every day. Do not add commands without being asked; the earlier package-manager
commands (`init/add/list/remove`, `workspace`) were removed on 2026-09-19 at the user's request.

| Command | Code | What to know |
|---------|------|--------------|
| `ngs`, `nas` | `cmd/ngs.go`, `cmd/nas.go` | one `runNew` with another template; see "ngs" below |
| `update`, `self-update`, `doctor`, `version` | `cmd/`, `internal/installer`, `selfupdate`, `deps` | see Architecture |
| `auth <gitlab-url>` | `cmd/auth.go`, `internal/hosts` | a GitLab token, asked for at the terminal, kept in `~/.devkit/hosts.yaml` (mode 600) and written to `~/.netrc` (git and go read it) with GOPRIVATE for the host |
| `pull <project>` | `cmd/pull.go`, `internal/gitlab` | every repository of the project's GitLab group, cloned flat into `./<project>/`; then the directory is set up like after `ngs` (`devkit.yaml` from the `project:` block of the IDL repository's devkit.yaml, `go.work`, `kit-common/`, hook, lock, `make tools` once per template) |
| `lint` | `cmd/lint.go`, `internal/lint` | the team's rules; `make lint`, the pre-push hook and CI run it. Project rules come from `<idl>/devkit.yaml` (`workspace.ProjectRules`). See "The list of lint rules" |
| `hooks` | `cmd/hooks.go`, `internal/hooks` | the pre-push hook (`make lint && make test`), a script with a marker line; a hook written by hand is left alone. `ngs` and `update` install it |
| `lock` | `cmd/lock.go`, `internal/lock` | framework files and generated code read-only (files only, never directories); a reminder, not a wall. `make gen` unlocks and locks again |
| `ai` | `cmd/ai.go`, `internal/workspace/airules.go`, `aiskills.go`, `internal/skills` | see "AI pointer files"; the built-in skills are compiled into the binary; refuses overwriting user-authored files, symlinks, or personal skills without `--force` |
| `report` | `cmd/report.go`, `internal/report` | the facts of a piece of work from git and the build (only the selected author's commits plus uncommitted edits, isolated from user git diff config, bounded check timeout), as Markdown or `--json` |
| `takeover`, `tunnel` | `cmd/takeover.go`, `cmd/tunnel.go`, `internal/takeover` | one ssh connection to the dev environment's node (account `takeover`, whose forced command is the hidden `takeover env`), forwards for every cluster address (services +1000, middleware +10000) recorded in `~/.devkit/forwards/<pid>.json`, the versioned marker `<service>/.devkit/takeover.json` (`version: 1`) the service reads at start, the local instance registered in the Nacos group `DEV_TAKEOVER`. The routing itself is kit-common's `devroute`. Everything of the feature carries the word `[takeover]` in its comment |
| `registry keygen/passwd/sign/verify` | `cmd/registry*.go`, `internal/registry/key.go` | see "Registry signing" |

`config` and `completion` are hidden. The framework is GitHub-based (releases, the registry, the
common library); the original self-hosted-git design was dropped on 2026-09-19. A project's own
repositories may be on any git server: `idl_repo` takes any git URL, and `auth` / `pull` speak
GitLab.

The GitHub owner `devkit-infra` is baked into go.mod, Makefile, goreleaser,
install.sh, buildinfo and every import. It is the real owner, not a
placeholder. `scripts/set-org.sh <owner>` exists only for someone forking the
project; never change the owner piecemeal.

The current version is what `git tag --sort=-creatordate | head -1` says (`v0.38.0` on
2026-12-24). The first releases, `v0.1.0` and `v0.1.1`, date from 2026-09-19: `v0.1.0` shipped
with the git-identity bug below, `v0.1.1` is the first good one.

## Commands

```sh
make build                 # -> bin/devkit, version info injected via ldflags
make test                  # go test ./...
make lint                  # go vet ./...
go test ./internal/installer/ -run TestUpdate   # single package / test
gofmt -l .                 # CI-equivalent formatting check (no golangci-lint yet)
make build && DEVKIT=$PWD/bin/devkit ../devkit-registry/scripts/e2e.sh   # the real ngs / nas with this build; CI's e2e job
```

The unit tests run against fake registries and fake GitHub. The end-to-end run is the only
place where `devkit ngs` and `devkit nas` really run: a temporary HOME without any generator,
the released templates, two services taken through generation, build, lint, tests and their
pipeline (about three minutes with warm Go caches; the script's header says what it checks).

End-to-end against the local registry without touching your real
`~/.devkit` or GitHub:

```sh
export HOME=$(mktemp -d)                           # isolates config + cache
export DEVKIT_REGISTRY_DIR=$PWD/../devkit-registry # local source, ignores tags
mkdir /tmp/proj && cd /tmp/proj
devkit ngs order            # first run writes devkit.yaml and stops; fill it in, rerun
cd order && devkit update --check
```

Release is CI-only: pushing a `vX.Y.Z` tag runs goreleaser via
`.github/workflows/release.yml`, which creates a GitHub Release. The asset
names in `.goreleaser.yaml` (`devkit_<os>_<arch>.tar.gz` + `checksums.txt`)
are a contract shared by three places:
- `install.sh` without a token uses no API at all: it resolves the tag from
  the `releases/latest` redirect and downloads `releases/download/<tag>/<asset>`
  (the anonymous API allows only 60 requests/hour per IP). With `GITHUB_TOKEN`
  (private repos) it reads the release JSON and finds asset ids with awk.
- `self-update` always uses the releases API (asset `url` with
  `Accept: application/octet-stream`).

Release rules learned the hard way:
- The release workflow runs `ci.yml` on the tagged commit first (its `ci` job
  calls it) and builds the release only when that passes: tests, vet, the
  vulnerability check and the end-to-end run. Until 2026-12-24 it ran nothing,
  "wait for ci to be green before pushing a tag" was a rule to remember, and
  `v0.1.0` was tagged on a red commit. A tag whose commit fails now produces no
  release; still wait for `ci` on main before tagging, a tag is never moved.
- Never move or re-push a release tag. Fix forward with the next patch version.
- A release that changes `internal/skills/builtin` needs the templates'
  `DevkitVersion` raised to it in devkit-registry (devkit update/pull compare
  with it to tell older binaries to self-update). The release workflow's
  `team-version` job and the registry's check.py (CI, daily) fail until it is.
- Test `install.sh` against the live release after publishing (scratch
  `HOME` and `INSTALL_DIR`); fake-server tests did not catch the real API's
  JSON shape. The `releases/latest` redirect can lag a few seconds behind a
  new release. `../devkit-registry/scripts/e2e.sh` without `DEVKIT` does exactly
  that and goes on to create and build two services with the binary it
  installed; the registry's CI runs it every day.

## Architecture

Data flows in one direction: `cmd/` → `internal/installer` → (`registry`,
`render`, `manifest`, `project`). Commands do flag parsing only; `update`
builds one `installer.Installer` per service through
`cmd/common.go:newInstallerAt`, `ngs` builds its own for the fresh directory.

`update` derives its scope from where it runs (`cmd/update.go:updateScope`):
inside a service (`project.FindRoot`) it handles that one; otherwise it takes
the project directory (`workspace.Find`, else cwd) and every subdirectory
with a manifest (`project.Services`), so `idl/` and `kit-common/` are never
candidates. In that mode a failing service is reported and skipped, a summary
lists files left alone (`Installer.LastSkipped`), and `--force` goes through
`confirmForce`: list the modified managed files, ask, refuse without a
terminal unless `--yes`. `Installer.Remove` has no command any
more but stays as the empty-plan case of the same engine.

**registry.Source** (`internal/registry/source.go`) is the abstraction over
"where components come from". Two implementations:
- `GitHub`: reads `registry.json` from `main` via raw.githubusercontent.com,
  and fetches a component version as the repository tarball at git tag
  `<name>/v<version>` (GitHub has no subpath archives, so `extractComponent`
  keeps only `components/<name>/`). Cached forever under
  `~/.devkit/cache/<name>/<version>` because tags are immutable. A download
  is extracted into its own temp directory in the cache and renamed into
  place, so an entry is complete once it exists. Several processes fetching
  the same version at once (one `devkit update` per service) all download it
  and the first rename wins; a loser uses the entry when its component.json
  names the same component and version, otherwise it returns the rename error
  and leaves the entry alone (before 2026-11-06 every loser failed with
  `rename ...: file exists`).
- `Local`: reads a checkout directly (`registry_dir` / `DEVKIT_REGISTRY_DIR`).
  Ignores tags and versions; used by component authors and by tests.

`registry.Open(cfg)` picks Local whenever `registry_dir` is set, otherwise
requires `registry_repo`. There is no real GitHub in tests; `internal/github`
is a thin HTTP client (`NewWithBase` lets tests point it at httptest) and the
tarball layout is reproduced in `registry/github_test.go`.

**render** turns `<component>/files/**` into a `Plan` (list of rel path +
content) before anything touches disk. Two rules: path segments may contain
`{{.Var}}`, and files ending in `.tmpl` are executed as `text/template` with
`missingkey=error` (a typo'd variable fails the whole install). Helper funcs
`title/pascal/camel/snake/kebab/upper/lower` are defined in `render.go`; hooks
in `component.json` are also rendered as templates.

**manifest** (`<project>/.devkit/manifest.json`) records per component the
version, the vars given at install time (reused by `update`), its deps, and a
`sha256` per written file. The hash is always of the *template output*, not of
what is on disk. That is what lets `update` / `update --check` classify a file as
Unchanged / Modified / Missing, and why a file skipped during update keeps
showing as modified until the user merges it. `pendingHook` notes hooks that
did not finish: it is saved together with the new version and cleared when they
succeed, and an update whose version is current runs them again as long as it is
there (until then a failed `go get` left `go.mod` behind for good, and every
later update answered "up to date").

**installer/apply.go:applyPlan** is the heart of the tool and the only place
that writes into a project. It reconciles a new Plan against the previous
`manifest.Installed` entry for the same component:

| on disk                                  | without --force            | with --force            |
|------------------------------------------|----------------------------|-------------------------|
| unchanged / missing, still produced      | overwrite / restore        | same                    |
| user-modified, still produced            | skip, write `<file>.new`   | rename to `.bak`, write |
| exists, not tracked by this component    | error before any write     | `.bak` + write          |
| tracked, no longer produced, unchanged   | delete, prune empty dirs   | same                    |
| tracked, no longer produced, modified    | keep, report               | `.bak`                  |

`Install` (fresh, or `--force` reinstall), `Update` and `Remove` (empty plan)
all go through this one function; keep it that way rather than adding
file-writing code elsewhere. Conflicts are detected in a pre-pass so a refused
install leaves the project untouched. Required-variable validation runs before
dependencies are installed for the same reason.

**selfupdate** replaces the running binary: latest release → find the
platform asset and `checksums.txt` in the release JSON → download via the
asset API URL → verify sha256 → extract → atomic `os.Rename` over the
executable. `Updater.Target`
exists so tests can point it at a temp file instead of the test binary.

**nas** (`cmd/nas.go`) is ngs with another template: both call `runNew` with a `serviceKind`
(command name, component `kitex-service` / `hertz-service`, whether `hz` is needed). Everything
below about ngs holds for nas; do not let the two drift apart by copying code.

**ngs** (`cmd/ngs.go`) is an orchestrator over the same pieces: it prepares
the workspace (`internal/workspace`: git clone/pull of the `idl` and `common`
repos; `GOPRIVATE` only when the workspace sets `go_private`), installs the `kitex-service` component into a fresh
directory with `--set Service/Module` (user vars override built-ins for this
reason), renders the component's `idl/` tree into `<workspace>/idl/` via
`render.BuildFrom`, then runs the deferred `post_install` hooks
(`Installer.RunHooks`) so codegen sees the IDL, and finally `git init`s.
`workspace.InitRepo` falls back to a neutral committer identity when git has
no `user.name`/`user.email` (new laptops, CI runners); without that the
scaffold commit silently fails.
When the hooks fail (step 6: no network for `go install`, a generator that
errors), `runNew` removes the service directory again, which this run created
and which has neither generated code nor a commit, and says so: left behind, it
made the next attempt answer "already exists". The IDL files and the entry in
`idl/ports.yaml` stay, and the next run reuses them. `--skip-hooks` is the way
to keep the directory for a look.

**Project directory.** `<project>/devkit.yaml` (`workspace.Config`) carries
the per-project settings (module_prefix, idl_repo, component, go_private,
vars) and is edited by hand; there is no command for it. ngs
resolves the directory as `--workspace` > nearest `devkit.yaml` above cwd >
global `workspace_dir` > cwd, and refuses to run from inside a service. The IDL
repository's rules file is a `devkit.yaml` too: `workspace.Find` is the only
place that says which directory is the project (it goes on past an IDL
repository to the project around it, `workspace.FindIDL` names the repository),
so every command means the same directory, also when it is started in `idl/`;
there `lint` used to crash and `ngs` would have created the service. Every
setting has a default: `module_prefix` -> `workspace.DefaultModulePrefix`
(the sanitised directory name, not the bare service name, so a service called
`log` does not shadow the standard library), `idl_repo` -> a local `idl/`
repository made by `workspace.EnsureLocalRepo` (nothing cloned, no pull
warnings while it has no remote). The common library is fixed
(`workspace.DefaultCommonRepo`); a `common_repo` key is still parsed for
forks of the framework but is intentionally absent from the template and the
docs, because it only picks what is cloned into `kit-common/` for reading while
the real dependency is `CommonModule` in the template's go.mod.
After a successful run ngs writes a commented `devkit.yaml`
(`workspace.WriteTemplate`) if none exists, for discoverability and so that
`workspace.Find` works from subdirectories. Precedence of values: flags >
devkit.yaml > global config / env > defaults.

Projects may live on another git server (the owner's services and IDL are on
a company GitLab while devkit itself is on GitHub): `idl_repo` accepts any
full git URL and `module_prefix` any host. `workspace.TokenAllowedFor` makes
sure the GitHub token is only ever sent over https to the configured GitHub
host. `workspace.ValidateServiceName` rejects names measured to break the
build (Go keywords and builtins, `main`, `init`, `internal`, `vendor`,
`handler`, and the project directories `idl`/`kit-common`, plus `common`, which is left to the project).

CI follows the hosting platform: `workspace.DetectCI` looks at the host of the
module path, then of `idl_repo`, and ngs passes `CI` = `github` / `gitlab` /
`both` (unknown host or nothing configured) to the template, plus `IdlRepo` as
the project *path* from `workspace.ParseRepo` (handles `owner/repo`, https,
scp-style and ssh:// URLs, nested GitLab groups). The template wraps each CI
file in an `{{if}}`; `render` drops templates that render empty, so only the
wanted files are written, and `devkit update --force --set CI=gitlab` later
removes the other one through the normal "no longer produced" rule. The
GitLab pipeline runs for real in the projects (sportsbook's shared pipeline
includes the generated `.gitlab-ci.yml` for its build and test stages and
adds package and deploy). One machine, several
projects, one global config: that is the reason this layer exists.

**deps + ui.** `internal/deps.Ensure` is what makes "curl install, then ngs"
work on a blank machine: it checks git (never installed, only hinted), Go
(downloaded from go.dev into `~/.devkit/go` only when absent or < 1.21; newer
toolchains required by go.mod are auto-fetched by Go itself), and
kitex/thriftgo, plus hz for `nas` (`go install` at the versions the component's
vars pin). That list is not everything a template's `make gen` needs: the
thriftgo plugins (`thrift-gen-validator` for an RPC service,
`thrift-gen-http-swagger` for a gateway) are installed by the template's own
`make tools`, which its `post_install` hook runs first (kitex-service 0.78.22 /
hertz-service 0.70.23). Until then the two lists had drifted apart unnoticed:
on a machine that never ran `make tools`, `ngs` failed in its sixth step and
`nas` said "created" over a service that was never generated; every existing
machine had the plugins, so only `../devkit-registry/scripts/e2e.sh`, which
starts without any generator, showed it (2026-12-24). The fix went into the
templates and not into a longer list here: what a template needs is the
template's to say, as its versions already are. It
prepends the tool dirs to the current process PATH so later hooks find them,
writes `~/.devkit/env` (rustup-style, one guarded `export PATH` line per directory,
including devkit's own directory when it is under `$HOME`) for future shells, and
after installing something appends `. "$HOME/.devkit/env"` to the shell profile
(`profilePath`: zsh → `$ZDOTDIR/.zshrc`, bash → `~/.bash_profile` on darwin,
`~/.bashrc` elsewhere; other shells get the manual hint). `install.sh` writes the
same env line for `INSTALL_DIR` when it is not on PATH and the same profile line,
so either side may run first. Colour lives in
`internal/ui/style.go`: a `Styler` per stream (`ui.Stdout`, `ui.Stderr`, off
unless that stream is a terminal; `NO_COLOR`, `TERM=dumb`, `CI`,
`DEVKIT_PLAIN` disable, `CLICOLOR_FORCE=1` forces). `Styler.Line` colours a
progress line by its leading marker (`+ - ! ~ = $`, `warning:`), so the
installer and hooks never deal with terminals; `ui.LineWriter` does the same
for streamed subprocess output and dims the rest; `ui.Table` lays out before
styling because `text/tabwriter` counts escape bytes as width. Meaning is
fixed: green success, red failure, yellow "needs attention", bold headings,
dim secondary. To see colours from a tool shell, run the binary under a
pseudo-terminal created with Python's `pty.fork()`; `script` does not work
there. `internal/ui`
renders numbered steps: spinner + ✓/✗ + duration on a TTY, plain lines when
`CI`/`DEVKIT_PLAIN`/non-TTY; `Step.Writer()` indents subprocess output and
`Step.Progress()` draws download bars. `ngs` is written as seven `r.Step`
calls; `devkit doctor` is the standalone entry.

**Which values an update reuses, and team versions.** The manifest stores the
`vars` a service was rendered with; `Update` reuses them, except those the
*new* component declares `"track": true`, which always come from the template.
Tracked vars are the team's versions (Go, Kitex, thriftgo, common); the owner
decided that a team runs exactly one of each, so `rejectTracked` refuses them
in `--set` and in `devkit.yaml` `vars:`, in `Install` and in `Update`, and the
refusal happens before the "already up to date" early return so it is never
silently ignored. There is deliberately no pinning and no escape hatch; v0.1.8
briefly had one (an `explicit` list in the manifest) and it was removed. Do
not "simplify" to "never store defaults": untracked values such as `Port` must
stay frozen because they also live in the developer's `once` files.
Enforcement around it: `deps.Ensure` replaces a kitex/thriftgo of another
version (one binary per machine), `doctor` reads the team's versions from the
newest template (`teamVersions`), and `update --check` shows each service's
real Kitex version from its `go.mod` (`project.RequiredVersion`). Both
generators print their version on stderr.

**Telling developers what changed.** `once` files cannot receive new settings,
so components carry a `changelog` (`registry.ChangeEntry`: version, changes,
action). `Installer.Update` stores `ChangesBetween(old, new)` in `LastNotes`;
`cmd/update.go:printNotes` prints them once per run (merged across services),
with the manual actions called out. `registry.CompareVersions` is numeric per
dotted part, so 0.10.0 sorts after 0.9.0.

**kit-common/ and go.work.** The owner requires that "go to definition" on the
common library lands in the project, and that `kit-common/` is current after
`ngs` and `update`. `cmd/common.go:syncProject` does both:
`workspace.SyncCommon` clones/fetches `<project>/kit-common` and checks out the
team's `CommonVersion` *tag* (detached; never main, so the directory equals
what the services pin and local builds equal CI), and `workspace.SyncGoWork`
writes `<project>/go.work` with `./kit-common`, every service, and the project's
own `./common` when that has a `go.mod` (the owner asked for it: their shared
code must open in the project too, and go.work is ours to rewrite; it is
skipped when it declares the same module as `kit-common/`). The directory
is `workspace.CommonDir`; it was `common/` until 0.2.0, and the owner renamed it
because projects have a `common` of their own. `workspace.MigrateCommonDir`
(called by `syncProject`) renames an old `common/` only when its origin is the
shared library's repository and `kit-common/` does not exist; `update --check`
only announces it. Rules: a dirty
`kit-common/` is never touched, only reported (ngs, update, `update --check`); a
`go.work` without devkit's marker is never overwritten; both failures are
warnings, not errors; `go.work` is per machine because the project directory
is not a repository, so CI and Docker never see it. `update` runs
`syncAfterUpdate` for single-service and project scope alike.

**Write-once files.** `component.json` `once` globs (`go.mod`, `idl.mk`,
`app/*`, `conf/*.yaml`, `handler/*`, ...) are split off the plan in `installer.apply` before
`applyPlan`: created if absent, never tracked, updated or removed. Anything a
developer edits after scaffolding belongs there (rule of thumb: user data
never lives inside a managed file; the IDL list was moved out of the Makefile
into `idl.mk` for exactly this reason); otherwise `go mod tidy` alone
makes `devkit update --check` report the component as modified.

Full ngs e2e without GitHub needs three fakes: a local registry
(`DEVKIT_REGISTRY_DIR`), a bare git repo as `idl_repo` (any local path is
cloned as-is), and a file-based Go module proxy serving
`github.com/devkit-infra/devkit-common` (`GOPROXY=file://...,https://proxy.golang.org,direct
GONOSUMDB=github.com/devkit-infra GONOPROXY=none`) so the generated service's
`go mod tidy` resolves. `kitex` and `thriftgo` must be on `PATH` for
`make gen`; the generated `main.go` cannot compile without `kitex_gen/`.
A true fresh-machine run (PATH without go, empty HOME) exercises the Go
download and takes several minutes; use `DEVKIT_PLAIN=1` for readable logs.

## Conventions worth knowing

- Config precedence: `~/.devkit/config.yaml` < `DEVKIT_*` env vars. Tests set
  `HOME` to a temp dir instead of mocking config.
- Component names must match `^[a-z0-9][a-z0-9-]*$` (they become directory
  names and tag names); `registry.ValidateName` enforces this at every entry.
- Version strings are stored without a leading `v` in `registry.json` and
  `component.json`; the `v` appears only in git tags.
- The registry format and publishing steps are documented in
  `docs/registry.md`; update it when changing `component.json` fields or
  template behaviour, since component authors read it, not the Go code.
- Commit style: `feat:`/`fix:` prefixes, one commit per delivered step. The
  pre-publication history was squashed into a single initial commit on
  2026-09-19; history from there on is public and must not be rewritten.
- Docs come in pairs: `README.md` and `README.zh-CN.md` have identical
  structure; change both together.

## Ports (v0.3.0)

`internal/workspace/ports.go`: the project's port table is `idl/ports.yaml`
(in the IDL checkout, not devkit.yaml, because the project directory is not
a repository and every developer has the IDL). `AllocatePort(idlDir, name,
api)`: existing entry wins; the first API service gets 8080; everything else
takes the lowest free block of ten from 8100 (`PortBlockStart`, `PortBlockSize`,
`PortBlockEnd` 8990). `runNew` calls it after the IDL step and sets
`vars["Port"]` and `vars["CallbacksPort"]` (= Port + 1) unless `--set` gave
them; the kitex-service template (0.20.0) uses `CallbacksPort` for
`callbacks.addr`. The file is rewritten whole (sorted by port, bilingual
header), hand comments are not preserved: it is a table, not a document.

## AI pointer files (v0.4.0, reworked v0.8.0)

`internal/workspace/airules.go`: `AIPointerFiles` (key, path, content,
Needs) are the files the mainstream AI tools read on start, each pointing at
`idl/AGENTS.md` (owner's decision 2026-10-07: one guide, in the IDL
repository, because colleagues use different tools and the project directory
is not a repository). v0.4.0 wrote all 18 from `syncProject`; the owner found
the directory cluttered, so since v0.8.0 nothing is written unasked:
`devkit ai [tool...]` (cmd/ai.go) writes the chosen ones (`claude` pulls in
`agents` through Needs, since CLAUDE.md is `@AGENTS.md`), `--all`, `--clean`
(removes only files whose content is still devkit's, then empty dirs), no
args lists tools with `[devkit]`/`[yours]` marks. `syncProject` only prints a
tip when no pointer exists. Formats with frontmatter: Cursor `.mdc`
(alwaysApply), Windsurf (trigger: always_on), Kiro (inclusion: always),
Augment (type: always), Continue (alwaysApply); Aider is a config file.

## Registry signing (2026-11-03)

The IDL repository's ownership registries (idl/devkit.yaml and the Redis key
registry it names) are signed: `devkit registry keygen` (once; private key in
`~/.config/devkit/registry.key`, public key pasted into
`internal/registry/pubkey.go`), `devkit registry sign` after every edit,
`devkit registry verify` is what lint rule `registry-signed` runs. The rule
cannot be disabled from devkit.yaml. Rotating the key is a new devkit release.

Since v0.37.0 signing is for a person (`cmd/registry_sign.go`,
`internal/registry/key.go`). AI agents write most of the services and run as
the owner's account, so the 0600 key was theirs to use. `devkit registry
passwd` seals the key with a passphrase (argon2id, AES-256-GCM); that is the
protection. The terminal check in `sign` is only a fence, a program can open a
pseudo-terminal, so do not add a `--yes` and do not take the passphrase from a
flag, a file or the environment. `sign` shows the diff since the last
signature, and finds the signed text in git by the sha256 in a *valid*
`registry.sig`, not by the commit that last touched it (an edit of both files
in one commit would show nothing); the diff runs without the repository's
external diff and textconv, unprintable characters are written as escapes, and
a registry that changes while the question stands is not signed. Never run
`sign` or `passwd` with the owner's real key when testing: `--key` and `--idl`
take throwaway ones.

`sign` / `verify` run from the project directory (`<project>/idl`) or from inside
the IDL repository (`cmd/registry.go:registryIDLDir`, on `workspace.FindIDL`:
an IDL repository is the `idl/` of a project, or a directory without an `idl/`
whose devkit.yaml has a `lint:` or `project:` section). `verify` refuses a directory without
a rules file; the lint rule still passes there (nothing registered). v0.36.1
fixed both: before it, `verify` inside `idl/` looked at `idl/idl` and printed
"signed and unchanged" for a directory that does not exist.

## Lint rules local-loopback and auto-time-default (v0.37.0)

`local-loopback` (`internal/lint/localaddr.go`)
reads `conf/local.yaml` only: dev, uat and prod run in containers and have to
listen on every interface. An address that names an interface is left alone.
Registering 127.0.0.1 in Nacos is fine because a laptop only registers in a
Nacos on the laptop (kit-common `nacosx.CheckRegistration`), and `devkit
takeover` forwards to 127.0.0.1 anyway. `auto-time-default`
(`internal/lint/autotime.go`) parses the structs of the service and of the
project's `lib/` (`Options.LibDir`); with `lint.model_owners` a lib table is
reported to its owner only. It follows GORM's own rule, names included: a field
called CreatedAt or UpdatedAt is an automatic time without any tag.

## Deploy-check permission registry (2026-11-03)

Lint rule `verify-perms` (project rule, `lint.verify_perms` in idl/devkit.yaml
names the registry, e.g. `verify-perms.txt`, one `<gateway> <point>` per line)
runs on gateways that declare `// @perm`: every path literal in app/verify.go
whose IDL method carries `@perm X` needs `<gateway> X` in the registry; the
registry itself only takes concrete `.view` points that the gateway's IDL
declares. Why: the deploy-check account's role lives in the project's seed,
which most colleagues cannot read, and a check calling an ungranted point
blocked the release at PostSync (HTTP 403 / 1007) three times. The registry is
not signed (colleagues edit it); the project's IDL pipeline turns it into the
seed. `internal/lint/verifyperms.go`.

## Go patch level and known vulnerabilities (v0.38.0)

A project found its services running with a standard library four patch
releases old (go1.26.8, newest go1.26.12, a dozen known vulnerabilities) and
five dependencies of devkit-common with known vulnerabilities, 2026-12-18.
Nothing had said so: the team pins the Go *minor* (`GoVersion`), `doctor`
printed "go ok 1.26", and no check looked at vulnerabilities. Two parts, and
where each lives was the owner's decision:

- `devkit doctor` asks go.dev (`deps.CheckGoPatch`, the same
  `go.dev/dl/?mode=json` list `installGo` uses: the newest patch of each
  maintained minor) and marks the Go row `OLD` when the machine is behind the
  newest patch of its own minor, or on a minor that is no longer maintained.
  It is not counted among the problems and `--fix` leaves it alone: changing
  the Go of a machine (`go env -w GOTOOLCHAIN=...`, an installer, a package
  manager) is not devkit's to do; it prints the command. Offline it says it
  could not ask. Only `doctor` without `--fix` does this; `ngs` and `update`
  must not wait on go.dev.
- Known vulnerabilities are `make vuln` in the service templates
  (`govulncheck`) and a step in their CI files, **not** a lint rule: the owner
  chose that so that `make lint` and the pre-push hook stay fast and work
  offline, and so that a newly published advisory does not stop every push of
  everybody at once. Do not move it into `devkit lint`.
- devkit's own CI and release workflow install the newest patch of Go 1.26
  (`go-version: "1.26"`, `check-latest`), not `go-version-file: go.mod`, which
  for `go 1.26.0` installs exactly 1.26.0; CI also runs `govulncheck` on the
  CLI itself. The service templates' GitHub workflow had the same
  `go-version-file` and was changed with them.

## The list of lint rules (`devkit lint --rules`)

`internal/lint/rules.go:Rules` is the list of record: `devkit lint --rules`
prints it, and its names are what goes after `//devkit:lint-ignore` and into
`lint.disable`. A new rule gets its line there. `TestRulesListEveryFindingName`
keeps the list and the code in step by reading the package's own source
(go/ast): it takes the rule of every `Finding` literal, whether it is written
as a string literal, as a constant of the package, or comes from the
`goPatterns` table, and fails for a name that is not listed, for a listed name
that no Finding carries, and for a Finding whose rule is written in a form it
does not know (a function parameter, a second table), so that a new form
cannot pass unseen. Until 2026-12-24 the test was a regular expression that
only saw string literals between the braces of a Finding, while the newer
rules are written as constants: `conf-yaml` (v0.36.2) was checked and
documented but never listed, and nothing said so.

