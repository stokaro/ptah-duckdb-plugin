#!/bin/sh
# Download the official DuckDB 2.0 extension artifacts for one CI platform
# and expose the exact local paths and checksums to the integration tests.
set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: $0 <duckdb-platform> <github-env-file>" >&2
	exit 2
fi

platform=$1
environment_file=$2
case "$platform" in
	linux_amd64|linux_arm64|osx_amd64|osx_arm64|windows_amd64_mingw) ;;
	*)
		echo "unsupported DuckDB extension platform: $platform" >&2
		exit 2
		;;
esac

directory=${RUNNER_TEMP:?}/ptah-duckdb-extension-tests-$platform
mkdir -p "$directory"

for extension in fts vss; do
	archive=$directory/$extension.duckdb_extension.gz
	artifact=$directory/$extension.duckdb_extension
	curl --fail --location --silent --show-error \
		--output "$archive" \
		"https://extensions.duckdb.org/v2.0.0/$platform/$extension.duckdb_extension.gz"
	gzip -dc "$archive" >"$artifact"
done

checksum() {
	# GNU sha256sum prefixes its entire output with a backslash when an MSYS
	# path needs escaping. That backslash then becomes part of the first awk
	# field and produces an invalid policy checksum on Windows. Node is already
	# required below and returns only the digest on every runner.
	node -e '
const crypto = require("node:crypto");
const fs = require("node:fs");
process.stdout.write(crypto.createHash("sha256").update(fs.readFileSync(process.argv[1])).digest("hex"));
' "$1"
}

fts=$directory/fts.duckdb_extension
vss=$directory/vss.duckdb_extension
fts_checksum=$(checksum "$fts")
vss_checksum=$(checksum "$vss")
configuration=$(node -e '
const [fts, ftsChecksum, vss, vssChecksum] = process.argv.slice(1);
process.stdout.write(JSON.stringify([
  {name: "fts", path: fts, sha256: ftsChecksum},
  {name: "vss", path: vss, sha256: vssChecksum},
]));
' "$fts" "$fts_checksum" "$vss" "$vss_checksum")
printf 'PTAH_DUCKDB_TRUSTED_EXTENSIONS=%s\n' "$configuration" >>"$environment_file"
