# gotta shadow .zprofile: restore user ZDOTDIR before sourcing the user's
# .zprofile, then hand shadow ZDOTDIR onward to .zshrc when interactive.
if [[ -n "${__GOTTA_USER_ZDOTDIR_SET-}" ]]; then
    export ZDOTDIR="$__GOTTA_USER_ZDOTDIR"
else
    unset ZDOTDIR
fi

if [[ -r "${ZDOTDIR:-$HOME}/.zprofile" ]]; then
    . "${ZDOTDIR:-$HOME}/.zprofile"
fi

if [[ "${ZDOTDIR+x}" = x ]]; then
    export __GOTTA_USER_ZDOTDIR="$ZDOTDIR"
    export __GOTTA_USER_ZDOTDIR_SET=1
else
    unset __GOTTA_USER_ZDOTDIR __GOTTA_USER_ZDOTDIR_SET
fi

if [[ -o interactive ]] && [[ -n "${__GOTTA_SHADOW_ZDOTDIR-}" ]]; then
    ZDOTDIR="$__GOTTA_SHADOW_ZDOTDIR"
else
    unset __GOTTA_SHADOW_ZDOTDIR __GOTTA_ORIG_ZDOTDIR __GOTTA_ORIG_ZDOTDIR_SET __GOTTA_USER_ZDOTDIR __GOTTA_USER_ZDOTDIR_SET
fi
