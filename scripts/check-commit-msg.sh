#!/bin/sh
# Refuse a commit message that names an AI tool as a co-author.
#
# AGENTS.md follows the Linux kernel AI guidelines. The human contributor is
# the sole author. An AI tool goes in an Assisted-by trailer only. Some tools
# (for example Cursor) append "Co-authored-by: Cursor <cursoragent@cursor.com>"
# on their own. This check stops that trailer.
#
# Usage:
#   scripts/check-commit-msg.sh FILE        check one message file (commit-msg hook)
#   scripts/check-commit-msg.sh --range A..B  check each commit in a range (CI)
set -eu

ai_pattern='cursor|claude|anthropic|copilot|openai|chatgpt|codex|gemini|opencode|aider|devin|windsurf|codeium|tabnine|amazon ?q|codewhisperer|jules'

# check_message prints the bad trailers of one message and returns 1 for a hit.
check_message() {
	bad=$(grep -iE '^(co-authored-by|co-developed-by):' | grep -iE "$ai_pattern" || true)
	if [ -n "$bad" ]; then
		printf '%s\n' "$bad"
		return 1
	fi
	return 0
}

hint='Remove the trailer. Credit an AI tool with "Assisted-by: AGENT:MODEL" only (see AGENTS.md).'

if [ "${1:-}" = "--range" ]; then
	range=${2:?missing range}
	status=0
	for sha in $(git rev-list "$range"); do
		if ! out=$(git log -1 --format=%B "$sha" | check_message); then
			echo "commit $sha names an AI tool as a co-author:"
			echo "  $out"
			status=1
		fi
	done
	[ "$status" -eq 0 ] || echo "$hint"
	exit "$status"
fi

file=${1:?usage: check-commit-msg.sh FILE | --range A..B}
# Drop the comment lines that git strips from the final message.
if ! out=$(grep -v '^#' "$file" | check_message); then
	echo "commit message names an AI tool as a co-author:"
	echo "  $out"
	echo "$hint"
	exit 1
fi
