#!/usr/bin/env bash
# Extract the pinned PostgreSQL distribution into the requested directory.
set -euo pipefail

requested=${1:?expected a PostgreSQL version}
directory=${2:?expected an installation directory}

case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64v8 ;;
*)
	echo "Unsupported PostgreSQL architecture: $(uname -m)" >&2
	exit 1
	;;
esac
mkdir -p "$directory"
# Use PGDG's optimized server build on the uncached PG17 job's Ubuntu runner.
if [[ "$requested/$arch" == 17/amd64 && "${PG17_TEST_COUNT:-}" == 1 ]] && grep -qx 'VERSION_CODENAME=jammy' /etc/os-release; then
	file=postgresql-17_17.12-1.pgdg22.04+1_amd64.deb
	curl -fsSL --retry 3 "https://apt-archive.postgresql.org/pub/repos/apt/pool/main/p/postgresql-17/$file" -o "$directory/$file"
	echo "7a0711320e9df05e59ae4b5ba125a93feea231194cfd1faab559eefb557b7ef3  $directory/$file" | sha256sum --check
	dpkg-deb -x "$directory/$file" "$directory"
	mkdir -p "$directory/bin"
	for tool in initdb pg_ctl postgres; do
		ln -sf "../usr/lib/postgresql/17/bin/$tool" "$directory/bin/$tool"
	done
	exit 0
fi

# Use the same Linux distribution as embedded-postgres on other runners.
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

artifact="embedded-postgres-binaries-linux-$arch"
jar="$directory/postgres.jar"
curl --fail --silent --show-error --location --retry 3 \
	"https://repo.maven.apache.org/maven2/io/zonky/test/postgres/$artifact/$version/$artifact-$version.jar" -o "$jar"
echo "$sha  $jar" | sha256sum --check
unzip -p "$jar" 'postgres-linux-*.txz' | tar -xJ -C "$directory"
