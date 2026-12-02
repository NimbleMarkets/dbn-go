#!/bin/bash
# Checks the links between the repository's Markdown files: a link to a file
# must name one that exists, and a link to a heading must name one the file
# has. Links to other sites are not followed, so this needs no network.
#
# Usage: tests/check_markdown_links.sh [FILE.md ...]
# With no files, it checks the top-level documents and each command's README.

set -euo pipefail

if [ $# -eq 0 ]; then
    set -- ./*.md cmd/README.md cmd/*/README.md
fi

# prose FILE prints FILE without its code blocks, where "](" is code and a
# line that starts with "#" is a comment.
prose() {
    awk '/^ *(```|~~~)/ { fenced = !fenced; next } !fenced' "$1"
}

# anchors FILE prints the anchor GitHub gives each heading of FILE: lower
# case, with punctuation dropped and spaces turned to hyphens.
anchors() {
    prose "$1" | sed -n -e 's/^#\{1,\} \{1,\}//p' |
        tr '[:upper:]' '[:lower:]' |
        sed -e 's/[^a-z0-9 _-]//g' -e 's/ /-/g'
}

failures=0
checked=0
for file in "$@"; do
    dir=$(dirname "${file}")
    while IFS= read -r link; do
        case "${link}" in
        *://* | mailto:*) continue ;;
        esac
        checked=$((checked + 1))
        path=${link%%#*}
        anchor=
        case "${link}" in
        *'#'*) anchor=${link#*#} ;;
        esac
        target=${file}
        if [ -n "${path}" ]; then
            target=${dir}/${path}
            if [ ! -e "${target}" ]; then
                echo "FAIL: ${file} links to ${link}, and there is no ${target}" >&2
                failures=$((failures + 1))
                continue
            fi
        fi
        if [ -n "${anchor}" ] && [ -f "${target}" ] && ! grep -q -x -F -e "${anchor}" <<<"$(anchors "${target}")"; then
            echo "FAIL: ${file} links to ${link}, and ${target} has no heading '${anchor}'" >&2
            failures=$((failures + 1))
        fi
    done < <(prose "${file}" | grep -o -E '\]\([^) ]+\)' | sed -e 's/^](//' -e 's/)$//')
done

if [ "${failures}" -ne 0 ]; then
    echo "${failures} of ${checked} links are broken" >&2
    exit 1
fi
echo "OK: ${checked} links between Markdown files resolve"
