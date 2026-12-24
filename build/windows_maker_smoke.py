"""Opt-in offline smoke test: native pick/save dialogs, Wails bridge and real BT v1 output.

Uses only the isolated portable copy's own windows, no keystrokes, screenshots,
clipboard access, public peers, trackers or changes to an existing profile.
"""
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

import psutil
import win32con
import win32gui
import win32process
from pywinauto.controls.uiawrapper import UIAWrapper
from pywinauto.uia_element_info import UIAElementInfo

from windows_smoke import ROOT, main_window, wait_for


def exercise(tmp):
    binary = ROOT / 'build/bin/DownPlus-TorrentMaker.exe'
    if not binary.is_file() or binary.resolve() != binary:
        raise RuntimeError('Expected the local torrent maker development build')
    exe = Path(shutil.copyfile(binary, tmp / 'DownPlus.exe'))
    src, dst = tmp / 'maker-sample.bin', tmp / 'created.torrent'
    data = b'local demo sample' * 4000
    src.write_bytes(data)
    env = {k: os.environ[k] for k in ('SYSTEMROOT', 'WINDIR', 'PROGRAMFILES', 'PROGRAMFILES(X86)',
                                      'PROGRAMDATA', 'COMSPEC', 'SYSTEMDRIVE') if k in os.environ}
    for key in ('APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'HOME', 'TEMP', 'TMP'):
        env[key] = str(tmp)
    env['PATH'] = str(Path(env['SYSTEMROOT']) / 'System32')
    env['WEBVIEW2_USER_DATA_FOLDER'] = str(tmp / 'WebView2')
    env['WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS'] = '--disable-background-networking --force-renderer-accessibility'
    child = subprocess.Popen([str(exe), '--portable'], cwd=tmp, env=env, stdin=subprocess.DEVNULL)
    proc = psutil.Process(child.pid)

    def owned(h):
        return h and win32gui.IsWindow(h) and win32process.GetWindowThreadProcessId(h)[1] == child.pid

    def dialog():
        found = []

        def visit(h, _):
            if (owned(h) and win32gui.IsWindowVisible(h) and win32gui.GetClassName(h) == '#32770'
                    and win32gui.GetWindow(h, win32con.GW_OWNER) == hwnd):
                found.append(h)
            return True

        for thread in proc.threads():
            win32gui.EnumThreadWindows(thread.id, visit, None)
        return found[0] if len(found) == 1 else None

    def control(kind, name):
        def lookup():
            if not owned(hwnd):
                raise RuntimeError('Lost test window')
            return next((n for n in view.descendants() if n.element_info.control_type == kind
                         and n.element_info.name == name and n.is_enabled()), None)
        try:
            return wait_for(child, lookup)
        except RuntimeError as exc:
            raise RuntimeError(f'Missing control: {name}') from exc

    def choose(action, path):
        control('Button', action).iface_invoke.Invoke()
        dlg = wait_for(child, dialog)
        if path is None:
            win32gui.PostMessage(dlg, win32con.WM_CLOSE, 0, 0)
        else:
            if path not in (src, dst) or not owned(dlg):
                raise RuntimeError('Unexpected file selection')
            picker = UIAWrapper(UIAElementInfo(dlg))
            def filename_field():
                for n in picker.descendants():
                    el = n.element_info
                    if el.control_type == 'Edit' and (el.automation_id in ('1001', '1148') or
                            el.parent.automation_id in ('FileNameControlHost', '1148') or
                            el.name.startswith(('文件名', 'File name'))):
                        return n
            try:
                field = wait_for(child, filename_field, seconds=4)
            except RuntimeError:
                print('Filename control IDs:', [(n.element_info.control_type, n.element_info.automation_id,
                       n.element_info.parent.automation_id) for n in picker.descendants()
                       if n.element_info.control_type in ('Edit', 'ComboBox')])
                raise
            field.iface_value.SetValue(str(path))
            if field.iface_value.CurrentValue != str(path) or not owned(dlg) or dialog() != dlg:
                raise RuntimeError('Native filename not confirmed')
            win32gui.PostMessage(dlg, win32con.WM_COMMAND, win32con.IDOK, 0)
        wait_for(child, lambda: not win32gui.IsWindow(dlg))

    hwnd = None
    try:
        hwnd = wait_for(child, lambda: main_window(proc))
        view = UIAWrapper(UIAElementInfo(hwnd))
        control('Button', '工具箱').iface_invoke.Invoke()
        control('Button', '制作种子').iface_invoke.Invoke()
        choose('选择文件', src)
        choose('开始制作', None)
        if dst.exists() or any(n.element_info.name.startswith('无法开始制作') for n in view.descendants()):
            raise RuntimeError('Save cancellation failed')
        choose('开始制作', dst)
        wait_for(child, dst.is_file)
        link = control('Edit', '磁力链接').iface_value.CurrentValue
        raw = dst.read_bytes()
        info = raw.split(b'4:info', 1)[1][:-1]
        digest = hashlib.sha1(info).hexdigest()
        pieces = b''.join(hashlib.sha1(data[i:i+16384]).digest() for i in range(0, len(data), 16384))
        if (not link.startswith('magnet:?xt=urn:btih:' + digest + '&dn=' + src.name) or pieces not in info
                or src.read_bytes() != data or b'announce' in raw or b'7:private' in info):
            raise RuntimeError('Output or original file mismatch')
        control('Button', '重新制作')  # Not seeding.
        print('Native source selection, save cancellation, retry, v1 piece hashes, magnet and original verified')
    finally:
        children = proc.children(recursive=True) if child.poll() is None else []
        if child.poll() is None:
            if hwnd and (dlg := dialog()) and owned(dlg):
                win32gui.PostMessage(dlg, win32con.WM_CLOSE, 0, 0)
            target = main_window(proc, '__wails_hidden_mainthread') or hwnd
            if owned(target):
                win32gui.PostMessage(target, win32con.WM_CLOSE, 0, 0)
        if child.wait(timeout=12) != 0 or psutil.wait_procs(children, timeout=8)[1]:
            raise RuntimeError('Portable desktop did not exit cleanly')


if __name__ == '__main__':
    with TemporaryDirectory(prefix='downplus-maker-test-') as work:
        exercise(Path(work))
