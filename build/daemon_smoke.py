"""python -B build/daemon_smoke.py: offline context, Compose and local binary checks.

--docker instead builds and runs the actual Dockerfile on a dedicated Linux test
host. Provision the builder's base images and Go module cache beforehand. No
published ports, external download targets, host mounts or NAS configuration.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing, ExitStack
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import platform
import re
import shutil
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
LOOPBACK = '127.0.0.1'


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def isolated(work):
    env = {k: os.environ[k] for k in ('SYSTEMROOT', 'WINDIR', 'COMSPEC', 'SYSTEMDRIVE',
                                     'PROGRAMFILES', 'PATH', 'PATHEXT') if k in os.environ}
    for key in ('APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'HOME', 'TEMP', 'TMP', 'TMPDIR',
                'XDG_CONFIG_HOME', 'XDG_CACHE_HOME', 'XDG_DATA_HOME'):
        env[key] = str(work)
    env['DOCKER_CONFIG'] = str(work / 'docker')
    return env


def run(cmd, work, env, data=b'', timeout=20):
    return subprocess.run(cmd, cwd=work, env=env, input=data, capture_output=True,
                          timeout=timeout, check=True).stdout


def check_context(work):
    env = isolated(work)
    gopath = os.environ.get('GOPATH') or str(Path.home() / 'go')
    cache = Path(gopath.split(os.pathsep)[0]) / 'pkg/mod'
    # Even Go's checksum bookkeeping must stay out of the checkout.
    for name in ('go.mod', 'go.sum'):
        shutil.copyfile(ROOT / name, work / name)
    env.update(GOMODCACHE=os.environ.get('GOMODCACHE') or str(cache), GOENV='off', GOWORK='off',
               GOFLAGS=f'"-modfile={work / "go.mod"}"', GOPROXY='off', GOTOOLCHAIN='go1.26.3',
               GOSUMDB='sum.golang.org', CGO_ENABLED='0', GOOS='linux', GOARCH='amd64')
    # Use Go's selected files, including non-Go inputs and //go:embed assets.
    fields = ('GoFiles CgoFiles CFiles CXXFiles MFiles HFiles FFiles SFiles '
              'SwigFiles SwigCXXFiles SysoFiles EmbedFiles').split()
    template = '{{if and .Module (eq .Module.Path "downplus")}}' + ''.join(
        '{{range .' + field + '}}{{$.ImportPath}}/{{println .}}{{end}}' for field in fields
    ) + '{{end}}'
    output = run(['go', 'list', '-mod=readonly', '-deps', '-f', template,
                  './cmd/daemon', './cmd/cli'], ROOT, env, timeout=120)
    inputs = {line.removeprefix('downplus/').replace('\\', '/')
              for line in output.decode().splitlines() if line}
    require({'cmd/daemon/main.go', 'cmd/cli/main.go', 'internal/control/web/index.html'} <= inputs,
            'incomplete Linux source or embed list')

    # Only the repo's deny-all + anchored allowlist + test exclusion is supported.
    rules = [s.strip() for s in (ROOT / '.dockerignore').read_text('utf-8').splitlines()
             if s.strip() and not s.lstrip().startswith('#')]
    allow = re.compile(r'!(go\.(mod|sum)|(?:cmd|internal)/(?:[\w-]+/)+(?:\*\*/)?\*\.(go|html|css|js|sql|svg))')
    require(rules[:1] == ['**'] and rules[-1:] == ['**/*_test.go'] and
            all(allow.fullmatch(r) for r in rules[1:-1]), 'unsupported Docker allowlist')
    included = {p.relative_to(ROOT).as_posix() for rule in rules[1:-1] for p in ROOT.glob(rule[1:])
                if p.is_file() and not p.name.endswith('_test.go')}
    missing = (inputs | {'go.mod', 'go.sum'}) - included
    require(not missing, 'missing Docker inputs: ' + ', '.join(sorted(missing)))
    print(f'Docker allowlist: Linux amd64, {len(inputs)} source/embed files plus module manifests OK')


def check_compose(work):
    if not shutil.which('docker'):
        print('SKIP Compose: Docker CLI unavailable')
        return
    env = isolated(work)
    env.update(COMPOSE_DISABLE_ENV_FILE='1', DOWNPLUS_ORIGIN='https://127.0.0.1:17890')
    for name in ('data', 'downloads', 'config'):
        path = work / name
        path.mkdir(mode=0o700)
        env['DOWNPLUS_' + name.upper()] = str(path)
    try:
        run(['docker', 'compose', '-f', ROOT / 'compose.yaml', 'config', '--quiet'], work, env)
    except subprocess.CalledProcessError as exc:
        error = exc.stderr.lower()
        missing = (b'compose' in error and (b'not a docker command' in error or b'unknown command' in error))
        if not missing and b"unknown shorthand flag: 'f' in -f" not in error:
            raise
        print('SKIP Compose: plugin unavailable')
        return
    print('Compose config OK')


def check_tasks(command, work, env, previous):
    def cli(*args, data=b''):
        return json.loads(run([*command, '-json', *args], work, env, data))

    # The scratch image has no shell or health-check tools. Poll only its CLI.
    deadline = time.monotonic() + 12
    while True:
        try:
            state = cli('list')
            break
        except subprocess.CalledProcessError:
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.15)
    if previous is None:
        require(state['tasks'] == [], 'expected empty isolated state')
        ids = cli('add', '-paused', '-connections', '64', data=b'https://example.invalid/smoke.bin\n')['ids']
        require(len(ids) == 1 and ids[0], 'expected one new task')
        previous = ids[0]
        state = cli('list')
    tasks = state['tasks']
    require(len(tasks) == 1 and tasks[0]['id'] == previous, 'task not retained')
    task = tasks[0]
    require(task['maxConnections'] == 64, 'unexpected HTTP connection limit')
    require(task['name'] == 'smoke.bin' and task['status'] == 'paused' and
            task['downloaded'] == task['speed'] == task['connections'] == 0, 'unexpected transfer')
    return previous


def local_pair(work):
    version = json.loads((ROOT / 'frontend/package.json').read_text('utf-8'))['version']
    system = 'windows' if os.name == 'nt' else sys.platform
    arch = platform.machine().lower().replace('x86_64', 'amd64').replace('aarch64', 'arm64')
    base = ROOT / 'build/bin'
    ext = '.exe' if os.name == 'nt' else ''
    versioned = base / ('v' + version) / f'{system}-{arch}'
    for folder in (versioned / 'native', versioned):
        pair = [folder / ('downplus-' + tool + ext) for tool in ('daemon', 'cli')]
        if all(p.is_file() and p.resolve() == p for p in pair):
            # Avoid matching the desktop smoke test's DownPlus process guard.
            return [shutil.copy(p, work / p.name.replace('downplus-', 'probe-')) for p in pair]
    return None


def check_local(work):
    pair = local_pair(work)
    if not pair:
        print('SKIP local daemon: no matching CLI/daemon build')
        return
    daemon, cli = pair
    env = isolated(work)
    data, downloads = work / 'state', work / 'files'
    previous = None
    for _ in range(2):
        with socket.socket() as sock:
            sock.bind((LOOPBACK, 0))
            port = sock.getsockname()[1]
        address = f'{LOOPBACK}:{port}'
        origin = 'http://' + address
        args = [daemon, '-listen', address, '-data-dir', data, '-downloads', downloads]
        with ThreadPoolExecutor(1) as reader, subprocess.Popen(
                args, cwd=work, env=env, stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL) as child:
            try:
                # The child prints this only after binding. Never probe a port won by a different process.
                line = reader.submit(child.stdout.readline).result(timeout=12)
                require(line.startswith(f'DownPlus {origin} '.encode()) and child.poll() is None,
                        'isolated daemon failed to bind')
                for asset in ('index.html', 'app.css', 'app.js', 'client.js', 'downplus.svg'):
                    with closing(HTTPConnection(LOOPBACK, port, timeout=4)) as http:
                        http.request('GET', '/' if asset == 'index.html' else '/' + asset)
                        response = http.getresponse()
                        folder = 'internal/brand' if asset == 'downplus.svg' else 'internal/control/web'
                        expected = (ROOT / folder / asset).read_bytes()
                        require(response.status == 200 and response.read() == expected, 'stale web asset: ' + asset)
                command = [cli, '-server', origin, '-token-file', data / 'access.token']
                previous = check_tasks(command, work, env, previous)
                require(child.poll() is None, 'daemon exited prematurely')
            finally:
                child.terminate()  # Windows also exercises recovery after a forced process stop.
                try:
                    child.wait(timeout=12)
                except subprocess.TimeoutExpired:
                    child.kill()
                    raise
        require((data / 'downplus.db').is_file() and not any(downloads.iterdir()),
                'unexpected deployment state')
    print('Local daemon: five embedded assets, CLI paused add with 64 connections, empty downloads and restart OK')


def check_docker(work):
    require(sys.platform == 'linux', '--docker requires a dedicated Linux test host')
    env = isolated(work)
    engine = ['docker', '--host=unix:///var/run/docker.sock']

    def docker(*args, timeout=35):
        return run([*engine, *args], work, env, timeout=timeout)

    name = 'dp-smoke-' + uuid.uuid4().hex
    iid = work / 'image.id'
    with ExitStack() as cleanup:
        # A unique image label and no tag: never replace or remove an existing application image.
        docker('build', '--pull=false', '--network=none', '--label', 'downplus.smoke=' + name,
               '--iidfile', iid, ROOT, timeout=900)
        image = iid.read_text('ascii').strip()
        cleanup.callback(docker, 'image', 'rm', '--no-prune', image)
        cid = docker('create', '--pull=never', '--name', name, '--network=none', '--read-only',
                     '--cap-drop=ALL', '--security-opt=no-new-privileges:true', '--pids-limit=128',
                     '--tmpfs', '/tmp:rw,noexec,nosuid,nodev,size=32m,mode=1777',
                     '-v', '/data', '-v', '/downloads', image).decode().strip()
        cleanup.callback(docker, 'rm', '-f', '-v', cid)
        info = json.loads(docker('container', 'inspect', cid))[0]
        host = info['HostConfig']
        require(info['Config']['User'] == '10001:10001' and host['ReadonlyRootfs'] and
                host['NetworkMode'] == 'none' and not host['PortBindings'], 'unexpected container isolation')
        mounts = {m['Destination'] for m in info['Mounts'] if m['Type'] == 'volume' and m['RW']}
        require(mounts == {'/data', '/downloads'}, 'missing disposable volumes')
        previous = None
        for _ in range(2):
            docker('start', cid)
            command = [*engine, 'exec', '-i', cid, '/bin/downplus-cli', '-token-file', '/data/access.token']
            previous = check_tasks(command, work, env, previous)
            docker('stop', '-t', '20', cid)
            require(docker('inspect', '-f', '{{.State.ExitCode}}', cid).strip() == b'0',
                    'container failed to stop cleanly')
    print('Docker: non-root, read-only root, isolated CLI, persistent paused task and cleanup OK')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--docker', action='store_true', help='run only the native Linux container check')
    args = parser.parse_args()
    with TemporaryDirectory(prefix='dp-smoke-') as tmp:
        work = Path(tmp).resolve()
        for check in ([check_docker] if args.docker else [check_context, check_compose, check_local]):
            try:
                check(work)
            except RuntimeError as exc:
                raise SystemExit(str(exc)) from None
            except (OSError, subprocess.SubprocessError, ValueError, KeyError) as exc:
                # Do not echo child output, profile paths or credentials into CI logs.
                raise SystemExit(f'{check.__name__} failed: {type(exc).__name__}') from None


if __name__ == '__main__':
    main()
