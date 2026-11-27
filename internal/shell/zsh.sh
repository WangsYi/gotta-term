# gotta shell integration for zsh, sourced as .zshrc from a shadow
# ZDOTDIR: it sources the user's own files, then installs OSC 133/7 marks
# carrying the session's nonce so the host can tell them from foreign
# integrations.
__gotta_zdot="${ZDOTDIR:-$HOME}"
# The real ZDOTDIR was saved by the launcher before switching.
if [ -n "$__WARPGO_REAL_ZDOTDIR" ]; then
    __gotta_zdot="$__WARPGO_REAL_ZDOTDIR"
    ZDOTDIR="$__WARPGO_REAL_ZDOTDIR"
fi
for f in /etc/zshrc /etc/zsh/zshrc "$__gotta_zdot/.zshrc"; do
    [ -r "$f" ] && . "$f"
done
unset __gotta_zdot

__gotta_first=1
__gotta_precmd() {
    local ec=$?
    if [ "$__gotta_first" = 0 ]; then
        printf '\e]133;D;%s;gotta=%s\a' "$ec" "$GOTTA_NONCE"
    fi
    __gotta_first=0
    printf '\e]7;file://%s%s;gotta=%s\a' "$HOST" "$PWD" "$GOTTA_NONCE"
    printf '\e]133;A;gotta=%s\a' "$GOTTA_NONCE"
}
__gotta_preexec() {
    printf '\e]133;C;gotta=%s\a' "$GOTTA_NONCE"
}
autoload -Uz add-zsh-hook
add-zsh-hook precmd __gotta_precmd
add-zsh-hook preexec __gotta_preexec
__gotta_b=$(printf '\e]133;B;gotta=%s\a' "$GOTTA_NONCE")
PROMPT="${PROMPT}%{${__gotta_b}%}"
unset __gotta_b
