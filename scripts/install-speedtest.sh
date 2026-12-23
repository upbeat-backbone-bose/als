#!/bin/sh
# Installs the Ookla Speedtest CLI.
#
# The tarball is verified against a per-architecture SHA256 pinned below
# before it is unpacked: HTTPS protects the transfer, not the artefact, and
# this binary runs as root inside the image. Bumping OOKLA_VERSION requires
# adding the new hashes here (see docs/dependency-audit.md for the periodic
# check); an unknown version/arch pair is refused rather than downloaded
# unverified.
set -eu

OOKLA_VERSION="${OOKLA_VERSION:-1.2.0}"
TMP="${TMPDIR:-/tmp}"

checksum_for() {
    # checksum_for <version> <arch>
    case "$1/$2" in
        1.2.0/x86_64)  echo "5690596c54ff9bed63fa3732f818a05dbc2db19ad36ed68f21ca5f64d5cfeeb7" ;;
        1.2.0/aarch64) echo "3953d231da3783e2bf8904b6dd72767c5c6e533e163d3742fd0437affa431bd3" ;;
        *) return 1 ;;
    esac
}

arch="$(uname -m)"
if ! want="$(checksum_for "$OOKLA_VERSION" "$arch")"; then
    echo "install-speedtest: no pinned checksum for ${OOKLA_VERSION} on ${arch}" >&2
    exit 1
fi

url="https://install.speedtest.net/app/cli/ookla-speedtest-${OOKLA_VERSION}-linux-${arch}.tgz"
tgz="${TMP}/speedtest.tgz"
sha="${TMP}/speedtest.sha256"

wget -O "$tgz" "$url"
printf '%s  %s\n' "$want" "$tgz" > "$sha"
if ! sha256sum -c "$sha"; then
    echo "install-speedtest: checksum mismatch for ${url}" >&2
    rm -f "$tgz" "$sha"
    exit 1
fi
rm -f "$sha"

tar zxf "$tgz" -C "$TMP"
mv "${TMP}/speedtest" /usr/local/bin/speedtest
rm -f "$tgz" "${TMP}/speedtest.md" "${TMP}/speedtest.5"
