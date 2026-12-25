# Component registry format

The registry is a plain git repository on GitHub (`registry_repo` in the
devkit config, `owner/repo`). devkit reads it through the GitHub API (raw
files and tarballs), so no git clone is needed on the user's machine. Public
repositories work without a token; private ones need `github_token`.

A component is a versioned tree of template files. Today there are two
whole-service templates: `kitex-service` (behind `devkit ngs`) and
`hertz-service` (behind `devkit nas`, HTTP API gateway); `devkit.yaml` can
select another RPC template with `component: <name>`.

```
registry.json                         index of latest versions (read from `main`)
components/
  kitex-service/
    component.json                    metadata
    files/                            written into the new service directory
      cmd/{{.Service}}/main.go.tmpl
      Makefile.tmpl
      ...
    idl/                              written into the project's IDL checkout
      {{.Service}}/{{.Service}}.thrift.tmpl
  hertz-service/
    component.json
    files/
    idl/
```

## registry.json

```json
{
  "schema": 1,
  "components": {
    "kitex-service": { "version": "0.1.0", "description": "..." }
  }
}
```

`version` is what `devkit ngs` installs and what `devkit update` compares
the installed version against.

## component.json

```json
{
  "name": "kitex-service",
  "version": "0.1.0",
  "description": "...",
  "deps": [],
  "vars": [
    { "name": "Service", "description": "...", "required": true },
    { "name": "Port", "description": "...", "default": "8888" }
  ],
  "hooks": {
    "post_install": ["make gen && go mod tidy"],
    "post_update":  ["go mod tidy"]
  },
  "once": ["go.mod", "conf/*.yaml", "handler/*", "README.md"],
  "changelog": [
    { "version": "0.3.0",
      "changes": ["graceful stop settings"],
      "action":  ["Optional, in conf/<env>.yaml:\nshutdown:\n  drain_timeout: 15s"] }
  ]
}
```

* `vars` are filled by `ngs` (`Service`, `Module`, `IdlRepo` as the IDL
  project's *path*, `CI` as `github`/`gitlab`/`both`, `GoPrivate`), by
  `vars:` in `devkit.yaml`, or by `--set Name=value`. The values used at
  install time are stored in the service's manifest and reused by `update`.
* A var with `"track": true` is a team-wide value decided by the template:
  it always renders as the newest template's default, at creation and on
  every `devkit update`, and devkit refuses any attempt to set it (`--set`,
  `vars:` in `devkit.yaml`). Use it for versions: Go, Kitex, thriftgo, the
  common library. Vars without `track` keep the value the service was created
  with, which is right for anything that also appears in files the developer
  owns (a `Port` that changed in the managed Dockerfile would no longer match
  their `conf/*.yaml`).
* `deps` are other components installed first (latest version).
* Hooks run with `sh -c` in the service directory and may use template variables.
  A `post_update` hook that fails is noted in the service's manifest
  (`pendingHook`) and the next `devkit update` runs it again, also when the
  version is current by then, so write it so that it can run twice.
* `changelog` has one entry per version: `changes` says what is different,
  `action` what the developer may want to do by hand (multi-line strings are
  printed as an indented block, so include the exact snippet). `devkit update`
  prints the entries between the installed and the new version. It exists
  because `once` files are never rewritten: a new config setting reaches
  existing services only through an `action`.
* `once` lists glob patterns (matched against the service-relative path) of
  files written on first install only. They are not recorded in the manifest,
  so `update` never touches them. Use it for everything the developer owns
  after scaffolding: go.mod, configs, handlers, README.

## Files and templates

Everything under `files/` is written into the service directory, keeping the
relative path. Two transformations apply:

* Path segments may contain template expressions: `cmd/{{.Service}}/main.go`.
* A file whose name ends in `.tmpl` is rendered with Go `text/template` and the
  suffix is dropped. A template that renders to nothing but whitespace
  produces **no file**: wrap a whole file in `{{- if ... -}} ... {{- end}}` to
  make it exist only for some variable values (this is how `kitex-service`
  ships either `.gitlab-ci.yml`, the GitHub workflow, or both, depending on
  the `CI` variable). Requires devkit 0.1.3 or newer; older versions write an
  empty file instead. Any other file is copied byte for byte, so `{{` in a
  Markdown file is safe. To emit a literal `${{ x }}` (GitHub Actions) from a
  `.tmpl` file write `${{"{{"}} x {{"}}"}}`.

Variables available in templates:

| Variable            | Source                                          |
|---------------------|-------------------------------------------------|
| `.Module`           | go.mod of the service, or `--set Module` (ngs)  |
| `.Project`          | base name of the service directory              |
| `.ComponentName`    | from component.json                             |
| `.ComponentVersion` | from component.json                             |
| `.<Var>`            | each entry of `vars`                            |

Referencing an undefined variable is an error, so typos fail loudly.

| Function | `"order-item"` becomes |
|----------|------------------------|
| `title` / `pascal` | `OrderItem` |
| `camel`  | `orderItem` |
| `snake`  | `order_item` |
| `kebab`  | `order-item` |
| `upper` / `lower` | `ORDER-ITEM` / `order-item` |

## The `idl/` tree

Rendered with the same rules, but written into `<project>/idl/` (the clone of
the project's IDL repository) instead of the service, and never over an
existing file. This is how `kitex-service` seeds `idl/<service>/<service>.thrift`.

## Publishing a version

Always publish through `scripts/publish.sh` in `devkit-registry` (never push
`main` or component tags by hand):

1. Edit the component's files, bump `version` in its `component.json` with a
   matching `changelog` entry, and update `registry.json` to the same version.
2. Run `python3 scripts/check.py` (and `scripts/e2e.sh` when template behaviour
   changed), commit, and push the commit to a branch
   (`git push origin HEAD:refs/heads/next`) so CI runs on it.
3. Run `./scripts/publish.sh` (`--dry-run` previews what would be pushed): it
   verifies `scripts/check.py` and the commit's GitHub checks, then atomically
   moves `main` and pushes `<component>/v<version>` for every new version.

Tags are immutable: devkit caches every fetched version under
`~/.devkit/cache/<name>/<version>` and never re-downloads it.

## How `devkit update` treats files

| File state on disk | Action |
|--------------------|--------|
| unchanged since install | overwritten with the new version |
| modified by the user | left alone; new content written to `<file>.new` (`--force` overwrites and keeps `<file>.bak`) |
| deleted by the user | restored |
| no longer produced by the component, unchanged | deleted |
| no longer produced, modified | kept, reported |

The manifest records the hash of the *template* output, so `devkit update
--check` keeps reporting a skipped file as modified until it is merged.

## Developing templates locally

Point devkit at a checkout instead of GitHub; it then reads the working tree
and ignores tags:

```sh
export DEVKIT_REGISTRY_DIR=~/src/devkit-registry
mkdir /tmp/proj && cd /tmp/proj
printf 'module_prefix: "github.com/devkit-infra"\nidl_repo: "devkit-infra/shop-idl"\n' > devkit.yaml
devkit ngs order && cd order && go build ./... && go vet ./...
```

`idl_repo` may also be a local path to a git repository.
