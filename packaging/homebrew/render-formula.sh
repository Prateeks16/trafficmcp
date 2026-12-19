#!/bin/sh
set -eu
export LC_ALL=C

if [ "$#" -ne 3 ]; then
    printf 'Usage: sh %s vMAJOR.MINOR.PATCH COMMIT OUTPUT\n' "$0" >&2
    exit 1
fi

# Check the whole argument before matching the version on a single line.
case $1 in
    *[!v0-9.]*) tag= ;;
    *) tag=$1 ;;
esac
if ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
    printf '%s\n' 'Expected a release tag in the form vMAJOR.MINOR.PATCH.' >&2
    exit 1
fi

case $2 in
    *[!0-9a-f]*) commit= ;;
    *) commit=$2 ;;
esac
if [ "${#commit}" -ne 40 ]; then
    printf '%s\n' 'Expected a full 40-character lowercase Git commit ID.' >&2
    exit 1
fi

sed -e "s/@TAG@/$tag/g" -e "s/@COMMIT@/$commit/g" "$(dirname "$0")/trafficmcp.rb.in" > "$3"
