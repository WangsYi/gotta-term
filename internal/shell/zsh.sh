# gotta shell integration for zsh, sourced as .zshrc from a shadow
# ZDOTDIR: it permanently restores ZDOTDIR, sources the user's .zshrc,
# then installs OSC 133/7 marks carrying the session's nonce so the host
# can tell them from foreign integrations.
if [[ -n "${__GOTTA_USER_ZDOTDIR_SET-}" ]]; then
    export ZDOTDIR="$__GOTTA_USER_ZDOTDIR"
elif [[ -n "${__GOTTA_ORIG_ZDOTDIR_SET-}" ]]; then
    export ZDOTDIR="$__GOTTA_ORIG_ZDOTDIR"
elif [[ -n "${__WARPGO_REAL_ZDOTDIR-}" ]]; then
    export ZDOTDIR="$__WARPGO_REAL_ZDOTDIR"
else
    unset ZDOTDIR
fi
unset __GOTTA_SHADOW_ZDOTDIR __GOTTA_ORIG_ZDOTDIR __GOTTA_ORIG_ZDOTDIR_SET __GOTTA_USER_ZDOTDIR __GOTTA_USER_ZDOTDIR_SET __WARPGO_REAL_ZDOTDIR

if [[ -r "${ZDOTDIR:-$HOME}/.zshrc" ]]; then
    . "${ZDOTDIR:-$HOME}/.zshrc"
fi

__gotta_first=1
if [[ -n "${GOTTA_CONPTY-}" ]]; then
    __gotta_reset=$'\e]9279\a'
else
    __gotta_reset=''
fi
__gotta_precmd() {
    local ec=$?
    if [[ "$__gotta_first" = 0 ]]; then
        printf '\e]133;D;%s;gotta=%s\a' "$ec" "${GOTTA_NONCE-}"
    fi
    __gotta_first=0
    printf '\e]7;file://%s%s;gotta=%s\a' "${HOST-}" "$PWD" "${GOTTA_NONCE-}"
    printf '\e]133;A;gotta=%s\a' "${GOTTA_NONCE-}"
}
__gotta_preexec() {
    printf '\e]133;C;gotta=%s\a%s' "${GOTTA_NONCE-}" "$__gotta_reset"
}
autoload -Uz add-zsh-hook
add-zsh-hook precmd __gotta_precmd
add-zsh-hook preexec __gotta_preexec
__gotta_b=$(printf '\e]133;B;gotta=%s\a' "${GOTTA_NONCE-}")
PROMPT="${PROMPT-}%{${__gotta_b}${__gotta_reset}%}"
unset __gotta_b
