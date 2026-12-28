#!/bin/sh
# Builds the gotta portable executable and NSIS installer into build/release/.
set -eu

cd "$(dirname "$0")/.."
VERSION=$(python3 -c "import json;print(json.load(open('mygo.json'))['version'])")
GO=${GO:-go}
export GOCACHE="${GOCACHE:-$LOCALAPPDATA/Go-build-cache}"
export GOWORK="${GOWORK:-off}"
export CGO_ENABLED=0
export GOFLAGS="${GOFLAGS:--buildvcs=false}"
OUT_DIR="${GOTTA_RELEASE_OUT:-build/release}"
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
	python3 scripts/refresh-providers.py || \
		echo "WARNING: provider catalog not refreshed; shipping the committed bundle"
else
	echo "WARNING: no python3 on PATH; shipping the committed agent rules & provider bundles"
fi

rm -rf build/.staging-* build/.tmp-base resources/daemon
mkdir -p "$OUT_DIR" resources/daemon

# Cross-compile standalone remote daemon assets for Linux and macOS SSH targets.
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO" build -ldflags="-s -w -X gotta/internal/config.Version=$VERSION" -o resources/daemon/gotta-daemon-linux-amd64 ./cmd/gotta-daemon
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO" build -ldflags="-s -w -X gotta/internal/config.Version=$VERSION" -o resources/daemon/gotta-daemon-linux-arm64 ./cmd/gotta-daemon
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 "$GO" build -ldflags="-s -w -X gotta/internal/config.Version=$VERSION" -o resources/daemon/gotta-daemon-darwin-amd64 ./cmd/gotta-daemon
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 "$GO" build -ldflags="-s -w -X gotta/internal/config.Version=$VERSION" -o resources/daemon/gotta-daemon-darwin-arm64 ./cmd/gotta-daemon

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

cp "build/.tmp-base/windows-amd64/gotta.exe" "$OUT_DIR/gotta.exe"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$GO" build -ldflags="-s -w -X gotta/internal/config.Version=$VERSION" -o "$OUT_DIR/gotta-cli.exe" ./cmd/gotta-cli
cp "build/.tmp-base/windows-amd64/gotta-setup-$VERSION-amd64.exe" \
	"$OUT_DIR/gotta-setup-$VERSION-amd64.exe"

cleanup_build
ls -la "$OUT_DIR/"
(
	cd "$OUT_DIR"
	sha256sum \
		"gotta-setup-$VERSION-amd64.exe" \
		"gotta.exe" \
		"gotta-cli.exe" > SHA256SUMS.txt
	cat SHA256SUMS.txt
)
if command -v python3 >/dev/null 2>&1; then
	python3 - "$OUT_DIR" "$VERSION" <<'EOF'
import datetime, hashlib, json, os, sys
out_dir, ver = sys.argv[1], sys.argv[2]
prerelease = "-" in ver.split("+", 1)[0]
names = [f"gotta-setup-{ver}-amd64.exe", "gotta.exe", "gotta-cli.exe"]
files = []
for name in names:
    path = os.path.join(out_dir, name)
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    files.append({"name": name, "size": os.path.getsize(path), "sha256": h.hexdigest()})
manifest = {
    "version": ver,
    "tag": f"v{ver}",
    "channel": "beta" if prerelease else "stable",
    "prerelease": prerelease,
    "published_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "files": files,
}
with open(os.path.join(out_dir, "release-manifest.json"), "w", encoding="utf-8") as f:
    json.dump(manifest, f, indent=2)
    f.write("\n")
EOF
	cat "$OUT_DIR/release-manifest.json"
fi
