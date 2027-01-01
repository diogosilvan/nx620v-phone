#!/bin/bash
# Packs mdd-phone with the files here, for OpenWrt on the Intelbras GX3000.
# Usage: build.sh VERSION BIN_DIR APK OUTPUT_DIR LICENSE_DIR. Needs fakeroot, aarch64-linux-gnu-strip and
# apk-tools 3 (APK is its program). LICENSE_DIR has the texts from the package nx620v-all.
set -euo pipefail
src=$(cd "$(dirname "$0")" && pwd); ver=$1-r1; bin=$2; apk=$3; out=$4; lic=$5; export src bin apk out lic ver
fakeroot bash -euo pipefail -c '
t=$(mktemp -d); trap "rm -rf $t" EXIT
cp -r "$src/files/." $t/; mkdir -p $t/usr/bin
install -m755 "$bin/mdd-phone" $t/usr/bin/
aarch64-linux-gnu-strip $t/usr/bin/mdd-phone # the C library brings debug data
for p in mdd-sip mdd-vowifi mdd-aka-at; do ln -s mdd-phone $t/usr/bin/$p; done
mkdir -p $t/usr/share/doc/gx3000-vowifi; cp -r "$lic"/. $t/usr/share/doc/gx3000-vowifi/; find $t/usr/share/doc/gx3000-vowifi -name "*LICENSE*.txt" -exec gzip -9n {} +
find $t -type d -exec chmod 755 {} +; find $t -type f ! -path "*/usr/bin/*" -exec chmod 644 {} +
chmod 755 $t/etc/init.d/vowifi $t/usr/libexec/vowifi/vowifi-phone; chown -R 0:0 $t
chmod 755 "$src"/scripts/*
SOURCE_DATE_EPOCH=0 "$apk" mkpkg --info name:gx3000-vowifi --info version:$ver --info arch:aarch64_cortex-a53 \
 --info "description:Wi-Fi calling as a SIP extension, with a LuCI page (Intelbras GX3000)" --info "license:AGPL-3.0-only" \
 --info "origin:gx3000-vowifi" --info "url:https://github.com/diogosilvan/nx620v-phone" \
 --info "depends:curl jsonfilter uqmi luci-base ucode-mod-uci ucode-mod-ubus ucode-mod-fs rpcd-mod-ucode" \
 --script post-install:"$src/scripts/post-install" --script post-upgrade:"$src/scripts/post-install" --script pre-deinstall:"$src/scripts/pre-deinstall" \
 --files $t --output "$out/gx3000-vowifi-$ver.apk"'
ls -l "$out"
