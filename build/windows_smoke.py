"""Opt-in smoke test of the Windows development desktop (pywinauto, psutil).

Only the process started here is manipulated, via its own HWND. No screenshots,
keyboard input, personal profile, persistent OS changes or external downloads.
"""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Event, Thread
from urllib.parse import quote
import base64
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import subprocess
from tempfile import TemporaryDirectory
from time import perf_counter

import psutil
from pywinauto.controls.uiawrapper import UIAWrapper
from pywinauto.uia_element_info import UIAElementInfo
import win32con
import win32gui
import win32process

ROOT = Path(__file__).resolve().parents[1]
VERSION = json.loads((ROOT / 'frontend/package.json').read_text('utf-8'))['version']
BIN = ROOT / 'build' / 'bin' / ('v' + VERSION) / 'windows-amd64'
if os.environ.get('DOWNPLUS_NATIVE_BUILD') == '1':
    EXE = BIN / 'native' / 'DownPlus.exe'  # task build; never fall back to a previous build
else:
    EXE = BIN / ('DownPlus-Optimized.exe' if os.environ.get('DOWNPLUS_TRAY_BUILD') == '1' else 'DownPlus.exe')


def main_window(proc, title='DownPlus'):
    found = []

    def collect(hwnd, _):
        if (win32process.GetWindowThreadProcessId(hwnd)[1] == proc.pid
                and win32gui.GetWindowText(hwnd) == title
                and win32gui.GetClassName(hwnd) == 'WailsWebviewWindow'):
            found.append(hwnd)
        return True

    for thread in proc.threads():
        win32gui.EnumThreadWindows(thread.id, collect, None)
    return found[0] if found else None


def wait_for(child, check, seconds=12):
    deadline = perf_counter() + seconds
    while child.poll() is None and perf_counter() < deadline:
        if value := check():
            return value
        try:
            child.wait(timeout=0.08)
        except subprocess.TimeoutExpired:
            continue
    raise RuntimeError(f'{check.__name__} did not become ready; exit={child.poll()}')


def sample(proc, child, phase):
    def snapshot():
        rss, uss, host, times = 0, 0, 0, {}
        for p in [proc, *proc.children(recursive=True)]:
            try:
                mem, cpu = p.memory_full_info(), p.cpu_times()
                times[p.pid] = cpu.user + cpu.system
                rss += mem.rss
                uss += mem.uss
                if p.pid == proc.pid:
                    host = mem.uss
            except psutil.NoSuchProcess:
                continue
        if len(times) < 2:
            raise RuntimeError('no WebView2 processes found')
        return times, rss / 2**20, uss / 2**20, host / 2**20

    # A settling interval followed by an actual idle sample, not a sleep-loop.
    try:
        child.wait(timeout=2)
    except subprocess.TimeoutExpired:
        pass
    before, *_ = snapshot()
    start = perf_counter()
    try:
        child.wait(timeout=5)
    except subprocess.TimeoutExpired:
        pass
    after, rss, uss, host = snapshot()
    delta = sum(max(0, used - before.get(pid, 0)) for pid, used in after.items())
    cpu = 100 * delta / (perf_counter() - start)
    print(f'{phase}: {len(after)} processes, USS={uss:.1f} MiB, sum RSS={rss:.1f} MiB, '
          f'host={host:.1f} MiB, children={uss-host:.1f} MiB, '
          f'CPU={cpu:.2f}% of one logical CPU, {cpu / (psutil.cpu_count() or 1):.3f}% of system')


def transfer(tmp, child, window, hwnd, env):
    """Submit only the local fixture via UI Automation. Hold all payload until hidden."""
    started, release = Event(), Event()
    data = b'DownPlus local tray test' * 8192
    output = tmp / 'Downloads' / 'tray-test.bin'

    class LocalFile(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            if self.path != '/tray-test.bin':
                self.send_error(404)
                return
            self.send_response(200)
            self.send_header('Content-Length', str(len(data)))
            digest = base64.b64encode(hashlib.sha256(data).digest()).decode('ascii')
            self.send_header('Repr-Digest', f'sha-256=:{digest}:')
            self.end_headers()
            started.set()
            if release.wait(15):
                self.wfile.write(data)

    def field(label):
        return next((node.iface_value.CurrentValue for node in window.descendants(control_type='Edit')
                     if node.element_info.name == label), None)

    def invoke(label):
        buttons = [node for node in window.descendants(control_type='Button') if node.element_info.name == label]
        if len(buttons) != 1 or win32process.GetWindowThreadProcessId(hwnd)[1] != child.pid:
            raise RuntimeError('unexpected test window')
        buttons[0].iface_invoke.Invoke()

    invoke('取消')
    wait_for(child, lambda: field('下载地址') is None)
    with ThreadingHTTPServer(('127.0.0.1', 0), LocalFile) as server:
        worker = Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            url = f'http://127.0.0.1:{server.server_port}/tray-test.bin'
            subprocess.run([str(EXE), 'downplus://add?url=' + quote(url, safe='')], cwd=tmp, env=env,
                           timeout=8, stdin=subprocess.DEVNULL, check=True)
            wait_for(child, lambda: field('下载地址') == url)
            if started.is_set() or Path(field('保存目录') or '.') != output.parent or field('文件名') != '':
                raise RuntimeError('unexpected automatic request or destination')
            invoke('立即下载')
            wait_for(child, started.is_set)
            win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
            wait_for(child, lambda: not win32gui.IsWindowVisible(hwnd))
            release.set()
            wait_for(child, output.is_file)
            if win32gui.IsWindowVisible(hwnd) or output.read_bytes() != data:
                raise RuntimeError('payload not completed in tray')
            subprocess.run([str(EXE)], cwd=tmp, env=env, timeout=8, stdin=subprocess.DEVNULL, check=True)

            def restored():
                if not win32gui.IsWindowVisible(hwnd):
                    return False
                labels = {node.element_info.name for node in window.descendants()}
                # The filename is a button whose accessible name includes its action.
                row = next((node for node in window.descendants(control_type='ListItem')
                            if any(n.element_info.name == f'查看详情：{output.name}' for n in node.descendants())), None)
                return ('共 1 个任务' in labels and row is not None and
                        any(n.element_info.name == '已完成' for n in row.descendants()))

            wait_for(child, restored)
            print(f'local transfer in tray: {len(data)} bytes verified, task visible after wake')
            return hashlib.sha256(data).hexdigest()
        finally:
            release.set()
            server.shutdown()
            worker.join(timeout=2)

def compact_windows(child, proc, hwnd, window):
    def button(view, title, name):
        def unique():
            if not win32gui.IsWindow(view) or win32process.GetWindowThreadProcessId(view)[1] != child.pid:
                raise RuntimeError('lost isolated test window')
            # Filter the WebView accessibility tree locally: native UIA type
            # predicates can omit controls supplied by the browser provider.
            actions = [n for n in title.descendants() if n.element_info.control_type == 'Button'
                       and n.element_info.name == name]
            return actions[0] if len(actions) == 1 else None
        try:
            return wait_for(child, unique)
        except RuntimeError as exc:
            raise RuntimeError(f'expected one accessible button: {name}') from exc

    button(hwnd, window, '迷你模式').iface_invoke.Invoke()
    button(hwnd, window, '返回完整界面').iface_invoke.Invoke()
    button(hwnd, window, '打开悬浮窗').iface_invoke.Invoke()
    panel = wait_for(child, lambda: main_window(proc, 'Down+ 悬浮窗'))
    floating = UIAWrapper(UIAElementInfo(panel))
    def pinned():
        return bool(win32gui.GetWindowLong(panel, win32con.GWL_EXSTYLE) & win32con.WS_EX_TOPMOST)
    wait_for(child, pinned)
    # WebView2 exposes aria-pressed via the UIA Toggle pattern, not Invoke.
    button(panel, floating, '悬浮窗置顶').iface_toggle.Toggle()
    wait_for(child, lambda: not pinned())
    win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
    wait_for(child, lambda: not win32gui.IsWindowVisible(hwnd))
    button(panel, floating, '返回主窗').iface_invoke.Invoke()
    wait_for(child, lambda: win32gui.IsWindowVisible(hwnd))
    button(panel, floating, '关闭悬浮窗').iface_invoke.Invoke()
    wait_for(child, lambda: not win32gui.IsWindow(panel))
    print('mini mode, native floating window, topmost toggle, tray restore and close OK')

def exercise(tmp):
    if '-dev.' not in VERSION or not EXE.is_file() or EXE.resolve() != EXE:
        raise RuntimeError('expected a local development build')
    if win32gui.FindWindow('wails-app-com.downplus.desktop.dev-sic', None) or any(
            (p.info['name'] or '').lower().startswith('downplus')
            for p in psutil.process_iter(['name'])):
        raise RuntimeError('another DownPlus process is already running')
    profile = tmp / 'DownPlusDev'
    profile.mkdir()
    # This setting lives only inside the new temporary profile. The tray icon
    # lasts for this test process; no login, clipboard or file handlers are set.
    (profile / 'settings.json').write_text('{"tray":true}', encoding='utf-8')
    env = {k: os.environ[k] for k in ('SYSTEMROOT', 'WINDIR', 'PROGRAMFILES', 'PROGRAMFILES(X86)',
                                      'PROGRAMDATA', 'COMSPEC', 'SYSTEMDRIVE') if k in os.environ}
    for key in ('APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'HOME', 'TEMP', 'TMP'):
        env[key] = str(tmp)
    env['PATH'] = str(Path(env['SYSTEMROOT']) / 'System32')
    env['WEBVIEW2_USER_DATA_FOLDER'] = str(profile / 'cache' / 'WebView2')
    env['WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS'] = '--disable-background-networking --force-renderer-accessibility'
    start = perf_counter()
    child = subprocess.Popen([str(EXE)], cwd=tmp, env=env, stdin=subprocess.DEVNULL)
    proc = psutil.Process(child.pid)
    hwnd = None
    expected = None
    control = None
    try:
        hwnd = wait_for(child, lambda: main_window(proc))
        control = wait_for(child, lambda: main_window(proc, '__wails_hidden_mainthread'))
        window = UIAWrapper(UIAElementInfo(hwnd))

        def synced():
            labels = {node.element_info.name for node in window.descendants()}
            return '新建任务' in labels and '共 0 个任务' in labels and '同步中断' not in labels

        wait_for(child, synced)
        print(f'new profile: UI and empty scheduler visible in {perf_counter() - start:.3f}s')
        if not (profile / 'downplus.db').is_file():
            raise RuntimeError('missing isolated database')
        sample(proc, child, 'visible')
        if not win32gui.IsWindowVisible(hwnd):
            raise RuntimeError('no visible window')
        if os.environ.get('DOWNPLUS_COMPACT') == '1':
            compact_windows(child, proc, hwnd, window)
        win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
        wait_for(child, lambda: not win32gui.IsWindowVisible(hwnd))
        sample(proc, child, 'hidden to tray')
        # Compare the immediate sample to the runtime's settled idle footprint.
        if os.environ.get('DOWNPLUS_SETTLED_TRAY') == '1':
            try:
                child.wait(timeout=60)
            except subprocess.TimeoutExpired:
                pass
            sample(proc, child, 'tray after 60s')
        # One synthetic candidate must only prefill the form, never start a job.
        if win32process.GetWindowThreadProcessId(hwnd)[1] != child.pid:
            raise RuntimeError('lost test window')
        second = subprocess.run([str(EXE), 'downplus://add?url=https%3A%2F%2Fexample.invalid%2Fsample.bin'],
                                cwd=tmp, env=env, timeout=8, stdin=subprocess.DEVNULL, check=True)
        def prefilled():
            return (win32gui.IsWindowVisible(hwnd) and any(node.element_info.name == '立即下载'
                    for node in window.descendants(control_type='Button')))

        wait_for(child, prefilled)
        print(f'second instance: exit={second.returncode}, first restored with confirmation form')
        # Close to tray a second time with the candidate dialog open. A plain
        # launch must preserve the draft without implicitly accepting it.
        def has_candidate():
            return any(n.element_info.name == '下载地址' and n.iface_value.CurrentValue == 'https://example.invalid/sample.bin'
                       for n in window.descendants(control_type='Edit'))

        wait_for(child, has_candidate)
        settle_draft = os.environ.get('DOWNPLUS_DRAFT_TRAY') == '1'
        win32gui.PostMessage(hwnd, win32con.WM_CLOSE, 0, 0)
        wait_for(child, lambda: not win32gui.IsWindowVisible(hwnd))
        if settle_draft:
            try:
                child.wait(timeout=60)
            except subprocess.TimeoutExpired:
                pass
            sample(proc, child, 'tray with draft after 60s')
        subprocess.run([str(EXE)], cwd=tmp, env=env, timeout=8, stdin=subprocess.DEVNULL, check=True)
        wait_for(child, prefilled)
        wait_for(child, has_candidate)
        print('draft retained across hide/show')
        if os.environ.get('DOWNPLUS_TRANSFER') == '1':
            expected = transfer(tmp, child, window, hwnd, env)
    finally:
        descendants = proc.children(recursive=True) if child.poll() is None else []
        if child.poll() is None:
            # A close on the visible form intentionally hides to tray. Close the
            # *test process's* own Wails main-loop window to run the quit handler.
            target = control or main_window(proc, '__wails_hidden_mainthread') or hwnd
            if target and win32gui.IsWindow(target) and win32process.GetWindowThreadProcessId(target)[1] == child.pid:
                win32gui.PostMessage(target, win32con.WM_CLOSE, 0, 0)
        if child.wait(timeout=8) != 0:
            raise RuntimeError('desktop exited unexpectedly')
        _, pending = psutil.wait_procs(descendants, timeout=8)
        if pending:
            raise RuntimeError('WebView processes still running after shutdown')
    db = sqlite3.connect((profile / 'downplus.db').as_uri() + '?mode=ro', uri=True)
    try:
        states = [json.loads(row[0]) for row in db.execute('select state from tasks')]
        if expected is None and states:
            raise RuntimeError('unexpected automatic transfer')
        if expected is not None and (len(states) != 1 or states[0]['status'] != 'completed'
                                     or states[0]['sha256'] != expected or states[0]['name'] != 'tray-test.bin'):
            raise RuntimeError('unexpected persisted result')
        if db.execute('pragma quick_check').fetchone() != ('ok',):
            raise RuntimeError('unexpected database state')
    finally:
        db.close()
    print('normal close, zero unconfirmed tasks, SQLite quick_check OK')


if __name__ == '__main__':
    with TemporaryDirectory(prefix='downplus-gui-test-') as work:
        exercise(Path(work))
