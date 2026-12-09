#!/usr/bin/env bash
# Extract the pinned PostgreSQL distribution into the requested directory.
set -euo pipefail

requested=${1:?expected a PostgreSQL version}
directory=${2:?expected an installation directory}

# Use the same Linux distribution as embedded-postgres.
case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64v8 ;;
*)
	echo "Unsupported PostgreSQL architecture: $(uname -m)" >&2
	exit 1
	;;
esac
case "$requested/$arch" in
# Match the PostgreSQL release in the disconnect test's container fixture.
13.21/amd64)
	version=13.21.0
	sha=cd68addd36ba9cdfb6bba7dbd890f9316afcfbeceb5dfd57f2f770ac675196c5
	;;
13.21/arm64v8)
	version=13.21.0
	sha=91e1994bf126c88f925038542d31290dec32863e302c87b45ccaab3c5ddc9e23
	;;
13/amd64)
	version=13.23.0
	sha=0713b8a6dbe13440718ea789eefca6ae562b004bc0541d9c21d20300529c1db2
	;;
13/arm64v8)
	version=13.23.0
	sha=c863ddbc500987921b55e745e323044dd5e76e346b7f7d37b153cf32d83a3cf2
	;;
17/amd64)
	version=17.12.0
	sha=7a8951dc117490f2d4161600836c8b1055306aff86e0a472aad55457651e5cbd
	;;
17/arm64v8)
	version=17.12.0
	sha=b1b880df7027b711852b6fb64d8ceb4d149e1d02bc5fc7665b6af881c64d0fdc
	;;
*)
	echo "Unsupported PostgreSQL version: $requested" >&2
	exit 1
	;;
esac

mkdir -p "$directory"
artifact="embedded-postgres-binaries-linux-$arch"
jar="$directory/postgres.jar"
curl --fail --silent --show-error --location --retry 3 \
	"https://repo.maven.apache.org/maven2/io/zonky/test/postgres/$artifact/$version/$artifact-$version.jar" -o "$jar"
echo "$sha  $jar" | sha256sum --check
unzip -p "$jar" 'postgres-linux-*.txz' | tar -xJ -C "$directory"
