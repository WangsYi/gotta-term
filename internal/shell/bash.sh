# gotta shell integration for bash, run via --rcfile. Sources the user's
# own startup files first, then installs OSC 133/7 marks carrying the
# session's nonce so the host can tell them from foreign integrations.
[ -r /etc/bash.bashrc ] && . /etc/bash.bashrc
[ -r "$HOME/.bashrc" ] && . "$HOME/.bashrc"

__gotta_first=1
__gotta_prompt() {
    local ec=$?
    if [ "$__gotta_first" = 0 ]; then
        printf '\e]133;D;%s;gotta=%s\a' "$ec" "$GOTTA_NONCE"
    fi
    __gotta_first=0
    printf '\e]7;file://%s%s;gotta=%s\a' "$HOSTNAME" "$PWD" "$GOTTA_NONCE"
    printf '\e]133;A;gotta=%s\a' "$GOTTA_NONCE"
}
# The patched ConPTY resets its grid on OSC 9279 right after the B/C
# marks; a real PTY leaves it alone.
if [ -n "$GOTTA_CONPTY" ]; then
    __gotta_reset='\e]9279\a'
else
    __gotta_reset=''
fi
# PS0 (bash >= 4.4) prints after the command line is read, before it runs:
# the pre-exec mark needs no DEBUG trap.
PS0='\[\e]133;C;gotta='"$GOTTA_NONCE"'\a\]'$__gotta_reset
PROMPT_COMMAND="__gotta_prompt${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
PS1="${PS1}"'\[\e]133;B;gotta='"$GOTTA_NONCE"'\a\]'"$__gotta_reset"
