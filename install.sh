#!/bin/sh
# devkit installer.
#
#   curl -fsSL https://raw.githubusercontent.com/devkit-infra/devkit/main/install.sh | sh
#
# Environment variables:
#   GITHUB_TOKEN     required only if the repository is private
#   GITHUB_REPO      default devkit-infra/devkit
#   DEVKIT_VERSION   default: latest release tag (e.g. v0.3.0)
#   INSTALL_DIR      default /usr/local/bin (falls back to ~/.local/bin if not writable)
#   REGISTRY_REPO    default devkit-infra/devkit-registry (written to the initial config)
set -eu

GITHUB_REPO="${GITHUB_REPO:-devkit-infra/devkit}"
REGISTRY_REPO="${REGISTRY_REPO:-devkit-infra/devkit-registry}"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"
API="https://api.github.com/repos/$GITHUB_REPO"

auth() {
  if [ -n "${GITHUB_TOKEN:-}" ]; then printf 'Authorization: Bearer %s' "$GITHUB_TOKEN"; else printf 'X-Devkit: 1'; fi
}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "unsupported architecture: $arch" >&2; exit 1 ;;
esac
case "$os" in
  linux|darwin) ;;
  *) echo "unsupported OS: $os" >&2; exit 1 ;;
esac

archive="devkit_${os}_${arch}.tar.gz"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

verify_sha256() {
  line=$(grep " $archive\$" "$tmp/checksums.txt" || true)
  if [ -z "$line" ]; then
    echo "checksums.txt has no entry for $archive" >&2
    exit 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$tmp" && printf '%s\n' "$line" | sha256sum -c - >/dev/null) \
      || { echo "checksum verification failed" >&2; exit 1; }
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$tmp" && printf '%s\n' "$line" | shasum -a 256 -c - >/dev/null) \
      || { echo "checksum verification failed" >&2; exit 1; }
  else
    echo "neither sha256sum nor shasum is installed; cannot verify checksum" >&2
    exit 1
  fi
}

download_public() {
  if [ -z "${DEVKIT_VERSION:-}" ]; then
    tag=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$GITHUB_REPO/releases/latest" 2>/dev/null | sed 's#.*/tag/##' || true)
    case "$tag" in
      v*) ;;
      *) return 1 ;;
    esac
  else
    tag=$DEVKIT_VERSION
  fi
  base="https://github.com/$GITHUB_REPO/releases/download/$tag"
  echo "[1/3] downloading devkit $tag ($os/$arch)"
  curl -fL# -o "$tmp/$archive" "$base/$archive" && curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt"
}

token_needed=0
if ! download_public; then
  if [ -z "${GITHUB_TOKEN:-}" ]; then
    echo "could not download the release of $GITHUB_REPO anonymously (private repository? set GITHUB_TOKEN)" >&2
    exit 1
  fi
  token_needed=1
  rm -f "$tmp/$archive" "$tmp/checksums.txt"
  # Private repository: assets must be fetched through the API by asset id.
  if [ -z "${DEVKIT_VERSION:-}" ]; then
    release_url="$API/releases/latest"
  else
    release_url="$API/releases/tags/$DEVKIT_VERSION"
  fi
  release=$(curl -fsSL -H "$(auth)" -H "Accept: application/vnd.github+json" "$release_url") \
    || { echo "could not fetch release info from $release_url (check GITHUB_TOKEN)" >&2; exit 1; }
  tag=$(printf '%s\n' "$release" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n1)
  asset_url() {
    printf '%s\n' "$release" | awk -v want="$1" '
      /"url": *"[^"]*\/releases\/assets\/[0-9]+"/ { match($0, /https:[^"]*/); u = substr($0, RSTART, RLENGTH) }
      index($0, "\"name\": \"" want "\"") { print u; exit }'
  }
  archive_url=$(asset_url "$archive")
  sums_url=$(asset_url "checksums.txt")
  [ -n "$archive_url" ] || { echo "release $tag has no asset $archive" >&2; exit 1; }
  [ -n "$sums_url" ] || { echo "release $tag has no checksums.txt" >&2; exit 1; }
  echo "[1/3] downloading devkit $tag ($os/$arch)"
  curl -fL# -H "$(auth)" -H "Accept: application/octet-stream" -o "$tmp/$archive" "$archive_url"
  curl -fsSL -H "$(auth)" -H "Accept: application/octet-stream" -o "$tmp/checksums.txt" "$sums_url"
fi

echo "[2/3] verifying checksum"
verify_sha256
echo "[3/3] installing"

tar -xzf "$tmp/$archive" -C "$tmp"

if [ ! -w "$INSTALL_DIR" ]; then
  INSTALL_DIR="$HOME/.local/bin"
  mkdir -p "$INSTALL_DIR"
fi
install -m 0755 "$tmp/devkit" "$INSTALL_DIR/devkit"

echo "installed to $INSTALL_DIR/devkit"

# Make devkit reachable from new shells when INSTALL_DIR is not on PATH
# (/usr/local/bin usually is; the ~/.local/bin fallback usually is not).
# One file carries the PATH changes, rustup-style: ~/.devkit/env, which devkit
# itself also fills with the tools it installs (Go, kitex, thriftgo). The shell
# profile sources it; the line is added once and only for shells we know.
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    env_file="$HOME/.devkit/env"
    mkdir -p "$HOME/.devkit"
    case "$INSTALL_DIR" in
      "$HOME"/*) dir='$HOME'"${INSTALL_DIR#"$HOME"}" ;;
      *) dir=$INSTALL_DIR ;;
    esac
    if ! grep -qsF -- "\"$dir:\$PATH\"" "$env_file"; then
      [ -s "$env_file" ] || echo "# devkit: tools installed for you; your shell profile sources this file." > "$env_file"
      echo "case \":\$PATH:\" in *\":$dir:\"*) ;; *) export PATH=\"$dir:\$PATH\" ;; esac" >> "$env_file"
    fi
    profile=
    case "$(basename "${SHELL:-}")" in
      zsh) profile="${ZDOTDIR:-$HOME}/.zshrc" ;;
      bash) if [ "$os" = darwin ]; then profile="$HOME/.bash_profile"; else profile="$HOME/.bashrc"; fi ;;
    esac
    if [ -n "$profile" ]; then
      if ! grep -qsF '.devkit/env' "$profile"; then
        printf '\n. "$HOME/.devkit/env"  # devkit: tools on PATH\n' >> "$profile"
        echo "added $INSTALL_DIR to PATH: $profile sources $env_file"
      fi
      echo "restart your shell, or run now:  . \"\$HOME/.devkit/env\""
    else
      echo "note: add $INSTALL_DIR to your PATH, e.g. source $env_file from your shell profile"
    fi
    ;;
esac

# Seed the config if none exists yet. Save GITHUB_TOKEN only when the
# repository required authentication, so an ambient shell token does not break
# public repositories once it expires.
cfg="$HOME/.devkit/config.yaml"
if [ ! -f "$cfg" ]; then
  mkdir -p "$HOME/.devkit"
  {
    [ "$token_needed" = 1 ] && [ -n "${GITHUB_TOKEN:-}" ] && echo "github_token: $GITHUB_TOKEN"
    echo "registry_repo: $REGISTRY_REPO"
    echo "devkit_repo: $GITHUB_REPO"
  } > "$cfg"
  chmod 600 "$cfg"
  echo "wrote default config to $cfg"
fi

"$INSTALL_DIR/devkit" version
echo
echo "next: cd into your project directory and run:  devkit ngs <service>   (an RPC service; devkit nas <service> for an HTTP API)"
echo "      (nothing has to be configured; missing Go and the code generators are installed automatically)"
