"""Build the Windows desktop with a version-checked WebView2 memory hint.

Wails 3.1 does not expose the WebView2 controller. Apply the small compatibility
hook to a disposable copy of the module, never to the Go cache or go.mod.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
WAILS = 'github.com/wailsapp/wails/v3'
CHROMIUM_SHA = '888e9594492b0cb9655bdb3d206d8504943ab3546a6dd6ca4dbe2a2b6140d431'


def build(arch, native=False):
    target = 'DownPlus.exe' if native else 'DownPlus-Optimized.exe'
    env = dict(os.environ, GOOS='windows', GOARCH=arch, CGO_ENABLED='0', GOWORK='off',
               GOTOOLCHAIN='go1.26.3', GOSUMDB='sum.golang.org', GOPROXY='off')

    def go(*args):
        return subprocess.check_output(['go', *args], cwd=ROOT, env=env)

    version = json.loads((ROOT / 'frontend/package.json').read_text('utf-8'))['version']
    if not re.fullmatch(r'\d+\.\d+\.\d+(?:-dev\.\d+)?', version) or not (ROOT / 'frontend/dist/index.html').is_file():
        raise ValueError('Expected a package version and built frontend')
    module = json.loads(go('list', '-mod=readonly', '-m', '-json', WAILS))
    if module['Version'] != 'v3.1.0' or 'Replace' in module:
        raise ValueError('Review WebView2 adapter for this Wails version')
    original = Path(module['Dir'])
    folder = ROOT / 'build/bin' / ('v' + version) / ('windows-' + arch)
    if native:
        folder = folder / 'native'
    if folder.resolve() != folder:
        raise ValueError('Expected local build directory')
    folder.mkdir(parents=True, exist_ok=True)
    dest = folder / target
    if dest.is_symlink() or (dest.exists() and (not native or not dest.is_file())):
        raise FileExistsError(dest)
    with tempfile.TemporaryDirectory(prefix='wails-tray-', dir=folder) as temp:
        work = Path(temp)
        copy = work / 'wails'
        copy.mkdir()
        for directory in ('pkg', 'internal'):
            shutil.copytree(original / directory, copy / directory, copy_function=shutil.copyfile)
        for file in ('go.mod', 'go.sum', 'LICENSE'):
            shutil.copyfile(original / file, copy / file)
        edge = copy / 'internal/webview2/pkg/edge'
        chromium = edge / 'chromium.go'
        if hashlib.sha256(chromium.read_bytes()).hexdigest() != CHROMIUM_SHA:
            raise ValueError('Unexpected Chromium source')
        code = chromium.read_text('utf-8')
        code = code.replace('return e.controller.PutIsVisible(true)',
                            'e.memoryTarget(false)\n\treturn e.controller.PutIsVisible(true)')
        code = code.replace('return e.controller.PutIsVisible(false)',
                            'err := e.controller.PutIsVisible(false)\n\tif err == nil {\n\t\te.memoryTarget(true)\n\t}\n\treturn err')
        chromium.write_text(code, encoding='utf-8', newline='\n')
        shutil.copyfile(Path(__file__).with_name('webview_memory_windows.go.in'), edge / 'memory_windows.go')
        mod = work / 'downplus.mod'
        shutil.copyfile(ROOT / 'go.mod', mod)
        shutil.copyfile(ROOT / 'go.sum', mod.with_suffix('.sum'))
        # Keep the developer's absolute project path out of go version -m.
        relative = './' + copy.relative_to(ROOT).as_posix()
        go('mod', 'edit', f'-modfile={mod}', f'-replace={WAILS}={relative}')
        go('build', f'-modfile={mod}', '-mod=readonly', '-tags=production', '-trimpath', '-buildvcs=false',
           f'-ldflags=-s -w -H windowsgui -X downplus/internal/update.Version={version}', '-o', str(work / target), './cmd/desktop')
        if native:
            os.replace(work / target, dest)
        else:
            with dest.open('xb') as out, (work / target).open('rb') as exe:
                shutil.copyfileobj(exe, out)
    print('Built', dest)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--arch', default='amd64', choices=['amd64', 'arm64'])
    parser.add_argument('--native', action='store_true', help='build into the native staging area for Taskfile')
    args = parser.parse_args()
    build(args.arch, args.native)
