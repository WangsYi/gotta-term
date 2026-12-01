# gotta shadow .zshenv: restore real ZDOTDIR before sourcing the user's own
# .zshenv, then keep shadow ZDOTDIR only for the remaining interactive startup.
if [[ -n "${__GOTTA_ORIG_ZDOTDIR_SET-}" ]]; then
    export ZDOTDIR="$__GOTTA_ORIG_ZDOTDIR"
else
    unset ZDOTDIR
fi

if [[ -r "${ZDOTDIR:-$HOME}/.zshenv" ]]; then
    . "${ZDOTDIR:-$HOME}/.zshenv"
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
