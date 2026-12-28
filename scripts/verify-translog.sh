#!/bin/sh
# Test-only writer for the dedicated Linux lab. No package installation.
set -eu
test "${DRE_REMOTE_LAB:-}" = 1
test "$(id -u)" != 0
test "$(uname -s)" = Linux
test "$#" -eq 1 || test "$#" -eq 2
umask 077
: "${DRE_ES_JARS:?directory of pinned test JARs}"
t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
trap 'exit 1' INT TERM
mkdir "$t/classes" "$t/jars"
while read -r digest name;do
    cp -- "$DRE_ES_JARS/$name" "$t/jars/$name"
done < test/translog-jars.sha256
manifest="$PWD/test/translog-jars.sha256"
(cd "$t/jars";sha256sum --check --quiet "$manifest")
cp=$(printf "%s:" "$t/jars"/*.jar)
java -Djava.io.tmpdir="$t" -m jdk.compiler/com.sun.tools.javac.Main -encoding UTF-8 -cp "${cp%:}" -d "$t/classes" test/TranslogFixtures.java
java -ea -Djava.io.tmpdir="$t" -cp "$t/classes:${cp%:}" org.elasticsearch.index.translog.TranslogFixtures "$t/samples"
bin="$1"
shift
python3 test/translogs.py "$bin" "$t/samples" "$@"
