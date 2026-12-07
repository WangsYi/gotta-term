#!/bin/sh
# Builds both gotta installers: one without herdr core, one with it
# bundled. The bundled one carries the Windows core this app runs on and
# linux x86_64/aarch64 cores it can install into a WSL distro or onto a
# machine reached over ssh.
#
#   scripts/build-release.sh [path-to-hc.exe] [path-to-linux-herdr-core]
#
# Everything lands in build/release/: the exe and the two installers.
# Missing binaries default to the installed Windows hc and to the linux
# one from releases.herdr.dev.
set -eu

cd "$(dirname "$0")/.."
VERSION=$(python3 -c "import json;print(json.load(open('mygo.json'))['version'])")
GO=${GO:-go}
export GOCACHE="${GOCACHE:-$LOCALAPPDATA/Go-build-cache}"
export GOWORK="${GOWORK:-off}"
manifest_url=https://releases.herdr.dev/core/latest.json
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
	py_exe=$(python3 -c 'import sys; print(sys.executable)')
	if command -v cygpath >/dev/null 2>&1; then
		real_win=$(cygpath -w "$real_makensis")
		py_win=$(cygpath -w "$py_exe")
	else
		real_win=$(python3 -c 'import os,sys; print(os.path.abspath(sys.argv[1]))' "$real_makensis")
		py_win=$(python3 -c 'import os,sys; print(os.path.abspath(sys.argv[1]))' "$py_exe")
	fi
	mkdir -p "$shim_dir"
	cat <<'EOF' > "$shim_dir/patch_nsi.py"
import os
import re
import sys

nsi_path = None
for arg in sys.argv[1:]:
    if arg.lower().endswith(".nsi"):
        nsi_path = arg
        break

if not nsi_path:
    sys.exit(0)

if not os.path.isfile(nsi_path):
    print(f"patch_nsi.py: missing .nsi file: {nsi_path}", file=sys.stderr)
    sys.exit(1)

with open(nsi_path, "r", encoding="utf-8-sig", newline="") as f:
    text = f.read()

fn_matches = list(re.finditer(r"(?ms)^Function CloseApp\r?\n.*?^FunctionEnd\r?$", text))
if len(fn_matches) != 1:
    print(f"patch_nsi.py: expected 1 Function CloseApp block in {nsi_path}, found {len(fn_matches)}", file=sys.stderr)
    sys.exit(1)

m = fn_matches[0]
block = m.group(0)
old = "$$_.ExecutablePath -and $$_.ProcessId -ne $$PID -and $$_.ProcessId -ne $$installer -and $$_.ExecutablePath.StartsWith($$dir, [StringComparison]::OrdinalIgnoreCase)"
new = (
    old
    + " -and $$_.Name -notlike 'hc.exe*'"
    + " -and -not $$_.ExecutablePath.StartsWith($$dir + 'conpty\\', [StringComparison]::OrdinalIgnoreCase)"
)
count = block.count(old)
if count != 1:
    print(f"patch_nsi.py: expected 1 CloseApp filter match in {nsi_path}, got {count}", file=sys.stderr)
    sys.exit(1)

patched_block = block.replace(old, new, 1)
patched = text[:m.start()] + patched_block + text[m.end():]
with open(nsi_path, "w", encoding="utf-8-sig", newline="") as f:
    f.write(patched)
EOF
	python3 - "$shim_dir/makensis.cmd" "$real_win" "$py_win" <<'EOF'
import sys
path, exe, py = sys.argv[1], sys.argv[2], sys.argv[3]
content = (
    "@echo off\r\n"
    "if \"%~1\"==\"-VERSION\" (\r\n"
    f"  \"{exe}\" %*\r\n"
    "  exit /b %ERRORLEVEL%\r\n"
    ")\r\n"
    f"\"{py}\" \"%~dp0patch_nsi.py\" %*\r\n"
    "if errorlevel 1 exit /b %ERRORLEVEL%\r\n"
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
	rm -rf resources/windows-amd64 resources/herdr-core build/.core-stage build/.core-win build/.tmp-base build/.tmp-hc "$shim_dir"
}
trap cleanup_build EXIT

# The agent-detection rules are herdr's, published at herdr.dev, and a
# release should carry the freshest copy — they are what the navigator
# reads a pane's screen with. A rules feed being unreachable is no reason
# a release cannot be built: the committed bundle ships, loudly.
if command -v python3 >/dev/null 2>&1; then
	python3 scripts/refresh-agent-rules.py || \
		echo "WARNING: agent rules not refreshed; shipping the committed bundle"
else
	echo "WARNING: no python3 on PATH; shipping the committed agent rules bundle"
fi

hc_src="${1:-${LOCALAPPDATA:-}/Programs/herdr-core/hc.exe}"
if [ ! -f "$hc_src" ]; then
	hc_zip=/tmp/herdr-core-windows-x86_64.zip
	echo "downloading herdr core for windows from releases.herdr.dev"
	curl -fsSL --retry 3 -o "$hc_zip.tmp" \
		"$(curl -fsSL $manifest_url | \
		   python3 -c "import json,sys;print(json.load(sys.stdin)['targets']['windows-x86_64']['url'])")"
	mv "$hc_zip.tmp" "$hc_zip"
	rm -rf build/.core-win
	python3 - "$hc_zip" <<'EOF'
import os, posixpath, sys, zipfile
z = zipfile.ZipFile(sys.argv[1])
names = [n for n in z.namelist() if n.endswith(("hc.exe", "herdr-core.exe"))]
# Extract under build/, not /tmp: this python is a Windows one, and its
# "/tmp" is another drive's tmp than the shell's.
z.extract(names[0], "build/.core-win")
for n in z.namelist():
    norm = n.replace("\\", "/")
    if norm.endswith("/") or os.path.isabs(norm) or ":" in norm:
        continue
    parts = [p for p in norm.split("/") if p]
    if ".." in parts or "." in parts:
        continue
    is_conpty = len(parts) >= 2 and (parts[0].lower() == "conpty" or (len(parts) >= 3 and parts[1].lower() == "conpty"))
    if n == "LICENSE" or n.startswith("THIRD-PARTY-NOTICES/") or is_conpty:
        z.extract(n, "build/.core-win")
print("extracted", names[0], "and its conpty/license notices")
EOF
	hc_src=$(find build/.core-win -maxdepth 2 \( -name "hc.exe" -o -name "herdr-core.exe" \) | head -1)
fi

linux_src="${2:-/tmp/herdr-core-linux/herdr-core}"
if [ ! -f "$linux_src" ]; then
	linux_tar=/tmp/herdr-core-linux-x86_64.tar.gz
	echo "downloading herdr core for linux x86_64 from releases.herdr.dev"
	curl -fsSL --retry 3 -o "$linux_tar.tmp" \
		"$(curl -fsSL $manifest_url | \
		   python3 -c "import json,sys;print(json.load(sys.stdin)['targets']['linux-x86_64']['url'])")"
	mv "$linux_tar.tmp" "$linux_tar"
	rm -rf /tmp/herdr-core-linux
	mkdir -p /tmp/herdr-core-linux
	tar -xzf "$linux_tar" -C /tmp/herdr-core-linux
	linux_src=/tmp/herdr-core-linux/herdr-core
fi

linux_arm_src="${3:-/tmp/herdr-core-linux-arm64/herdr-core}"
if [ ! -f "$linux_arm_src" ]; then
	arm_tar=/tmp/herdr-core-linux-aarch64.tar.gz
	echo "downloading herdr core for linux arm64 from releases.herdr.dev"
	curl -fsSL --retry 3 -o "$arm_tar.tmp" \
		"$(curl -fsSL $manifest_url | \
		   python3 -c "import json,sys;print(json.load(sys.stdin)['targets']['linux-aarch64']['url'])")"
	mv "$arm_tar.tmp" "$arm_tar"
	rm -rf /tmp/herdr-core-linux-arm64
	mkdir -p /tmp/herdr-core-linux-arm64
	tar -xzf "$arm_tar" -C /tmp/herdr-core-linux-arm64
	linux_arm_src=/tmp/herdr-core-linux-arm64/herdr-core
fi

# A killed build leaves mygo's staging dir behind; clear stale ones.
rm -rf build/.staging-*
rm -rf build/.tmp-base build/.tmp-hc
mkdir -p build/release

# The cores are third-party (Apache-2.0): their license and notices ship
# beside them, in the install as well. The Windows installer's notices
# live next to the installed hc.exe; the linux tarball carries its own.
win_license="$(dirname "$hc_src")/LICENSE"
win_notices="$(dirname "$hc_src")/THIRD-PARTY-NOTICES"
if [ ! -d "$win_notices" ] && [ -d "${LOCALAPPDATA:-}/Programs/herdr-core/THIRD-PARTY-NOTICES" ]; then
	win_notices="${LOCALAPPDATA:-}/Programs/herdr-core/THIRD-PARTY-NOTICES"
fi
win_conpty="$(dirname "$hc_src")/conpty"
if [ ! -f "$win_conpty/conpty.dll" ] && [ -d "${LOCALAPPDATA:-}/Programs/herdr-core/conpty" ]; then
	win_conpty="${LOCALAPPDATA:-}/Programs/herdr-core/conpty"
fi
linux_dir="$(dirname "$linux_src")"

# Stage both cores outside resources/: the baseline build clears
# resources/, and a source that lives there must survive it.
rm -rf build/.core-stage
mkdir -p build/.core-stage
cp "$hc_src" build/.core-stage/hc.exe
if [ -f "$win_conpty/conpty.dll" ] && [ -f "$win_conpty/x64/OpenConsole.exe" ]; then
	cp -r "$win_conpty" build/.core-stage/conpty
else
	mkdir -p build/.core-stage/conpty/x64
	cp internal/pty/conpty/x64/conpty.dll build/.core-stage/conpty/conpty.dll
	cp internal/pty/conpty/x64/OpenConsole.exe build/.core-stage/conpty/x64/OpenConsole.exe
fi
cp "$linux_src" build/.core-stage/herdr-core
cp "$linux_arm_src" build/.core-stage/herdr-core-arm64
hc_src=build/.core-stage/hc.exe
linux_src=build/.core-stage/herdr-core
linux_arm_src=build/.core-stage/herdr-core-arm64

echo "== baseline (no hc)"
rm -rf resources/windows-amd64 resources/herdr-core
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
	echo "ERROR: baseline installer did not invoke makensis desktop shortcut shim" >&2
	exit 1
fi
cp "build/.tmp-base/windows-amd64/gotta.exe" build/release/gotta.exe
cp "build/.tmp-base/windows-amd64/gotta-setup-$VERSION-amd64.exe" \
	"build/release/gotta-setup-$VERSION-amd64.exe"

echo "== bundled (windows hc $(sha256sum "$hc_src" | cut -c1-12)…, linux x86_64 $(sha256sum "$linux_src" | cut -c1-12)…, linux arm64 $(sha256sum "$linux_arm_src" | cut -c1-12)…)"
mkdir -p resources/windows-amd64 resources/herdr-core
cp "$hc_src" resources/windows-amd64/hc.exe
cp -r build/.core-stage/conpty resources/windows-amd64/conpty
if [ ! -f resources/windows-amd64/conpty/conpty.dll ] || [ ! -f resources/windows-amd64/conpty/x64/OpenConsole.exe ]; then
	echo "ERROR: -with-hc installer is missing resources/windows-amd64/conpty/{conpty.dll,x64/OpenConsole.exe}" >&2
	exit 1
fi
cp "$linux_src" resources/herdr-core/linux-x86_64
cp "$linux_arm_src" resources/herdr-core/linux-aarch64
if [ -f "$win_license" ]; then
	cp "$win_license" resources/windows-amd64/herdr-core-LICENSE
fi
if [ -d "$win_notices" ]; then
	cp -r "$win_notices" resources/windows-amd64/THIRD-PARTY-NOTICES
else
	echo "warning: no THIRD-PARTY-NOTICES beside $hc_src; the with-hc installer ships hc without its notices" >&2
fi
if [ -f "$linux_dir/LICENSE" ]; then
	cp "$linux_dir/LICENSE" resources/herdr-core/LICENSE
fi
if [ -f "$linux_dir/THIRD-PARTY-NOTICES" ]; then
	cp "$linux_dir/THIRD-PARTY-NOTICES" resources/herdr-core/THIRD-PARTY-NOTICES
fi
rm -f "$shim_dir/used"
"$GO" tool mygo build -o build/.tmp-hc
if [ ! -f "$shim_dir/used" ]; then
	echo "ERROR: -with-hc installer did not invoke makensis desktop shortcut shim" >&2
	exit 1
fi
cp "build/.tmp-hc/windows-amd64/gotta-setup-$VERSION-amd64.exe" \
	"build/release/gotta-setup-$VERSION-amd64-with-hc.exe"

# Leave the working tree as it was: a plain `mygo build` must not bundle
# a core just because the release script ran here once.
cleanup_build
ls -la build/release/
# Hash only the current release outputs from inside build/release/ so
# SHA256SUMS.txt uses clean basenames and avoids unrelated files parked there.
(
	cd build/release
	sha256sum \
		"gotta-setup-$VERSION-amd64-with-hc.exe" \
		"gotta-setup-$VERSION-amd64.exe" \
		"gotta.exe" > SHA256SUMS.txt
	cat SHA256SUMS.txt
)
