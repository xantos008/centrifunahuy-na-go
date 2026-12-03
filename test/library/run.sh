#!/usr/bin/env bash
# Tests the production Centrifuge fork in the isolated Compose stack. Writes
# /out/library.json (go test -json) and /out/version.txt (upstream base identity).
set -euo pipefail

mod=github.com/centrifugal/centrifuge
info=/hostmod/cache/download/$mod/@v/$LIBRARY_VERSION.info

# The module cache records the commit the pseudo-version was fetched from.
grep -q "\"Hash\":\"$LIBRARY_COMMIT\"" "$info" || {
	echo "centrifuge $LIBRARY_VERSION: $info does not name commit $LIBRARY_COMMIT" >&2
	exit 1
}
# make library-test checks the original module checksum against the baseline.
# Copy the fork to a writable directory for tests that create temporary files.
rm -rf /work && mkdir /work && cp -R /fork /work/centrifuge && chmod -R u+w /work/centrifuge
cd /work/centrifuge

{
	echo "source third_party/centrifuge"
	echo "upstream module $mod $LIBRARY_VERSION"
	echo "upstream commit $LIBRARY_COMMIT"
	echo "upstream ziphash $(cat "/hostmod/cache/download/$mod/@v/$LIBRARY_VERSION.ziphash")"
	go version
} | tee /out/version.txt

# DragonflyDB subtests (df_*, dragonfly_*) are excluded (decision D2-3): no DragonflyDB runs.
run() { go test -count=1 -race -tags integration -parallel 2 -timeout 45m -json -skip '/(df_|dragonfly)' "$@" >> /out/library.json || true; }
: > /out/library.json
package_list=$(go list ./...)
mapfile -t packages < <(printf '%s\n' "$package_list" | grep -v /_examples/ | grep -vx "$mod")
run "${packages[@]}"

# The root package runs in $shards processes (top-level tests, fuzz seeds and
# examples dealt round-robin in source order): in one -race process its memory
# grew to 6.6 GB. Four shards also produced a killed test process in the
# isolated container. Smaller shards and fewer parallel tests bound memory.
shards=12
listed=$(go test -tags integration -list '.*' .)
mapfile -t names < <(printf '%s\n' "$listed" | grep -E '^(Test|Fuzz|Example)')
if (( ${#names[@]} < shards )); then
	echo "expected at least $shards root-package tests" >&2
	exit 1
fi
for ((i = 0; i < shards; i++)); do
	sel=()
	for ((j = i; j < ${#names[@]}; j += shards)); do sel+=("${names[j]}"); done
	run -run "^($(IFS='|'; echo "${sel[*]}"))\$" .
done
echo "done: /out/library.json (${#names[@]} root-package tests in $shards shards)"
