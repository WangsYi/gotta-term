# gotta shell integration for PowerShell: OSC 133 prompt marks and
# OSC 7 cwd. Dot-sourced after the user's profile (-NoProfile is NOT used),
# so it wraps whatever prompt the profile left. Every marker carries a
# per-session nonce (";gotta=<nonce>") so the host can tell them from the
# OSC 133/9;9 that prompt tools emit: foreign marks are dropped there.
#
# Commands never enter the console's input line: PSConsoleHostReadLine —
# installed last, replacing whatever the profile put there — reads each
# command from the session's named pipe as a base64 line, so ConPTY's
# input echo and its async committed-line repaint have nothing to paint.
# The prompt's own B mark and this reader's B..C frame the (empty) input
# region; command output follows C untouched. PSReadLine's history file
# gets the clean command via AddToHistory.
$global:__gotta_nonce = $env:GOTTA_NONCE
$global:__gotta_mark = ";gotta=$global:__gotta_nonce"
$global:__gotta_first = $true
$global:__gotta_prev_prompt = $function:prompt
$global:__gotta_reader = $null

# Bare sessions (GOTTA_BARE) keep the console's own readline: the user
# types into a plain terminal and no command channel exists to read.
if ($env:GOTTA_BARE -ne '1') {
function global:PSConsoleHostReadLine {
    $e = [string][char]27
    $bel = [string][char]7
    # 133;B + 9279: reset ConPTY's grid so repaints start from a clean screen.
    [Console]::Out.Write("${e}]133;B$global:__gotta_mark${bel}${e}]9279${bel}")
    if ($null -eq $global:__gotta_reader) {
        try {
            $pipe = [System.IO.Pipes.NamedPipeClientStream]::new(".", "gotta-$env:GOTTA_NONCE", [System.IO.Pipes.PipeDirection]::In)
            $pipe.Connect()
            $global:__gotta_reader = [System.IO.StreamReader]::new($pipe, [System.Text.Encoding]::UTF8)
        } catch {
            # No channel (session died before we connected): fall back to a
            # plain readline so the console stays usable.
            return [Console]::In.ReadLine()
        }
    }
    $line64 = $global:__gotta_reader.ReadLine()
    if ($null -eq $line64) {
        # The session is gone; leave instead of looping on a dead pipe.
        return "exit"
    }
    $cmd = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line64))
    [Console]::Out.Write("${e}]133;C$global:__gotta_mark${bel}${e}]9279${bel}")
    try {
        # PSReadLine's own line engine never runs here, so AddToHistory
        # throws; write to the shared history file like it would.
        $hp = (Get-PSReadLineOption).HistorySavePath
        if ($hp) { [System.IO.File]::AppendAllText($hp, $cmd + [Environment]::NewLine) }
    } catch {}
    return $cmd
}
}

function global:prompt {
    $ok = $?
    $code = 0
    if (-not $ok) {
        # A cmdlet that succeeds leaves a previous native code untouched,
        # so read $LASTEXITCODE only on failure.
        $code = 1
        if ($null -ne $global:LASTEXITCODE -and $global:LASTEXITCODE -ne 0) { $code = $global:LASTEXITCODE }
    }
    $e = [string][char]27
    $bel = [string][char]7
    $mark = $global:__gotta_mark
    $out = ""
    if (-not $global:__gotta_first) {
        $out += "${e}]133;D;${code}${mark}${bel}"
    }
    $global:__gotta_first = $false
    $cwd = (Get-Location).Path -replace '\\', '/'
    $out += "${e}]7;file://$env:COMPUTERNAME/$cwd${mark}${bel}"
    $out += "${e}]133;A${mark}${bel}"
    $p = $null
    if ($null -ne $global:__gotta_prev_prompt) {
        try { $p = & $global:__gotta_prev_prompt } catch { $p = $null }
    }
    if ($null -eq $p) { $p = "PS $((Get-Location).Path)> " }
    $out += [string]$p
    return $out
}
