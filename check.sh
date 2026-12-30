#!/bin/bash
# Strict saves in a linked worktree on Windows, one agent: the change against its merge base, five pairs in alternating order.
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS="-O2 -g -fno-strict-aliasing" CGO_CXXFLAGS="-O2 -g -fno-strict-aliasing"
step() { echo "== $(date '+%T') $*"; }
step "the machine"
echo "processors $NUMBER_OF_PROCESSORS"; go version; gcc --version | head -1; git --version; python --version
git config --global core.autocrlf false
git config --global core.longpaths true
NEW=$(git rev-parse 'HEAD^'); git fetch -q origin +refs/heads/main:refs/remotes/origin/main
BASE=$(git merge-base "$NEW" origin/main)
[ "$NEW" = 01574f59bbb2d13386777b57b93eee0a6e0a3f78 ] && [ "$BASE" = b582ca9d85c513c6cb55cb2550a38cdfe8284db0 ] || { echo "RESULT BAD not the commits of the rule: $BASE $NEW"; exit 1; }
echo "commits under test: base = $BASE, pr = $NEW"
U=/c/up; mkdir -p $U/bin $U/src $U/t
G="git -c user.name=t -c user.email=t@example.invalid -c gc.auto=0"
export KEEP_DIR=$(cygpath -m "${GITHUB_WORKSPACE:-$PWD}")/keep; mkdir -p "$KEEP_DIR"
export UP_END=$(($(date +%s) + 160 * 60))
git worktree add -q --detach $U/base "$BASE"; git worktree add -q --detach $U/pr "$NEW"
step "build both commits"
for x in "base $BASE" "pr $NEW"; do
  set -- $x; mkdir -p $U/bin/$1
  (cd $U/$1 && go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=0.64.15 -X main.commit=${2:0:9}" -o $U/bin/$1/gortex.exe ./cmd/gortex/)
  echo "$1: built from $2, sha256 $(sha256sum < $U/bin/$1/gortex.exe | cut -c1-16)"
done
step "grpc-go at a pinned commit, with a function to change"
git clone -q --depth 1 --branch v1.82.0 https://github.com/grpc/grpc-go $U/src/grpc
[ "$(git -C $U/src/grpc rev-parse HEAD)" = bd239854f0ab7f1ee63457d47f7c1d2675e1f736 ] || { echo "RESULT BAD grpc-go is not at the pinned commit"; exit 1; }
printf '\nfunc upfold1x() int {\n\treturn 1000\n}\n' >> $U/src/grpc/clientconn.go
printf 'workspace: demo\n' > $U/src/grpc/.gortex.yaml
(cd $U/src/grpc && git checkout -q -B main && $G add -A -f && $G commit -qm "a function to change")
step "one index by the base, then five pairs"
cat > $U/t/main.py <<'END_OF_PY'
import ctypes, json, math, os, pathlib, queue, re, shutil, stat, statistics, subprocess, sys, threading, time
from ctypes import wintypes as W

P = pathlib.Path
U = P(os.environ['UPW'])
KEEP = P(os.environ['KEEP_DIR'])
END = float(os.environ['UP_END'])
BOX = U / 'one'
HOME, REPOS, SNAP, TMP, EXE = BOX / 'home', BOX / 'repos', BOX / 'snap', BOX / 'tmp', BOX / 'bin' / 'gortex.exe'
PIDFILE = BOX / 'daemon.pid'
PAIRS, SAVES = 5, 30
LEFT = shutil.ignore_patterns('*.sock', '*.pid')   # what a stopped daemon may leave behind and cannot be copied
BAD = []


class Fail(Exception):
    pass


def say(*a):
    print(time.strftime('%T'), *a, flush=True)


# ---- the Windows counters --------------------------------------------------------------------------------------------
# A job object holds the daemon and every program it starts afterwards (git), so processor time and bytes written count them too.

k32 = ctypes.WinDLL('kernel32', use_last_error=True)


class BasicAccounting(ctypes.Structure):
    _fields_ = [('TotalUserTime', W.LARGE_INTEGER), ('TotalKernelTime', W.LARGE_INTEGER), ('ThisPeriodUser', W.LARGE_INTEGER), ('ThisPeriodKernel', W.LARGE_INTEGER),
                ('PageFaults', W.DWORD), ('TotalProcesses', W.DWORD), ('ActiveProcesses', W.DWORD), ('Terminated', W.DWORD)]


class IoCounters(ctypes.Structure):
    _fields_ = [(n, ctypes.c_ulonglong) for n in ('ReadOps', 'WriteOps', 'OtherOps', 'ReadBytes', 'WriteBytes', 'OtherBytes')]


class Accounting(ctypes.Structure):
    _fields_ = [('basic', BasicAccounting), ('io', IoCounters)]


class Memory(ctypes.Structure):
    _fields_ = [('cb', W.DWORD), ('PageFaultCount', W.DWORD)] + [(n, ctypes.c_size_t) for n in (
        'PeakWorkingSetSize', 'WorkingSetSize', 'QuotaPeakPagedPoolUsage', 'QuotaPagedPoolUsage', 'QuotaPeakNonPagedPoolUsage', 'QuotaNonPagedPoolUsage',
        'PagefileUsage', 'PeakPagefileUsage', 'PrivateUsage')]


k32.OpenProcess.restype = W.HANDLE
k32.OpenProcess.argtypes = [W.DWORD, W.BOOL, W.DWORD]
k32.CreateJobObjectW.restype = W.HANDLE
k32.CreateJobObjectW.argtypes = [ctypes.c_void_p, W.LPCWSTR]
k32.AssignProcessToJobObject.argtypes = [W.HANDLE, W.HANDLE]
k32.QueryInformationJobObject.argtypes = [W.HANDLE, ctypes.c_int, ctypes.c_void_p, W.DWORD, ctypes.c_void_p]
k32.TerminateJobObject.argtypes = [W.HANDLE, W.UINT]
k32.K32GetProcessMemoryInfo.argtypes = [W.HANDLE, ctypes.c_void_p, W.DWORD]
k32.WaitForSingleObject.argtypes = [W.HANDLE, W.DWORD]
k32.WaitForSingleObject.restype = W.DWORD
k32.CloseHandle.argtypes = [W.HANDLE]


# ---- the daemon ------------------------------------------------------------------------------------------------------

def path_without_go():
    return os.pathsep.join(d for d in os.environ['PATH'].split(os.pathsep) if d and not (P(d) / 'go.exe').exists())


def env(**more):
    e = {k: v for k, v in os.environ.items() if not k.upper().startswith(('XDG_', 'GORTEX_', 'GITHUB_', 'RUNNER_', 'ACTIONS_'))}
    e.update({'HOME': str(HOME), 'USERPROFILE': str(HOME), 'APPDATA': str(HOME / 'AppData' / 'Roaming'), 'LOCALAPPDATA': str(HOME / 'AppData' / 'Local'),
              'TEMP': str(TMP), 'TMP': str(TMP), 'PATH': str(EXE.parent) + os.pathsep + path_without_go(), 'GORTEX_DAEMON_PIDFILE': str(PIDFILE), 'GOTOOLCHAIN': 'local'})
    e.update(more)
    return e


def run(argv, timeout=120, cwd=None):
    """(exit code, output); files, not pipes: a daemon that a command leaves behind must not keep this waiting"""
    n = TMP / f'o{time.monotonic_ns()}'
    with open(n, 'wb') as o:
        p = subprocess.Popen(argv, cwd=cwd or REPOS, env=env(), stdin=subprocess.DEVNULL, stdout=o, stderr=subprocess.STDOUT)
        try:
            rc = p.wait(timeout)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
            rc = -9
    return rc, n.read_text(encoding='utf-8', errors='replace')


def gortex(*a, **k):
    return run([str(EXE), *a], **k)


def git(repo, *a):
    r = subprocess.run(['git', '-c', 'user.name=t', '-c', 'user.email=t@example.invalid', '-c', 'gc.auto=0', *a], cwd=repo, env=env(), capture_output=True,
                       encoding='utf-8', errors='replace')
    if r.returncode:
        raise Fail(f'git {" ".join(a)}: {r.stderr.strip()[:300]}')
    return r.stdout.strip()


class Daemon:
    def __init__(self, tag):
        self.tag, self.t0 = tag, time.time()
        PIDFILE.unlink(missing_ok=True)
        rc, out = gortex('daemon', 'start', '--detach', timeout=900)
        if rc:
            raise Fail(f'{tag}: the daemon did not start: {out[-800:]}')
        end = time.time() + 30
        while not PIDFILE.exists() and time.time() < end:
            time.sleep(.05)
        self.pid = int(PIDFILE.read_text().split()[0])
        # query, set quota, terminate, read memory, wait
        self.h = k32.OpenProcess(0x0400 | 0x0100 | 0x0001 | 0x0010 | 0x100000, False, self.pid)
        self.job = k32.CreateJobObjectW(None, None)
        if not self.h or not self.job or not k32.AssignProcessToJobObject(self.job, self.h):
            raise Fail(f'{tag}: the daemon could not be put into a job: error {ctypes.get_last_error()}')

    def alive(self):
        return k32.WaitForSingleObject(self.h, 0) == 0x102

    def accounting(self):
        a = Accounting()
        if not k32.QueryInformationJobObject(self.job, 8, ctypes.byref(a), ctypes.sizeof(a), None):
            raise Fail(f'{self.tag}: no job accounting: error {ctypes.get_last_error()}')
        return a

    def cpu(self):
        a = self.accounting()
        return (a.basic.TotalUserTime + a.basic.TotalKernelTime) / 1e7

    def written(self):
        return self.accounting().io.WriteBytes

    def memory(self):
        m = Memory()
        m.cb = ctypes.sizeof(m)
        if not k32.K32GetProcessMemoryInfo(self.h, ctypes.byref(m), m.cb):
            raise Fail(f'{self.tag}: no memory counters: error {ctypes.get_last_error()}')
        return m

    def stop(self, name):
        gortex('daemon', 'stop', timeout=300)
        if k32.WaitForSingleObject(self.h, 320000) != 0:
            say(self.tag, 'did not stop in time, stopped by force')
        k32.TerminateJobObject(self.job, 1)
        k32.WaitForSingleObject(self.h, 30000)
        k32.CloseHandle(self.h)
        k32.CloseHandle(self.job)
        out = KEEP / name
        out.mkdir(parents=True, exist_ok=True)
        for f in HOME.rglob('daemon*.log'):
            shutil.copyfile(f, out / f.name)
            f.unlink()


def status():
    rc, out = gortex('daemon', 'status', '--format', 'json', timeout=60)
    try:
        return json.loads(out[out.index('{'):])
    except ValueError:
        return {}


def quiet(d, limit, hold=15):
    """waits until the start work is done and less than a quarter of one processor is used"""
    start, okay, used, wall, s, busy = time.time(), None, d.cpu(), time.time(), {}, 0
    while time.time() - start < limit:
        time.sleep(2.5)
        if not d.alive():
            raise Fail(f'{d.tag}: the daemon is gone')
        s, now, t = status(), d.cpu(), time.time()
        busy = (now - used) / (t - wall)
        used, wall = now, t
        if s.get('ready') and s.get('enrichment_complete') and busy < .25:
            okay = okay or t
            if t - okay >= hold:
                return round(okay - d.t0, 1)
        else:
            okay = None
    raise Fail(f'{d.tag}: not quiet after {limit} s: ready={s.get("ready")} start work done={s.get("enrichment_complete")} processors in use={busy:.2f}')


def rest(d, limit=600, hold=10):
    """waits until the daemon and its programs use almost no processor for `hold` seconds"""
    start, calm, used = time.time(), 0, d.cpu()
    while time.time() - start < limit:
        time.sleep(1)
        now = d.cpu()
        calm = calm + 1 if now - used < .15 else 0
        used = now
        if calm >= hold:
            return True
    return False


# ---- the client ------------------------------------------------------------------------------------------------------

class Mcp:
    def __init__(self, cwd):
        self.err = open(TMP / f'mcp-{time.monotonic_ns()}.err', 'wb')
        self.p = subprocess.Popen([str(EXE), 'mcp'], cwd=cwd, env=env(GORTEX_TOOLS='core'), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.err,
                                  encoding='utf-8', errors='replace', bufsize=1)
        self.n, self.got = 0, queue.Queue()
        threading.Thread(target=self.read, daemon=True).start()
        self.ask('initialize', {'protocolVersion': '2025-06-18', 'capabilities': {}, 'clientInfo': {'name': 'gate-test', 'version': '1.0'}})
        self.send({'jsonrpc': '2.0', 'method': 'notifications/initialized'})

    def read(self):
        for line in self.p.stdout:
            try:
                m = json.loads(line)
            except ValueError:
                continue
            if isinstance(m, dict) and 'method' not in m:
                self.got.put(m)

    def send(self, o):
        self.p.stdin.write(json.dumps(o) + '\n')
        self.p.stdin.flush()

    def ask(self, method, params, timeout=90):
        self.n += 1
        self.send({'jsonrpc': '2.0', 'id': self.n, 'method': method, 'params': params})
        end = time.time() + timeout
        while time.time() < end:
            try:
                m = self.got.get(timeout=1)
            except queue.Empty:
                if self.p.poll() is not None:
                    break
                continue
            if m.get('id') == self.n:
                return m
        return {'error': {'message': 'no answer in time', 'exit': self.p.poll()}}

    def tool(self, name, args, timeout=90):
        m = self.ask('tools/call', {'name': name, 'arguments': args}, timeout)
        if 'error' in m:
            return True, json.dumps(m['error'])
        r = m.get('result', {})
        t = '\n'.join(c.get('text', '') for c in r.get('content', []) if c.get('type') == 'text')
        return bool(r.get('isError')), t or json.dumps(r.get('structuredContent', r))

    def close(self):
        try:
            self.p.stdin.close()
            self.p.wait(10)
        except Exception:
            self.p.kill()
        self.err.close()


# ---- the measure -----------------------------------------------------------------------------------------------------

def p95(v):
    v = sorted(v)
    return v[max(0, math.ceil(.95 * len(v)) - 1)] if v else 0


def line(n):
    return f'func upfold1x() int {{\n\treturn {n}\n}}'


class Agent:
    def __init__(self, root):
        self.root, self.m, self.n = root, Mcp(root), 1000
        sign = 'upmarker.go::upmarker0x'
        t, text = time.time(), ''
        while time.time() - t < 900:
            err, text = self.m.tool('search_symbols', {'query': 'upmarker0x', 'limit': 5}, 90)
            if not err and sign in text:
                break
            time.sleep(1)
        else:
            raise Fail(f'the worktree never answered: {text[:300]}')
        self.symbol = re.search(r'([\w./@-]*)' + re.escape(sign), text)[1] + 'clientconn.go::upfold1x'

    def save(self, label):
        """one edit, then strict reads until one is answered: it must show the edit"""
        n = self.n
        t = time.time()
        err, text = self.m.tool('edit_file', {'path': str(self.root / 'clientconn.go'), 'old_string': line(n), 'new_string': line(n + 1)}, 300)
        out = {'ack': time.time() - t, 'back': None, 'refused': 0}
        if err:
            BAD.append(f'{label}: edit failed: {text[:200]}')
            return out
        self.n = n + 1
        while time.time() - t < 120:
            err, text = self.m.tool('get_symbol_source', {'id': self.symbol, 'require_fresh': True, 'require_exact': True}, 120)
            if not err:
                out['back'] = time.time() - t
                if f'return {n + 1}' not in text:
                    BAD.append(f'{label}: a strict read answered without the edit (return {n + 1})')
                return out
            out['refused'] += 1
            out.setdefault('why', text[:160])
            time.sleep(.02)
        BAD.append(f'{label}: no strict read was answered in 120 s: {out.get("why")}')
        return out


def phase(d, a, label):
    rest(d)
    seen, stop = {'ws': 0, 'private': 0}, threading.Event()

    def sample():
        while not stop.is_set():
            m = d.memory()
            seen['ws'], seen['private'] = max(seen['ws'], m.WorkingSetSize), max(seen['private'], m.PrivateUsage)
            time.sleep(.02)
    th = threading.Thread(target=sample, daemon=True)
    th.start()
    w0, c0, out = d.written(), d.cpu(), []
    for _ in range(SAVES):
        out.append(a.save(label))
        time.sleep(.5)
    rest(d)
    stop.set()
    th.join(5)
    acks, backs = [s['ack'] for s in out], [s['back'] for s in out if s['back'] is not None]
    why = next((s['why'] for s in out if 'why' in s), '')
    return {'saves': len(backs), 'of': SAVES, 'ack_p95': round(p95(acks), 4), 'back_p95': round(p95(backs), 4), 'ack_median': round(statistics.median(acks), 4),
            'back_median': round(statistics.median(backs), 4) if backs else 0, 'written_mib': round((d.written() - w0) / 2**20, 2), 'peak_mib': round(seen['ws'] / 2**20, 1),
            'peak_private_mib': round(seen['private'] / 2**20, 1), 'processor_s_per_save': round((d.cpu() - c0) / SAVES, 3), 'refused_reads': sum(s['refused'] for s in out),
            **({'first_refusal': why} if why else {})}


def writable(func, path, _):
    os.chmod(path, stat.S_IWRITE)
    func(path)


def remove(path):
    for _ in range(20):
        try:
            if path.exists():
                shutil.rmtree(path, onerror=writable)
            return
        except OSError:
            time.sleep(.5)
    shutil.rmtree(path, onerror=writable)


def arm(v, pair):
    remove(HOME)
    shutil.copytree(SNAP, HOME, ignore=LEFT)
    shutil.copy2(U / 'bin' / v / 'gortex.exe', EXE)
    d = Daemon(f'pair {pair}, {v}')
    try:
        quiet(d, 1800)
        tree = REPOS / 'tree0'
        git(REPOS / 'grpc', 'worktree', 'add', '-q', '-b', 'work0', str(tree))
        (tree / 'upmarker.go').write_bytes(b'package grpc\n\nfunc upmarker0x() {}\n')
        git(tree, 'add', 'upmarker.go')
        git(tree, 'commit', '-qm', 'a commit of its own')
        a = Agent(tree)
        quiet(d, 1800)
        a.save(f'pair {pair}, {v}, warm-up')
        row = phase(d, a, f'pair {pair}, {v}')
        t = []
        for _ in range(10):
            s = time.time()
            git(tree, 'status', '--porcelain')
            t.append(time.time() - s)
        row['git_status_s_in_the_worktree'] = round(statistics.median(t), 3)
        a.m.close()
    finally:
        d.stop(f'pair{pair}-{v}')
    git(REPOS / 'grpc', 'worktree', 'remove', '--force', str(REPOS / 'tree0'))
    git(REPOS / 'grpc', 'branch', '-qD', 'work0')
    print(f'RESULT pair {pair}, {v} (recorded): {json.dumps(row)}', flush=True)
    return row


for p in (HOME / '.gortex', REPOS, TMP, EXE.parent):
    p.mkdir(parents=True, exist_ok=True)
shutil.copytree(U / 'src' / 'grpc', REPOS / 'grpc')
repo = (REPOS / 'grpc').as_posix()
(HOME / '.gortex' / 'config.yaml').write_text(f'repos:\n  - path: {repo}\n    name: grpc\n    workspace: demo\n', encoding='utf-8')
(HOME / '.gitconfig').write_text('[core]\n\tautocrlf = false\n\tlongpaths = true\n', encoding='utf-8')
shutil.copy2(U / 'bin' / 'base' / 'gortex.exe', EXE)
d = Daemon('the index by the base')
try:
    time.sleep(10)
    for _ in range(60):
        rc, out = gortex('track', str(REPOS / 'grpc'), timeout=2400)
        if rc == 0 or 'retry' not in out:
            break
        time.sleep(2)
    if rc:
        raise Fail(f'track failed: {out[-600:]}')
    say('indexed, quiet after', quiet(d, 2400), 's')
finally:
    d.stop('index')
shutil.copytree(HOME, SNAP, ignore=LEFT)

got = []
for pair in range(1, PAIRS + 1):
    if got and END - time.time() < 1.2 * (time.time() - started) / len(got):
        say('not enough time for another pair')
        break
    if not got:
        started = time.time()
    row = {}
    for v in ('base', 'pr') if pair % 2 == 1 else ('pr', 'base'):
        row[v] = arm(v, pair)
    got.append(row)

verdict = {}


def judge(key, label, limit, benefit=False):
    a, c = ([r[v][key] for r in got] for v in ('base', 'pr'))
    ratios = [y / x if x else 1 for x, y in zip(a, c)]
    ratio, lower = statistics.median(ratios), sum(y < x for x, y in zip(a, c))
    ok = ratio <= limit and (not benefit or lower >= 4)
    verdict[label] = ok
    rule = f'at most {limit}' + (' and lower in at least 4 of 5 pairs' if benefit else '')
    print(f'RESULT {label}: {"PASS" if ok else "FAIL"}, median base {statistics.median(a)} -> pr {statistics.median(c)}, median of the pair ratios {ratio:.3f} ({rule}); '
          f'lower than base in {lower}, higher in {sum(y > x for x, y in zip(a, c))} of {len(a)} pairs; base {a}, pr {c}, ratios {[round(r, 3) for r in ratios]}', flush=True)


judge('back_p95', 'benefit, strict read back p95 (s)', 0.95, benefit=True)
judge('ack_p95', 'cost, edit answer p95 (s)', 1.10)
judge('written_mib', 'cost, bytes written (MiB)', 1.10)
judge('processor_s_per_save', 'cost, processor per save (s)', 1.10)
judge('peak_mib', 'cost, memory peak (MiB)', 1.05)
for key in ('back_median', 'ack_median', 'peak_private_mib', 'refused_reads', 'git_status_s_in_the_worktree'):
    a, c = ([r[v][key] for r in got] for v in ('base', 'pr'))
    print(f'RESULT {key} (recorded): median base {statistics.median(a)} -> pr {statistics.median(c)}; base {a}, pr {c}', flush=True)
for x in BAD[:10]:
    print('RESULT wrong:', x, flush=True)
print(f'RESULT every strict read shows the edit: {"FAIL" if BAD else "PASS"}', flush=True)
cost = all(ok for k, ok in verdict.items() if k.startswith('cost'))
gain = all(ok for k, ok in verdict.items() if k.startswith('benefit'))
word = 'NOT COMPLETE' if len(got) < PAIRS else 'FAIL' if BAD or not cost else 'PASS' if gain else 'NO BENEFIT'
print(f'RESULT overall: {word}', flush=True)
END_OF_PY
export UPW=$(cygpath -m $U)
export PYTHONUTF8=1
python $U/t/main.py
