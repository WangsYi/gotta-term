# Extras — our additions to herdr's published rules

`scripts/refresh-agent-rules.py` writes `../rules.json` and `../rules/` from
herdr.dev and touches nothing here. Files in this directory are merged over
the upstream bundle at load, followed by this machine's own:

    %APPDATA%\gotta\agent-rules\*.json

The format is the same JSON as `rules.json`, so an entry can be copied out
of it and edited. A file only ever **adds** — an alias, a rule, or a whole
agent upstream does not list. Nothing subtracts, and a file that does not
parse is skipped with a line in `agentrules.Err()` rather than taking the
rest of the detection down with it.

Use it when an agent's own UI says who it is and upstream's rules do not
know that spelling. `pi.json` is the one example we ship: a pi at rest shows
`π` in its window title and nothing else, and `pi.toml` upstream knows only
"pi" — so the alias is ours, and no state rule is, because pi's screen does
not show one.

Check a file with the app rather than guessing: run it with `GOTTA_DEBUG=1`
and each pane's screen text, title and verdict print every four seconds.
