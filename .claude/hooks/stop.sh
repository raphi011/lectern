#!/bin/sh
# Stop hook: when Claude ends a turn, run every tool that repairs code by
# itself, then lint. What no tool could repair goes back to Claude (exit 2).
cd "$CLAUDE_PROJECT_DIR" || exit 0

# Claude is already continuing because of this hook: let it stop, so a failure
# it cannot repair (a tool bug) does not loop. CI is the gate.
grep -q '"stop_hook_active": *true' && exit 0

git status --porcelain | grep -qE '\.(go|mod|sum|sql|templ|yml|yaml)$' || exit 0

start=$(date +%s)
out=$({ mise run gen && mise run fix && mise run lint; } 2>&1)
rc=$?
# One line per run, read when the setup is evaluated.
echo "$(date -u +%FT%TZ) rc=${rc} secs=$(($(date +%s) - start))" >>.claude/hooks/stop.log
[ "$rc" -eq 0 ] && exit 0

{
	echo "mise run gen, fix or lint failed. Repair it, or say why it is not yours to repair:"
	printf '%s\n' "$out" | tail -n 60
} >&2
exit 2
