#!/bin/bash
# Stage, build and read back the native package. No installation or signing.
set -euo pipefail
umask 022
here=$(cd "$(dirname "$0")" && pwd)
version=${DOWNPLUS_VERSION:?Run task package}
arch=${DOWNPLUS_ARCH:?Run task package}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-dev\.[0-9]+)?$ ]] || exit 2
[[ $arch == amd64 || $arch == arm64 ]] || exit 2
case $(uname -s) in
    Linux) system=linux; ext=deb ;;
    Darwin) system=darwin; ext=pkg ;;
    *) exit 2 ;;
esac
base="$here/../bin/v$version"
bin="$base/$system-$arch/native"
out="$base/packages/native"
name="DownPlus-$version-$system-$arch.$ext"
mkdir -p "$out"
work=$(mktemp -d "$out/.downplus.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
root="$work/root"
python3 -B "$here/unix_layout.py" "$system" "$version" "$arch" "$bin" "$root"
if [[ $system == linux ]]; then
    dpkg-deb --root-owner-group -Zxz --build "$root" "$work/$name"
    dpkg-deb --info "$work/$name"
    dpkg-deb --raw-extract "$work/$name" "$work/readback"
    diff -r "$root" "$work/readback"
    (cd "$work" && sha256sum "$name" >"$name.sha256" && sha256sum -c "$name.sha256")
else
    id=com.downplus.desktop
    app=DownPlus.app
    if [[ $version == *-dev.* ]]; then
        id+=.dev
        app=DownPlusDev/DownPlus.app
    fi
    plutil -lint "$root/$app/Contents/Info.plist"
    pkgbuild --analyze --root "$root" "$work/components.plist"
    /usr/libexec/PlistBuddy -c 'Set :0:BundleIsRelocatable false' "$work/components.plist"
    pkgbuild --root "$root" --component-plist "$work/components.plist" \
        --identifier "$id.pkg" --install-location /Applications \
        --version "${version%%-*}" "$work/$name"
    pkgutil --expand-full "$work/$name" "$work/readback"
    diff -r "$root/$app" "$work/readback/Payload/$app"
    (cd "$work" && shasum -a 256 "$name" >"$name.sha256" && shasum -a 256 -c "$name.sha256")
fi
mv "$work/$name" "$work/$name.sha256" "$out/"
