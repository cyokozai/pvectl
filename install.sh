#!/bin/sh
# Installs a released pvectl binary (linux/darwin on amd64/arm64). No sudo, no
# changes to your shell configuration.
#
#   curl -fsSL https://github.com/cyokozai/pvectl/releases/latest/download/install.sh | sh
#   curl -fsSL https://github.com/cyokozai/pvectl/releases/latest/download/install.sh | sh -s -- --help

# One brace group around everything: sh must read the closing brace before it
# runs any of this, so a truncated download does nothing.
{
set -eu

releases=https://github.com/cyokozai/pvectl/releases
tmp=''
new=''

usage() {
	cat <<'USAGE'
Usage: install.sh [--version vX.Y.Z] [--dir DIR] [--uninstall]

  --version vX.Y.Z  release to install (default: the latest stable release)
  --dir DIR         where to put pvectl (default: ~/.local/bin)
  --uninstall       remove pvectl and pvectl.bak from DIR; ~/.pvectl is kept
  -h, --help        show this help

PVECTL_VERSION and PVECTL_INSTALL_DIR set the same values as --version and --dir.
USAGE
}

note() { printf '%s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	[ -z "$tmp" ] || rm -rf "$tmp"
	[ -z "$new" ] || rm -f "$new"
}

download() {
	curl --proto '=https' --tlsv1.2 -fsSL -o "$2" "$1" || die "download failed: $1"
}

is_version() {
	case "$1" in
	*[!A-Za-z0-9.-]*) return 1 ;;
	v[0-9]*) return 0 ;;
	*) return 1 ;;
	esac
}

# A symlink or a directory was not put there by this script or `make install`.
refuse_foreign() {
	[ ! -L "$1" ] || die "$1 is a symlink (installed by a package manager?); not touching it"
	[ ! -d "$1" ] || die "$1 is a directory; not touching it"
}

uninstall() {
	refuse_foreign "$1/pvectl"
	if [ -e "$1/pvectl" ]; then
		rm -f "$1/pvectl" "$1/pvectl.bak"
		note "removed $1/pvectl (~/.pvectl was kept)"
	else
		note "pvectl is not installed in $1"
	fi
}

main() {
	version=${PVECTL_VERSION:-}
	dir=${PVECTL_INSTALL_DIR:-}
	action=install
	while [ $# -gt 0 ]; do
		case "$1" in
		--version)
			[ -n "${2:-}" ] || die "--version needs a value"
			version=$2
			shift 2
			;;
		--dir)
			[ -n "${2:-}" ] || die "--dir needs a value"
			dir=$2
			shift 2
			;;
		--uninstall)
			action=uninstall
			shift
			;;
		-h | --help)
			usage
			return 0
			;;
		*) die "unknown argument (see --help)" ;;
		esac
	done
	if [ -z "$dir" ]; then
		[ -n "${HOME:-}" ] || die "HOME is not set; choose a directory with --dir"
		dir=$HOME/.local/bin
	fi
	if [ "$action" = uninstall ]; then
		uninstall "$dir"
		return 0
	fi
	[ -z "$version" ] || is_version "$version" ||
		die "invalid version: $version (expected vX.Y.Z)"

	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "unsupported OS: $(uname -s)" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported CPU: $(uname -m)" ;;
	esac
	# A shell under Rosetta reports x86_64 on Apple silicon.
	if [ "$os" = darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
		arch=arm64
	fi

	if command -v sha256sum >/dev/null 2>&1; then
		sha256=sha256sum
	elif command -v shasum >/dev/null 2>&1; then
		sha256='shasum -a 256'
	else
		die "sha256sum or shasum is required"
	fi

	trap cleanup EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	tmp=$(mktemp -d "${TMPDIR:-/tmp}/pvectl.XXXXXX") || die "cannot create a temporary directory"

	suffix=_${os}_${arch}.tar.gz
	if [ -n "$version" ]; then
		download "$releases/download/$version/SHA256SUMS" "$tmp/SHA256SUMS"
	else
		# The archive names in the latest SHA256SUMS carry the version, which
		# avoids the rate-limited GitHub API.
		download "$releases/latest/download/SHA256SUMS" "$tmp/SHA256SUMS"
		version=$(awk -v suffix="$suffix" '
			index($2, "pvectl_") == 1 && (end = index($2, suffix)) {
				print substr($2, 8, end - 8)
				exit
			}' "$tmp/SHA256SUMS")
		is_version "$version" || die "the latest release has no archive for $os/$arch"
	fi
	name=pvectl_$version${suffix%.tar.gz}
	want=$(awk -v file="$name.tar.gz" '$2 == file { print $1 }' "$tmp/SHA256SUMS")
	[ -n "$want" ] || die "release $version has no archive for $os/$arch"

	download "$releases/download/$version/$name.tar.gz" "$tmp/$name.tar.gz"
	got=$($sha256 <"$tmp/$name.tar.gz")
	[ "${got%% *}" = "$want" ] || die "checksum mismatch: $name.tar.gz; nothing was installed"
	tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/pvectl"

	mkdir -p -- "$dir" || die "cannot create $dir"
	dir=$(CDPATH='' cd -- "$dir" && pwd)
	refuse_foreign "$dir/pvectl"
	# Written next to the target so that the final mv is an atomic rename.
	new=$(mktemp "$dir/.pvectl.XXXXXX") || die "cannot write to $dir; choose another directory with --dir"
	cp "$tmp/$name/pvectl" "$new"
	chmod 0755 "$new"
	mv -f "$new" "$dir/pvectl"
	note "installed pvectl $version to $dir/pvectl"

	# Compare resolved directories: PATH may spell one with // or a trailing /.
	found=$(command -v pvectl || true)
	if [ -z "$found" ]; then
		warn "$dir is not in PATH; add it in your shell configuration"
	elif [ "$(CDPATH='' cd -- "$(dirname -- "$found")" && pwd)" != "$dir" ]; then
		warn "running pvectl starts $found, not $dir/pvectl; check the order of PATH"
	fi
}

main "$@"
}
