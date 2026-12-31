#!/bin/sh
# Builds the plugin's .deb in containers; the same commit gives the same bytes.
#   ./build.sh
# BUILD_HOST=user@host builds there over SSH; BUILD_WRAP goes before docker.
# Writes dist/vm-import-VERSION-1+mos-plugin_amd64.deb and its .md5 (Unraid machines are x86).
set -eu
cd "$(dirname "$0")"
node=node:22-bookworm-slim@sha256:c88745c2d38bc82ba20d2bdfdb18423b1d2b8968dbcfc6dbae140044ed14b31e
golang=golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
limits="--memory=1500m --memory-swap=1500m"
# MOS reinstalls a plugin at boot only from a folder named by three numbers, and that
# name is the release tag: tag the release exactly as the version here.
version=$(sed -n "s/^ *version: '\([0-9]*\.[0-9]*\.[0-9]*\)',$/\1/p" page/plugin.config.js)
[ -n "$version" ] || { echo "page/plugin.config.js needs a version N.N.N" >&2; exit 1; }
epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
mkdir -p dist
tmp=$(mktemp -d dist/build.XXXXXX)
trap 'rm -rf "$tmp"' EXIT

on() { # a command, here or on the build host
	if [ -n "${BUILD_HOST:-}" ]; then ssh "$BUILD_HOST" "${BUILD_WRAP:-} $1"; else sh -c "${BUILD_WRAP:-} $1"; fi
}

tar -c plugins/vm-import.json page/package.json page/package-lock.json page/plugin.config.js page/vite.config.js page/index.html page/src --transform='s,^images/vm-import\.png$,page/public/icon.png,' images/vm-import.png |
	on "docker run --rm -i $limits $node sh -euc 'mkdir /w; cd /w; tar x; cd page; npm ci --no-audit --no-fund >&2; npm run build >&2; tar c dist'" >"$tmp/page.tar"

arch=amd64
deb=vm-import-$version-1+mos-plugin_$arch.deb
tar -c LICENSE go.mod main.go internal -C "$tmp" page.tar |
	on "docker run --rm -i $limits -e V=$version -e E=$epoch -e D=$deb -e A=$arch $golang sh -euc 'mkdir /w; cd /w; tar x
			mkdir -p root/DEBIAN root/usr/bin/plugins root/usr/share/doc/mos-vm-import root/var/www/mos-plugins
			CGO_ENABLED=0 GOARCH=\$A go build -p 2 -trimpath -buildvcs=false -ldflags=\"-s -w -buildid=\" -o root/usr/bin/plugins/mos-vm-import . >&2
			tar -xf page.tar; cp -R dist/vm-import root/var/www/mos-plugins/
			cp LICENSE root/usr/share/doc/mos-vm-import/copyright
			printf \"%s\\n\" \"Package: mos-vm-import-plugin\" \"Version: \$V-1+mos-plugin\" \"Architecture: \$A\" \"Maintainer: luuvasara <dev@localhost>\" \"Description: Imports Unraid virtual machine definitions into MOS\" >root/DEBIAN/control
			find root -type d -exec chmod 755 {} +
			find root -type f -exec chmod 644 {} +
			chmod 755 root/usr/bin/plugins/mos-vm-import
			find root -exec touch -h -d @\$E {} +
			SOURCE_DATE_EPOCH=\$E DPKG_DEB_THREADS_MAX=1 dpkg-deb --root-owner-group -Zxz --build root \$D >&2
			cat \$D'" >"dist/$deb"
(cd dist && md5sum "$deb" | awk '{print $1}' >"$deb.md5" && sha256sum "$deb")
