#!/bin/sh
# Builds the gotta portable executable and NSIS installer into build/release/.
set -eu

cd "$(dirname "$0")/.."
VERSION=$(python3 -c "import json;print(json.load(open('mygo.json'))['version'])")
GO=${GO:-go}
export GOCACHE="${GOCACHE:-$LOCALAPPDATA/Go-build-cache}"
export GOWORK="${GOWORK:-off}"
shim_dir="$PWD/build/.nsis-bin"

setup_makensis_shim() {
	real_makensis=""
	if cur=$(command -v makensis 2>/dev/null || true); then
		case "$cur" in
			"$shim_dir"/*) cur="" ;;
		esac
		if [ -n "$cur" ] && [ -f "$cur.exe" ]; then
			real_makensis="$cur.exe"
		elif [ -n "$cur" ] && [ -f "$cur" ]; then
			real_makensis="$cur"
		fi
	fi
	if [ -z "$real_makensis" ]; then
		pf86=$(printenv "ProgramFiles(x86)" 2>/dev/null || true)
		pf64="${ProgramFiles:-}"
		if command -v cygpath >/dev/null 2>&1; then
			[ -n "$pf86" ] && pf86=$(cygpath -u "$pf86")
			[ -n "$pf64" ] && pf64=$(cygpath -u "$pf64")
		fi
		for cand in \
			"${pf86:+$pf86/NSIS/makensis.exe}" \
			"${pf64:+$pf64/NSIS/makensis.exe}" \
			"/c/Program Files (x86)/NSIS/makensis.exe" \
			"/c/Program Files/NSIS/makensis.exe"
		do
			if [ -n "$cand" ] && [ -f "$cand" ]; then
				real_makensis="$cand"
				break
			fi
		done
	fi
	if [ -z "$real_makensis" ] && [ -n "${LOCALAPPDATA:-}" ]; then
		lad="$LOCALAPPDATA"
		if command -v cygpath >/dev/null 2>&1; then
			lad=$(cygpath -u "$lad")
		fi
		for cand in "$lad"/mygo/nsis-*/makensis.exe; do
			if [ -f "$cand" ]; then
				real_makensis="$cand"
			fi
		done
	fi
	if [ -z "$real_makensis" ]; then
		return 1
	fi
	if command -v cygpath >/dev/null 2>&1; then
		real_win=$(cygpath -w "$real_makensis")
	else
		real_win=$(python3 -c 'import os,sys; print(os.path.abspath(sys.argv[1]))' "$real_makensis")
	fi
	mkdir -p "$shim_dir"
	python3 - "$shim_dir/makensis.cmd" "$real_win" <<'EOF'
import sys
path, exe = sys.argv[1], sys.argv[2]
content = (
    "@echo off\r\n"
    "if \"%~1\"==\"-VERSION\" (\r\n"
    f"  \"{exe}\" %*\r\n"
    "  exit /b %ERRORLEVEL%\r\n"
    ")\r\n"
    "echo used>\"%~dp0used\"\r\n"
    f"\"{exe}\" -DMUI_FINISHPAGE_SHOWREADME_NOTCHECKED %*\r\n"
)
with open(path, "wb") as f:
    f.write(content.encode("utf-8"))
EOF
	chmod +x "$shim_dir/makensis.cmd" 2>/dev/null || true
	case ":$PATH:" in
		*":$shim_dir:"*) ;;
		*) PATH="$shim_dir:$PATH"; export PATH ;;
	esac
	return 0
}

cleanup_build() {
	rm -rf build/.tmp-base "$shim_dir" resources/daemon
}
trap cleanup_build EXIT

if command -v python3 >/dev/null 2>&1; then
	python3 scripts/refresh-agent-rules.py || \
		echo "WARNING: agent rules not refreshed; shipping the committed bundle"
else
	echo "WARNING: no python3 on PATH; shipping the committed agent rules bundle"
fi

rm -rf build/.staging-* build/.tmp-base resources/daemon
mkdir -p build/release resources/daemon

# Cross-compile standalone remote daemon assets for Linux SSH targets.
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO" build -ldflags="-s -w" -o resources/daemon/gotta-daemon-linux-amd64 ./cmd/gotta-daemon
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO" build -ldflags="-s -w" -o resources/daemon/gotta-daemon-linux-arm64 ./cmd/gotta-daemon

has_shim=0
if setup_makensis_shim; then
	has_shim=1
	rm -f "$shim_dir/used"
fi
"$GO" tool mygo build -o build/.tmp-base
if [ "$has_shim" -eq 0 ]; then
	if ! setup_makensis_shim; then
		echo "ERROR: failed to locate makensis.exe for desktop shortcut shim" >&2
		exit 1
	fi
	rm -rf build/.tmp-base
	rm -f "$shim_dir/used"
	"$GO" tool mygo build -o build/.tmp-base
fi
if [ ! -f "$shim_dir/used" ]; then
	echo "ERROR: installer did not invoke makensis desktop shortcut shim" >&2
	exit 1
fi

cp "build/.tmp-base/windows-amd64/gotta.exe" build/release/gotta.exe
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$GO" build -ldflags="-s -w" -o build/release/gotta-cli.exe ./cmd/gotta-cli
cp "build/.tmp-base/windows-amd64/gotta-setup-$VERSION-amd64.exe" \
	"build/release/gotta-setup-$VERSION-amd64.exe"

cleanup_build
ls -la build/release/
(
	cd build/release
	sha256sum \
		"gotta-setup-$VERSION-amd64.exe" \
		"gotta.exe" \
		"gotta-cli.exe" > SHA256SUMS.txt
	cat SHA256SUMS.txt
)
