"""Regenerate checked-in artwork: python -B build/packaging/icons.py

Requires Pillow, Playwright with Chromium and a Visual Studio Developer Prompt
(rc + cvtres) with llvm-objcopy. Normal builds don't require these tools.
"""
import base64
from io import BytesIO
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory
from xml.etree import ElementTree as ET

from PIL import Image
from playwright.sync_api import sync_playwright

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SOURCE = ROOT / 'internal/brand/downplus.svg'
DESKTOP = ROOT / 'cmd/desktop'
ICONS = DESKTOP / 'icons'
ICO = ICONS / 'DownPlus.ico'
SIZES = (16, 20, 24, 28, 32, 40, 48, 64, 96, 128, 256)


def render(page, svg, size):
    encoded = page.evaluate('''async ([svg, size]) => {
        const canvas = document.createElement('canvas')
        canvas.width = canvas.height = size
        const img = new Image()
        img.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
        await img.decode()
        canvas.getContext('2d').drawImage(img, 0, 0, size, size)
        return canvas.toDataURL().split(',')[1]
    }''', [svg, size])
    return Image.open(BytesIO(base64.b64decode(encoded))).convert('RGBA')


def variant(svg, template=False):
    ET.register_namespace('', 'http://www.w3.org/2000/svg')
    doc = ET.fromstring(svg)
    parts = {node.get('id'): node for node in doc.iter() if node.get('id')}
    if template:
        # macOS applies the menu-bar tint using only the mark's alpha channel.
        doc.remove(parts['tile'])
        group = doc.find('{*}g')
        group.set('fill', '#000')
        parts['plus'].attrib.pop('fill')
        group.set('transform', 'translate(-5 -4) scale(1.12)')
    else:
        # Align the plus and stem to the 16px grid and keep a full pixel of
        # blue between the three shapes instead of shrinking the gaps away.
        parts['arrow'].set('d', 'M32 56V32Q32 24 40 24H64V40H48V56L56 48 68 60 40 88 12 60 24 48Z')
        parts['sweep'].set('d', 'M32 112 48 96H64C82 96 96 82 96 64H112C112 91 91 112 64 112Z')
        parts['plus'].set('d', 'M88 8H104V24H120V40H104V56H88V40H72V24H88Z')
    return ET.tostring(doc, encoding='unicode')


def artwork():
    svg = SOURCE.read_text('utf-8')
    with sync_playwright() as pw:
        browser = pw.chromium.launch(executable_path=pw.chromium.executable_path)
        page = browser.new_page(offline=True)
        full = render(page, svg, 2048)
        small = render(page, variant(svg), 512)
        mono = render(page, variant(svg, template=True), 512)
        browser.close()
    frames = {n: (small if n == 16 else full).resize((n, n), Image.Resampling.LANCZOS)
              for n in (*SIZES, 512, 1024)}
    frames[512].save(ICONS / 'downplus.png', optimize=True)
    frames[32].save(ICONS / 'tray.png')
    mono.resize((32, 32), Image.Resampling.LANCZOS).save(ICONS / 'tray-template.png')
    frames[256].save(ICO, sizes=[(n, n) for n in SIZES], append_images=[frames[n] for n in SIZES])
    frames[1024].save(HERE / 'DownPlus.icns', append_images=list(frames.values()))
    shutil.copyfile(SOURCE, ROOT / 'frontend/public/downplus.svg')
    for n in (16, 32, 48, 128):
        frames[n].save(ROOT / f'integrations/browser/icon-{n}.png')


def windows_resources():
    # Wails looks up group 3 before falling back to the application's PNG.
    with TemporaryDirectory() as tmp:
        work = Path(tmp)
        shutil.copyfile(ICO, work / 'DownPlus.ico')
        (work / 'app.rc').write_text('3 ICON "DownPlus.ico"\n', encoding='ascii')
        subprocess.run(['rc.exe', '/nologo', '/fo', 'app.res', 'app.rc'], cwd=work, check=True)
        for arch, machine in [('amd64', 'X64'), ('arm64', 'ARM64')]:
            subprocess.run(['cvtres.exe', '/NOLOGO', '/MACHINE:' + machine, '/OUT:app.obj', 'app.res'],
                           cwd=work, check=True)
            # cvtres emits an absolute compiler ID that Go's internal PE
            # linker rejects. Leave only resource sections and their symbols.
            subprocess.run(['llvm-objcopy', '--strip-symbol=@comp.id', '--remove-section=.debug$S',
                            'app.obj', 'icon.obj'], cwd=work, check=True)
            obj = (work / 'icon.obj').read_bytes()
            # Clear the COFF object's creation time for repeatable builds.
            (DESKTOP / f'icon_windows_{arch}.syso').write_bytes(obj[:4] + bytes(4) + obj[8:])


if __name__ == '__main__':
    artwork()
    windows_resources()
