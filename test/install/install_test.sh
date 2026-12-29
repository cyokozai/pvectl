#!/bin/sh
# Tests for install.sh. Every run gets a throwaway HOME, TMPDIR and install
# directory, so the machine's own ~/.local/bin is never touched.
#
#   sh test/install/install_test.sh          # offline: curl, uname are fakes
#   sh test/install/install_test.sh live     # downloads real releases from GitHub
#
# TEST_SH selects the shell under test (default: sh), INSTALL_SH the script.
set -eu

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
script=${INSTALL_SH:-${here%/test/install}/install.sh}
shell=$(command -v "${TEST_SH:-sh}")
mode=${1:-offline}
real_path=$PATH
failures=0

work=$(mktemp -d "${TMPDIR:-/tmp}/pvectl-install-test.XXXXXX")
work=$(CDPATH='' cd -- "$work" && pwd) # macOS ends TMPDIR with a slash
trap 'rm -rf "$work"' EXIT

# Settings the developer may have exported. No case may see them unless it
# sets them itself: no such release exists, and end() fails a case that
# installs into this directory.
export PVECTL_VERSION=v9.9.9 PVECTL_INSTALL_DIR="$work/case/exported"

# --- harness ---------------------------------------------------------------

begin() {
	name=$1
	case_failed=0
	home=$work/case/home
	tmpdir=$work/case/tmp
	bin=$home/.local/bin
	curl_log=$work/case/curl.log
	rm -rf "$work/case"
	mkdir -p "$home" "$tmpdir"
	: >"$curl_log"
	run_path=$work/fakes:$real_path
}

# run [VAR=value ...] -- [install.sh arguments]
run() {
	vars=
	while [ "$1" != -- ]; do
		vars="$vars $1"
		shift
	done
	shift
	status=0
	# shellcheck disable=SC2086 # the VAR=value words are meant to split
	env -u PVECTL_VERSION -u PVECTL_INSTALL_DIR \
		HOME="$home" TMPDIR="$tmpdir" PATH="$run_path" \
		FIXTURES="$work/releases" CURL_LOG="$curl_log" $vars \
		"$shell" "$script" "$@" >"$work/case/out" 2>&1 || status=$?
}

fail() {
	case_failed=1
	printf '    %s\n' "$*"
}

end() {
	leftover=$(ls -A "$tmpdir")
	[ -z "$leftover" ] || fail "temporary files left behind: $leftover"
	want_absent "$PVECTL_INSTALL_DIR"
	if [ "$case_failed" = 0 ]; then
		printf 'ok   %s\n' "$name"
	else
		failures=$((failures + 1))
		printf 'FAIL %s\n' "$name"
		sed 's/^/    | /' "$work/case/out"
	fi
}

want_status() { [ "$status" = "$1" ] || fail "exit status $status, want $1"; }
want_failure() { [ "$status" != 0 ] || fail "exit status 0, want a failure"; }
want_output() { grep -qF -- "$1" "$work/case/out" || fail "output lacks: $1"; }
want_no_output() { ! grep -qF -- "$1" "$work/case/out" || fail "output has: $1"; }
want_absent() { [ ! -e "$1" ] && [ ! -L "$1" ] || fail "$1 exists"; }
want_files() {
	# shellcheck disable=SC2012 # the names are the fixed ones of these tests
	got=$(ls -A "$1" | tr '\n' ' ')
	[ "$got" = "$2" ] || fail "$1 holds '$got', want '$2'"
}
want_version() {
	got=$("$1" version 2>&1) || true
	case "$got" in
	"pvectl version $2 "*) ;;
	*) fail "$1 reports '$got', want version $2" ;;
	esac
}

finish() {
	if [ "$failures" != 0 ]; then
		printf '%s case(s) failed under %s\n' "$failures" "$shell"
		exit 1
	fi
	printf 'all cases passed under %s\n' "$shell"
	exit 0
}

mkdir "$work/fakes"

# --- live ------------------------------------------------------------------

if [ "$mode" = live ]; then
	begin "live: the latest release"
	run -- --dir "$work/case/bin"
	want_status 0
	want_files "$work/case/bin" "pvectl "
	latest=$(sed -n 's/^installed pvectl \(v[^ ]*\) .*/\1/p' "$work/case/out")
	want_version "$work/case/bin/pvectl" "$latest"
	sed 's/^/    | /' "$work/case/out"
	"$work/case/bin/pvectl" version | sed 's/^/    | /' || true
	end

	begin "live: a pinned release"
	run -- --version v0.2.2 --dir "$work/case/bin"
	want_status 0
	want_version "$work/case/bin/pvectl" v0.2.2
	end

	begin "live: a release that does not exist"
	run -- --version v0.0.0 --dir "$work/case/bin"
	want_failure
	want_absent "$work/case/bin"
	end

	finish
fi

# --- fixtures --------------------------------------------------------------

# Stands in for curl by coming first in PATH, so install.sh needs no hook for
# redirecting downloads. It refuses a call that would allow anything but https.
cat >"$work/fakes/curl" <<'EOF'
#!/bin/sh
url='' out='' proto='' tls=''
while [ $# -gt 0 ]; do
	case "$1" in
	--proto) proto=$2; shift 2 ;;
	--tlsv1.2) tls=1; shift ;;
	-o) out=$2; shift 2 ;;
	-*) shift ;;
	*) url=$1; shift ;;
	esac
done
echo "$url" >>"$CURL_LOG"
[ "$proto" = '=https' ] && [ -n "$tls" ] || { echo "curl: https is not enforced" >&2; exit 2; }
root=https://github.com/cyokozai/pvectl/releases
case "$url" in
"$root/latest/download/"*) file=$FIXTURES/v2.0.0/${url##*/} ;;
"$root/download/"*) file=$FIXTURES/${url#"$root/download/"} ;;
*) echo "curl: unexpected URL $url" >&2; exit 2 ;;
esac
case "${KILL_WITH:-}:$url" in
:* | *SHA256SUMS) ;;
*) kill -s "$KILL_WITH" "$PPID"; exit 0 ;;
esac
[ -f "$file" ] || { echo "curl: (22) 404" >&2; exit 22; }
cp "$file" "$out"
EOF

cat >"$work/fakes/uname" <<'EOF'
#!/bin/sh
case "$1" in
-s) echo "${FAKE_OS:-Linux}" ;;
-m) echo "${FAKE_CPU:-x86_64}" ;;
esac
EOF

cat >"$work/fakes/sysctl" <<'EOF'
#!/bin/sh
[ "$*" = "-n sysctl.proc_translated" ] && [ -n "${FAKE_ROSETTA:-}" ] || exit 1
echo "$FAKE_ROSETTA"
EOF
chmod +x "$work/fakes/"*

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# Same layout as .github/workflows/release.yaml produces.
make_release() {
	mkdir -p "$work/releases/$1"
	for target in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
		dir=pvectl_$1_$target
		mkdir -p "$work/stage/$dir"
		printf '#!/bin/sh\necho "pvectl version %s (%s)"\n' "$1" "$target" >"$work/stage/$dir/pvectl"
		chmod +x "$work/stage/$dir/pvectl"
		echo license >"$work/stage/$dir/LICENSE"
		echo readme >"$work/stage/$dir/README.md"
		tar -czf "$work/releases/$1/$dir.tar.gz" -C "$work/stage" "$dir"
	done
	cp "$script" "$work/releases/$1/install.sh"
	(cd "$work/releases/$1" && sha256 -- *.tar.gz install.sh >SHA256SUMS)
}
make_release v1.0.0
make_release v2.0.0
make_release v3.0.0-rc.1
make_release v6.6.6
echo tampered >>"$work/releases/v6.6.6/pvectl_v6.6.6_linux_amd64.tar.gz"

# A PATH with only the tools install.sh needs, and shasum as the checksum tool.
# It also hides any pvectl of the machine that runs the tests.
toolbox() {
	rm -rf "$work/toolbox"
	mkdir "$work/toolbox"
	for tool in awk cat chmod cp dirname env gzip ls mkdir mktemp mv rm sh tar; do
		ln -s "$(command -v "$tool")" "$work/toolbox/$tool"
	done
	cat >"$work/toolbox/shasum" <<EOF
#!/bin/sh
PATH='$real_path'
! command -v shasum >/dev/null 2>&1 || exec shasum "\$@"
[ "\$1 \$2" = "-a 256" ] || exit 2
shift 2
exec sha256sum "\$@"
EOF
	chmod +x "$work/toolbox/shasum"
	run_path=$work/fakes:$work/toolbox
}

# --- install ---------------------------------------------------------------

begin "installs the latest release into ~/.local/bin"
run --
want_status 0
want_files "$bin" "pvectl "
want_version "$bin/pvectl" v2.0.0
want_output "installed pvectl v2.0.0 to $bin/pvectl"
end

begin "reads the script from a pipe, with arguments"
status=0
env -u PVECTL_VERSION -u PVECTL_INSTALL_DIR \
	HOME="$home" TMPDIR="$tmpdir" PATH="$run_path" FIXTURES="$work/releases" CURL_LOG="$curl_log" \
	"$shell" -s -- --version v1.0.0 <"$script" >"$work/case/out" 2>&1 || status=$?
want_status 0
want_version "$bin/pvectl" v1.0.0
end

begin "--version pins the release"
run -- --version v1.0.0
want_status 0
want_version "$bin/pvectl" v1.0.0
end

begin "PVECTL_VERSION pins the release, prereleases included"
run PVECTL_VERSION=v3.0.0-rc.1 --
want_status 0
want_version "$bin/pvectl" v3.0.0-rc.1
end

begin "--version wins over PVECTL_VERSION"
run PVECTL_VERSION=v2.0.0 -- --version v1.0.0
want_status 0
want_version "$bin/pvectl" v1.0.0
end

begin "--dir takes a path with a space"
run -- --dir "$work/case/my bin"
want_status 0
want_version "$work/case/my bin/pvectl" v2.0.0
want_absent "$bin"
end

begin "PVECTL_INSTALL_DIR selects the directory"
run PVECTL_INSTALL_DIR="$work/case/bin" --
want_status 0
want_version "$work/case/bin/pvectl" v2.0.0
want_absent "$bin"
end

begin "replaces an older pvectl"
run -- --version v1.0.0
run --
want_status 0
want_files "$bin" "pvectl "
want_version "$bin/pvectl" v2.0.0
end

for row in \
	Linux:x86_64:linux_amd64 Linux:amd64:linux_amd64 \
	Linux:aarch64:linux_arm64 Linux:arm64:linux_arm64 \
	Darwin:x86_64:darwin_amd64 Darwin:arm64:darwin_arm64; do
	target=${row##*:}
	os_cpu=${row%:*}
	begin "picks $target on ${os_cpu%:*} ${os_cpu#*:}"
	run FAKE_OS="${os_cpu%:*}" FAKE_CPU="${os_cpu#*:}" --
	want_status 0
	[ "$("$bin/pvectl")" = "pvectl version v2.0.0 ($target)" ] || fail "wrong archive"
	end
done

begin "picks darwin_arm64 in a Rosetta shell"
run FAKE_OS=Darwin FAKE_CPU=x86_64 FAKE_ROSETTA=1 --
want_status 0
[ "$("$bin/pvectl")" = "pvectl version v2.0.0 (darwin_arm64)" ] || fail "wrong archive"
end

begin "works with shasum when sha256sum is missing"
toolbox
run --
want_status 0
want_version "$bin/pvectl" v2.0.0
end

# --- PATH messages ---------------------------------------------------------

begin "warns when the directory is not in PATH"
toolbox
run --
want_output "$bin is not in PATH"
end

begin "stays quiet when the directory is in PATH"
run_path=$bin:$run_path
run --
want_status 0
want_no_output "warning"
end

for spelling in .local/bin/ .local//bin; do
	begin "stays quiet when PATH spells the directory as ~/$spelling"
	run_path=$home/$spelling:$run_path
	run --
	want_status 0
	want_no_output "warning"
	end
done

begin "warns when another pvectl is found first"
mkdir "$work/case/other"
cp "$work/stage/pvectl_v1.0.0_linux_amd64/pvectl" "$work/case/other/pvectl"
run_path=$work/case/other:$bin:$run_path
run --
want_status 0
want_output "running pvectl starts $work/case/other/pvectl"
end

# --- refusals --------------------------------------------------------------

begin "a checksum mismatch installs nothing"
run -- --version v6.6.6
want_failure
want_output "checksum mismatch"
want_absent "$home/.local"
end

begin "a checksum mismatch keeps the installed pvectl"
run -- --version v1.0.0
run -- --version v6.6.6
want_failure
want_files "$bin" "pvectl "
want_version "$bin/pvectl" v1.0.0
end

begin "neither sha256sum nor shasum"
toolbox
rm "$work/toolbox/shasum"
run --
want_failure
want_output "sha256sum or shasum is required"
want_no_output "checksum mismatch"
want_absent "$home/.local"
end

begin "unsupported OS"
run FAKE_OS=FreeBSD --
want_failure
want_output "unsupported OS"
want_absent "$home/.local"
[ ! -s "$curl_log" ] || fail "it downloaded something"
end

begin "unsupported CPU"
run FAKE_CPU=riscv64 --
want_failure
want_output "unsupported CPU"
want_absent "$home/.local"
[ ! -s "$curl_log" ] || fail "it downloaded something"
end

begin "a release that does not exist"
run -- --version v9.9.9
want_failure
want_output "download failed"
want_absent "$home/.local"
end

for bad in 1.0.0 latest v1/../../x 'v1.0.0?x' ''; do
	begin "rejects --version '$bad'"
	run -- --version "$bad"
	want_failure
	[ ! -s "$curl_log" ] || fail "it downloaded something"
	want_absent "$home/.local"
	end
done

begin "rejects an unknown argument without installing"
run -- --verison v1.0.0
want_failure
want_absent "$home/.local"
end

begin "a relative --dir is reported as an absolute path"
mkdir "$work/case/cwd"
cd "$work/case/cwd"
run -- --dir bin
cd "$here"
want_status 0
want_output "installed pvectl v2.0.0 to $work/case/cwd/bin/pvectl"
end

begin "refuses to replace a symlink"
mkdir -p "$bin"
echo original >"$work/case/target"
ln -s "$work/case/target" "$bin/pvectl"
run --
want_failure
want_output "symlink"
[ -L "$bin/pvectl" ] || fail "the symlink is gone"
[ "$(cat "$work/case/target")" = original ] || fail "the symlink's target changed"
want_files "$bin" "pvectl "
end

begin "refuses to replace a directory"
mkdir -p "$bin/pvectl"
run --
want_failure
want_output "directory"
want_files "$bin/pvectl" ""
want_files "$bin" "pvectl "
end

begin "the directory cannot be created"
echo file >"$work/case/file"
run -- --dir "$work/case/file/bin"
want_failure
want_output "cannot create"
end

for signal in INT:130 TERM:143 HUP:129; do
	begin "SIG${signal%:*} during the download cleans up"
	run KILL_WITH="${signal%:*}" --
	want_status "${signal#*:}"
	want_absent "$home/.local"
	end
done

# --- uninstall -------------------------------------------------------------

begin "--uninstall removes pvectl and keeps ~/.pvectl"
run --
mkdir "$home/.pvectl"
echo config >"$home/.pvectl/config"
echo old >"$bin/pvectl.bak"
: >"$bin/unrelated"
: >"$curl_log"
run -- --uninstall
want_status 0
want_files "$bin" "unrelated "
[ "$(cat "$home/.pvectl/config")" = config ] || fail "the config changed"
[ ! -s "$curl_log" ] || fail "it downloaded something"
end

begin "--uninstall with nothing installed"
run -- --uninstall
want_status 0
want_output "not installed in $bin"
end

begin "--uninstall refuses a symlink"
mkdir -p "$bin"
ln -s /nonexistent "$bin/pvectl"
run -- --uninstall
want_failure
[ -L "$bin/pvectl" ] || fail "the symlink is gone"
end

# --- the script itself -----------------------------------------------------

begin "--help prints the options and installs nothing"
run -- --help
want_status 0
want_output "--uninstall"
want_absent "$home/.local"
[ ! -s "$curl_log" ] || fail "it downloaded something"
end

# The last two bytes are "}" and a newline, so every prefix without the brace is
# incomplete. PATH is empty here: any command such a prefix starts, even one
# named by the first letters of a function, shows up as "not found".
begin "a truncated download runs nothing, at any length"
size=$(($(wc -c <"$script")))
n=1
while [ "$n" -le $((size - 2)) ]; do
	head -c "$n" "$script" |
		env -u PVECTL_VERSION -u PVECTL_INSTALL_DIR \
			HOME="$home" TMPDIR="$tmpdir" PATH="$work/none" "$shell" 2>&1 || true
	n=$((n + 1))
done >"$work/case/all"
grep -i 'not found' "$work/case/all" | sort -u >"$work/case/out" || true
[ ! -s "$work/case/out" ] || fail "a prefix ran commands"
want_absent "$home/.local"
end

finish
