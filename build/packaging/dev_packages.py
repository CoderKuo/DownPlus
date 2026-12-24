"""Package the versioned, prebuilt development binaries without installing anything.

Python 3.10+, Go and GNU ar. The desktop is the tested Windows low-memory
build, not any legacy EXE in build/bin. macOS output is an app ZIP, not a PKG.
"""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import stat
import subprocess
import tarfile
import tempfile
import zipfile

from unix_layout import HERE, PROGRAMS, layout

ROOT = HERE.parents[1]
VERSION = json.loads((ROOT / 'frontend/package.json').read_text('utf-8'))['version']
if not re.fullmatch(r'\d+\.\d+\.\d+-dev\.\d+', VERSION):
    raise ValueError('Expected a development version')
BASE = ROOT / 'build/bin' / ('v' + VERSION)
OUT = BASE / 'packages'
PREFIX = 'DownPlus-' + VERSION + '-'
GOENV = dict(os.environ, GOTOOLCHAIN='go1.26.3', GOPROXY='off', GOSUMDB='sum.golang.org', GOWORK='off')


def require(ok, message):
    if not ok:
        raise ValueError(message)


def source(path):
    require(path.is_file() and path.resolve() == path and path.stat().st_size > 0, f'Bad input: {path}')
    return path.read_bytes()


def programs(platform):
    result = {}
    for name, cmd in zip(PROGRAMS, ('desktop', 'daemon', 'cli'), strict=True):
        filename = name
        if platform.startswith('windows-'):
            filename += '-Optimized.exe' if cmd == 'desktop' else '.exe'
        path = BASE / platform / filename
        data = source(path)
        meta = json.loads(subprocess.check_output(['go', 'version', '-m', '-json', path], cwd=ROOT, env=GOENV))
        flags = {s['Key']: s['Value'] for s in meta['Settings']}
        require(meta['Path'] == 'downplus/cmd/' + cmd and flags['GOOS'] + '-' + flags['GOARCH'] == platform
                and flags.get('-trimpath') == 'true', f'Incorrect binary: {path}')
        if cmd == 'desktop':
            require('production' in flags.get('-tags', '').split(','), 'Not a production frontend')
            dist = ROOT / 'frontend/dist'
            html = source(dist / 'index.html')
            assets = re.findall(rb'(?:src|href)="/?(assets/[\w.-]+)"', html)
            require(source(dist / 'downplus.svg') == source(ROOT / 'internal/brand/downplus.svg') and
                    source(dist / 'downplus.svg') in data, 'Rebuild the desktop with the current icon')
            require(html in data and assets and all(source(dist / a.decode()) in data for a in assets),
                    'Rebuild the desktop with current embedded assets')
        if cmd == 'daemon':
            require(source(ROOT / 'internal/brand/downplus.svg') in data, 'Stale Web console icon')
            require(all(source(ROOT / 'internal/control/web' / f) in data
                        for f in ('index.html', 'app.css', 'app.js', 'client.js')), 'Stale Web console')
        result[name] = data
    return result


def extension():
    root = ROOT / 'integrations/browser'
    files = {f: (source(root / f), 0o644) for f in ('manifest.json', 'worker.js', 'browser-api.js', 'confirm.html', 'confirm.css', 'confirm.js',
                                                   'resources.html', 'resources.css', 'resources.js', 'icon-16.png', 'icon-32.png', 'icon-48.png', 'icon-128.png')}
    m = json.loads(files['manifest.json'][0])
    require(m['version'] == VERSION.split('-')[0] and m['manifest_version'] == 3 and
            m['background']['service_worker'] == 'worker.js' and m['host_permissions'] == ['http://127.0.0.1/*'],
            'Review extension manifest')
    return files


def archive_zip(dest, files, check):
    if not check:
        with zipfile.ZipFile(dest, 'x') as z:
            for name, (data, mode) in files.items():
                info = zipfile.ZipInfo(name)
                info.create_system = 3
                info.external_attr = (stat.S_IFREG | mode) << 16
                z.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED)
    with zipfile.ZipFile(dest) as z:
        require(sorted(z.namelist()) == sorted(files), 'Unexpected ZIP entries')
        for info in z.infolist():
            data, mode = files[info.filename]
            require(info.external_attr >> 16 == stat.S_IFREG | mode and info.file_size == len(data)
                    and z.read(info) == data, f'Wrong mode or contents: {info.filename}')


def tar_xz(files):
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode='w:xz', format=tarfile.USTAR_FORMAT, preset=4) as tar:
        dirs = {str(p) for name in files for p in PurePosixPath(name).parents}
        for name in sorted(dirs):
            info = tarfile.TarInfo(name)
            info.type, info.mode = tarfile.DIRTYPE, 0o755
            tar.addfile(info)
        for name, (data, mode) in files.items():
            info = tarfile.TarInfo('./' + name)
            info.mode, info.size = mode, len(data)
            tar.addfile(info, io.BytesIO(data))
    return buf.getvalue()


def archive_deb(dest, files, check):
    groups = {'control.tar.xz': {'control': files['DEBIAN/control']},
              'data.tar.xz': {k: v for k, v in files.items() if not k.startswith('DEBIAN/')}}
    members = ['debian-binary', *groups]
    if not check:
        (dest.parent / 'debian-binary').write_bytes(b'2.0\n')
        for name, entries in groups.items():
            (dest.parent / name).write_bytes(tar_xz(entries))
        subprocess.run(['ar', 'rcD', dest.name, *members], cwd=dest.parent, check=True)

    # MinGW ar p translates LF into CRLF, including in the xz byte stream.
    # Read the three short-name System V members directly, without extraction.
    stream = io.BytesIO(dest.read_bytes())
    require(stream.read(8) == b'!<arch>\n', 'Bad Debian magic')

    def member(name):
        header = stream.read(60)
        require(len(header) == 60 and header[58:] == b'`\n' and
                header[:16].rstrip().removesuffix(b'/') == name.encode(), f'Bad ar header for {name}')
        size = int(header[48:58])
        require(0 < size <= 100 << 20, 'Bad ar member size')
        value = stream.read(size)
        require(len(value) == size and (size % 2 == 0 or stream.read(1) == b'\n'), 'Truncated ar member')
        return value

    require(member('debian-binary') == b'2.0\n', 'Bad Debian format version')
    for name, group in groups.items():
        with tarfile.open(fileobj=io.BytesIO(member(name)), mode='r:xz') as tar:
            paths = {str(p) for f in group for p in PurePosixPath(f).parents}
            seen = set()
            for info in tar:
                key = info.name.removeprefix('./')
                require(info.uid == info.gid == 0 and key not in seen, 'Invalid owner or duplicate entry')
                seen.add(key)
                if info.isdir():
                    require(info.mode == 0o755 and key in paths, 'Unexpected directory')
                    continue
                data, mode = group[key]
                require(info.isfile() and info.mode == mode and info.size == len(data) and
                        tar.extractfile(info).read() == data, f'Incorrect Debian payload: {key}')
            require(seen == paths | set(group), 'Incomplete package')
    require(not stream.read(1), 'Unexpected ar member')


def checksum(path):
    return hashlib.sha256(source(path)).hexdigest() + '  ' + path.name


def verify(path):
    record = checksum(path)
    require(source(path.with_name(path.name + '.sha256')).decode('ascii').strip() == record, 'SHA-256 mismatch')
    print(f'{path.stat().st_size / 2**20:.2f} MiB  {record}')
    return record


def package(suffix, files, check):
    dest = OUT / (PREFIX + suffix)
    writer = archive_deb if suffix.endswith('.deb') else archive_zip
    if check:
        record = verify(dest)
        writer(dest, files, True)
        return record
    with tempfile.TemporaryDirectory(prefix='archive-', dir=OUT) as temp:
        path = Path(temp) / dest.name
        writer(path, files, False)
        record = checksum(path)
        sidecar = dest.with_name(dest.name + '.sha256')
        # Repeating a build can only reuse an identical pair, never replace one.
        if not dest.exists() and not sidecar.exists():
            with dest.open('xb') as out, path.open('rb') as src:
                shutil.copyfileobj(src, out)
            with sidecar.open('x', encoding='ascii', newline='\n') as out:
                out.write(record + '\n')
        require(verify(dest) == record, 'Existing artifact differs; use a new version')
        return record


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true', help='only read and compare the finished archives')
    scope = parser.add_mutually_exclusive_group()
    scope.add_argument('--windows-zip', action='store_true',
                       help='only package the standalone Windows ZIP and its .sha256')
    scope.add_argument('--browser-zip', action='store_true',
                       help='only package the MV3 extension and its .sha256')
    args = parser.parse_args()
    check = args.check
    require(OUT.resolve() == OUT, 'Expected local output directory')
    if not check:
        OUT.mkdir(exist_ok=True)
    if args.browser_zip:
        package('browser-mv3.zip', extension(), check)
        return  # Do not write a partial cross-platform SHA256SUMS.
    records = []
    platforms = ('windows-amd64',) if args.windows_zip else ('linux-amd64', 'darwin-arm64', 'windows-amd64')
    for platform in platforms:
        system, arch = platform.split('-')
        bins = programs(platform)
        if system == 'windows':
            files = {key + '.exe': (value, 0o755) for key, value in bins.items()}
            suffix = platform + '-optimized.zip'
        else:
            files = layout(system, VERSION, arch, bins)
            suffix = platform + ('.deb' if system == 'linux' else '.zip')
        records.append(package(suffix, files, check))
        del bins, files
    if args.windows_zip:
        return  # Do not create a partial manifest or touch other release artifacts.
    records.append(package('browser-mv3.zip', extension(), check))
    for suffix in ('windows-amd64-optimized.msi', 'windows-amd64.msi'):
        path = OUT / (PREFIX + suffix)
        if path.exists():
            records.append(verify(path))
    manifest = OUT / 'SHA256SUMS'
    expected = ('\n'.join(sorted(records)) + '\n').encode('ascii')
    if not check and not manifest.exists():
        with manifest.open('xb') as out:
            out.write(expected)
    require(source(manifest) == expected, 'Package list mismatch')
    print(f'Verified {len(records)} artifacts and SHA256SUMS')


if __name__ == '__main__':
    main()
