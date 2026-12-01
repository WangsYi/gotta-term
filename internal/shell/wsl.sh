#!/bin/sh
# Resolve the WSL user's configured login shell (/etc/passwd) instead of
# hardcoding bash, and attach gotta's bash or zsh integration when supported.
bash_rc="$1"
zdot="$2"

user=$(id -un 2>/dev/null || printf '%s' "${USER:-}")
sh=""
if [ -n "$user" ] && command -v getent >/dev/null 2>&1; then
	sh=$(getent passwd "$user" 2>/dev/null | cut -d: -f7)
fi
if [ -z "$sh" ] && [ -n "$user" ] && [ -r /etc/passwd ]; then
	sh=$(awk -F: -v u="$user" '$1 == u { print $7; exit }' /etc/passwd 2>/dev/null)
fi
if [ -z "$sh" ] || [ ! -x "$sh" ]; then
	if [ -n "${SHELL:-}" ] && [ -x "${SHELL:-}" ]; then
		sh="$SHELL"
	elif [ -x /bin/bash ]; then
		sh=/bin/bash
	else
		sh=/bin/sh
	fi
fi

export SHELL="$sh"
base=${sh##*/}
case "$base" in
zsh)
	if [ -n "$zdot" ] && [ -d "$zdot" ]; then
		if [ "${ZDOTDIR+x}" = x ]; then
			export __GOTTA_ORIG_ZDOTDIR="$ZDOTDIR"
			export __GOTTA_ORIG_ZDOTDIR_SET=1
		else
			unset __GOTTA_ORIG_ZDOTDIR __GOTTA_ORIG_ZDOTDIR_SET
		fi
		export __GOTTA_SHADOW_ZDOTDIR="$zdot"
		export ZDOTDIR="$zdot"
	fi
	exec "$sh" -l -i
	;;
bash)
	if [ -n "$bash_rc" ] && [ -r "$bash_rc" ]; then
		exec "$sh" --rcfile "$bash_rc" -i
	fi
	exec "$sh" -l -i
	;;
*)
	exec "$sh" -l
	;;
esac
