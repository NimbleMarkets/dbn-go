#!/bin/bash
# Checks the links between the repository's Markdown files: a link to a file
# must name one that exists, and a link to a heading must name one the file
# has. Links to other sites are not followed, so this needs no network.
#
# Usage: tests/check_markdown_links.sh [--hugo] [FILE.md ...]
#
# With no files, it checks the top-level documents, each command's README, and
# the pages of the documentation site under docs/hugo/content.
#
# A page of the documentation site is built by Hugo into a directory, so a
# plain link from one page to another's Markdown file is dead on the site,
# though the file is there in the repository. Such a page must link with a
# relref, {{< relref "PAGE" >}}, which is checked here and which Hugo refuses
# to build when its page is missing. Files under docs/hugo/content are taken
# to be such pages, and --hugo says the files named are, wherever they are:
# the command pages are generated at build time and are not in the repository.

set -euo pipefail

HUGO_CONTENT=docs/hugo/content

all_hugo=false
if [ "${1:-}" = "--hugo" ]; then
    all_hugo=true
    shift
fi

if [ $# -eq 0 ]; then
    set -- ./*.md cmd/README.md cmd/*/README.md "${HUGO_CONTENT}"/*.md "${HUGO_CONTENT}"/*/*.md
fi

# prose FILE prints FILE without its code blocks, where "](" is code and a
# line that starts with "#" is a comment.
prose() {
    awk '/^ *(```|~~~)/ { fenced = !fenced; next } !fenced' "$1"
}

# anchors FILE prints the anchor GitHub, and Hugo, gives each heading of FILE:
# lower case, with punctuation dropped and spaces turned to hyphens.
anchors() {
    prose "$1" | sed -n -e 's/^#\{1,\} \{1,\}//p' |
        tr '[:upper:]' '[:lower:]' |
        sed -e 's/[^a-z0-9 _-]//g' -e 's/ /-/g'
}

# is_hugo FILE says whether FILE is a page of the documentation site.
is_hugo() {
    ${all_hugo} && return 0
    case "$1" in
    "${HUGO_CONTENT}"/* | ./"${HUGO_CONTENT}"/*) return 0 ;;
    esac
    return 1
}

# page_file BASE prints the file of the page a relref names, given the path
# of the page without its anchor: the file itself, the file with .md, or the
# index of a section. It prints nothing when there is no such page.
page_file() {
    local candidate
    for candidate in "$1" "$1.md" "$1/_index.md" "$1/index.md"; do
        if [ -f "${candidate}" ]; then
            echo "${candidate}"
            return
        fi
    done
}

failures=0
checked=0

fail() {
    echo "FAIL: $*" >&2
    failures=$((failures + 1))
}

# check_anchor FILE LINK TARGET ANCHOR fails when TARGET is a file without the
# heading ANCHOR.
check_anchor() {
    if [ -n "$4" ] && [ -f "$3" ] && ! grep -q -x -F -e "$4" <<<"$(anchors "$3")"; then
        fail "$1 links to $2, and $3 has no heading '$4'"
    fi
}

for file in "$@"; do
    dir=$(dirname "${file}")

    # Plain links: [text](target).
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
            if is_hugo "${file}"; then
                fail "${file} links to ${link}: a page of the site is a directory, so link to another page with {{< relref \"${path}\" >}}"
                continue
            fi
            target=${dir}/${path}
            if [ ! -e "${target}" ]; then
                fail "${file} links to ${link}, and there is no ${target}"
                continue
            fi
        fi
        check_anchor "${file}" "${link}" "${target}" "${anchor}"
    done < <(prose "${file}" | grep -o -E '\]\([^) ]+\)' | sed -e 's/^](//' -e 's/)$//' || true)

    # Hugo links: {{< relref "target" >}}. A target that starts with "/" is
    # from the root of the site's content, and any other is beside the page.
    while IFS= read -r link; do
        checked=$((checked + 1))
        path=${link%%#*}
        anchor=
        case "${link}" in
        *'#'*) anchor=${link#*#} ;;
        esac
        case "${path}" in
        /*) base=${HUGO_CONTENT}${path} ;;
        *) base=${dir}/${path} ;;
        esac
        target=$(page_file "${base%/}")
        if [ -z "${target}" ]; then
            fail "${file} has a relref to ${link}, and there is no such page at ${base%/}"
            continue
        fi
        check_anchor "${file}" "${link}" "${target}" "${anchor}"
    done < <(prose "${file}" | grep -o -E '\{\{[<%] *relref +"[^"]+" *[>%]\}\}' | sed -E -e 's/^[^"]*"//' -e 's/".*$//' || true)
done

if [ "${failures}" -ne 0 ]; then
    echo "${failures} of ${checked} links are broken" >&2
    exit 1
fi
echo "OK: ${checked} links between Markdown files resolve"
