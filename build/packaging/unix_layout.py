"""Shared file list for native pkgbuild/dpkg-deb and offline dev archives."""
from pathlib import Path
import argparse
import plistlib
import re

HERE = Path(__file__).resolve().parent
PROGRAMS = ('DownPlus', 'downplus-daemon', 'downplus-cli')


def layout(system, version, arch, binaries):
    if not re.fullmatch(r'\d+\.\d+\.\d+(?:-dev\.\d+)?', version) or arch not in ('amd64', 'arm64'):
        raise ValueError('Unsupported package version or architecture')
    dev = '-dev.' in version
    if system == 'linux':
        package = 'downplus-dev' if dev else 'downplus'
        control = (f'Package: {package}\nVersion: {version.replace("-", "~", 1)}\n'
                   f'Section: net\nPriority: optional\nArchitecture: {arch}\n'
                   'Maintainer: DownPlus Developers <build@downplus.invalid>\n'
                   'Depends: libc6, libgtk-4-1, libwebkitgtk-6.0-4, libx11-6, xdg-utils\n'
                   'Description: DownPlus download manager\n'
                   ' Desktop client, command-line interface and on-demand daemon.\n')
        desktop = (HERE / 'DownPlus.desktop').read_text('utf-8')
        if dev:
            desktop = desktop.replace('/usr/bin/downplus', '/usr/lib/downplus-dev/DownPlus')
            desktop = desktop.replace('Name=DownPlus\n', 'Name=DownPlus Dev\n')
        entry = 'DownPlusDev' if dev else 'DownPlus'
        desktop = desktop.replace('Icon=DownPlus\n', f'Icon={entry}\n')
        files = {'DEBIAN/control': (control.encode(), 0o644),
                 f'usr/share/applications/{entry}.desktop': (desktop.encode(), 0o644)}
        mark = HERE.parents[1] / 'internal/brand/downplus.svg'
        files[f'usr/share/icons/hicolor/scalable/apps/{entry}.svg'] = (mark.read_bytes(), 0o644)
        for name in PROGRAMS:
            dest = 'usr/lib/downplus-dev/' + name if dev else 'usr/bin/' + name.lower()
            files[dest] = (binaries[name], 0o755)
        return files
    if system != 'darwin':
        raise ValueError('Expected Linux or macOS')
    info = plistlib.loads((HERE / 'Info.plist').read_bytes())
    numeric = version.split('-')[0]
    info.update(CFBundleShortVersionString=numeric, CFBundleVersion=numeric, DownPlusVersion=version)
    if dev:
        info.update(CFBundleIdentifier='com.downplus.desktop.dev', CFBundleDisplayName='DownPlus Dev',
                    CFBundleName='DownPlus Dev')
        info['CFBundleURLTypes'][0]['CFBundleURLName'] = 'com.downplus.desktop.dev.link'
    if info['CFBundleExecutable'] != PROGRAMS[0] or info['CFBundlePackageType'] != 'APPL':
        raise ValueError('Bundle executable mismatch')
    # Keep the bundle basename required by the opt-in association handler, but
    # never install a development copy on top of /Applications/DownPlus.app.
    base = ('DownPlusDev/' if dev else '') + 'DownPlus.app/Contents/'
    files = {base + 'MacOS/' + name: (binaries[name], 0o755) for name in PROGRAMS}
    files[base + 'Info.plist'] = (plistlib.dumps(info), 0o644)
    files[base + 'Resources/DownPlus.icns'] = ((HERE / 'DownPlus.icns').read_bytes(), 0o644)
    uninstaller = (HERE / 'uninstall-macos.command').read_text('utf-8').encode()
    files[base + 'Resources/Uninstall DownPlus.command'] = (uninstaller, 0o755)
    return files


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description='Stage in a new package root only')
    parser.add_argument('system', choices=['linux', 'darwin'])
    parser.add_argument('version')
    parser.add_argument('arch')
    parser.add_argument('bin', type=Path)
    parser.add_argument('root', type=Path)
    args = parser.parse_args()
    inputs = {name: (args.bin / name).read_bytes() for name in PROGRAMS}
    entries = layout(args.system, args.version, args.arch, inputs)
    args.root.mkdir()
    for member, (content, mode) in entries.items():
        path = args.root / member
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open('xb') as dst:
            dst.write(content)
        path.chmod(mode)
