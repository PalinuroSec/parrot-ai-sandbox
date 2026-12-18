#!/bin/sh
# Produce self-contained Linux plugin directories. Never install into a harness.
set -eu
test "$#" -eq 1 || { echo 'Usage: sh package-plugins.sh NEW_OUTPUT_DIRECTORY' >&2; exit 2; }
out=$(realpath -m -- "$1")
cd "$(dirname "$0")"
mkdir -- "$out"
cp -R plugins .claude-plugin .agents "$out/"
CGO_ENABLED=0 GOOS=linux GOPROXY=off GOTOOLCHAIN=local go build -trimpath -o "$out/parrot-sandbox" .
for plugin in "$out"/plugins/*; do
    mkdir "$plugin/bin"
    cp "$out/parrot-sandbox" "$plugin/bin/"
done
