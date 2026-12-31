#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/moved-go-field"
mkdir -p "$LINK_RUN/bin" "$LINK_RUN/grpc-go"
base=756454fbf62bdc03551beb7bcf9c8ca21a2cae88
pin=d05b0a5b72b7752be7ab55f4998b7e885b029cfb
git fetch -q origin +refs/pull/3489/head:refs/remotes/pr/3489
test "$(git rev-parse refs/remotes/pr/3489)" = "$pin"
for side in base trial; do git worktree add -q --detach "$LINK_RUN/$side" "$base"; done
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$LINK_RUN/trial" rev-parse HEAD^{tree})" = 322c4b39f36edb5b1b354d923d42a104496958f2
for side in base trial; do
  (cd "$LINK_RUN/$side" && go build -trimpath -buildvcs=false -o "$LINK_RUN/bin/$side" ./cmd/gortex/)
done
for release in 15 16; do
  download="$LINK_RUN/release$release"
  asset=gortex_linux_amd64.tar.gz
  mkdir -p "$download"
  prefix="https://github.com/zzet/gortex/releases/download/v0.64.$release"
  curl -fsSL --retry 2 "$prefix/$asset" -o "$download/$asset"
  curl -fsSL --retry 2 "$prefix/checksums.txt" -o "$download/checksums.txt"
  (cd "$download" && grep -E "[ *]$asset\$" checksums.txt | sha256sum -c - && tar -xzf "$asset")
  binary=$(find "$download" -type f -name gortex -print)
  test -x "$binary"
  printf -v "LINK_RELEASE$release" '%s' "$binary"
  export "LINK_RELEASE$release"
done
printf '%s' 'import os, shutil, subprocess, sys, time, urllib.request

def say(*args):
    print(*args, flush=True)

def cpu(pid):
    """CPU seconds of a process and whether it has running children."""
    if os.path.isdir('"'"'/proc/self'"'"'):
        ticks, kids = 0, False
        for d in os.listdir('"'"'/proc'"'"'):
            if d.isdigit():
                try:
                    s = open(f'"'"'/proc/{d}/stat'"'"').read().rsplit('"'"')'"'"', 1)[1].split()
                except OSError:
                    continue
                if int(d) == pid:
                    ticks = int(s[11]) + int(s[12])
                elif int(s[1]) == pid and s[0] != '"'"'Z'"'"':
                    kids = True
        return ticks / os.sysconf('"'"'SC_CLK_TCK'"'"'), kids
    t = subprocess.run(['"'"'ps'"'"', '"'"'-o'"'"', '"'"'time='"'"', '"'"'-p'"'"', str(pid)], capture_output=True, text=True).stdout.strip().split('"'"':'"'"')
    kids = subprocess.run(['"'"'pgrep'"'"', '"'"'-P'"'"', str(pid)], capture_output=True).returncode == 0
    return (sum(float(x) * 60 ** n for n, x in enumerate(reversed(t))) if t != ['"'"''"'"'] else 0), kids


class Daemon:
    def __init__(self, root, binary, port, trees):
        self.root, self.binary, self.port, self.store, self.repo = root, binary, port, root / '"'"'store.sqlite'"'"', root / os.environ.get('"'"'FOLDER'"'"', '"'"'repo'"'"')
        for d in ('"'"'home'"'"', '"'"'tmp'"'"', self.repo.name):
            (root / d).mkdir(parents=True)
        config_root, drop = str(root / '"'"'home'"'"'), ('"'"'GORTEX_'"'"', '"'"'GIT_'"'"', '"'"'XDG_'"'"', '"'"'GITHUB_'"'"', '"'"'RUNNER_'"'"', '"'"'ACTIONS_'"'"')
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(drop)}
        for name in ('"'"'GOCACHE'"'"', '"'"'GOMODCACHE'"'"', '"'"'GOPATH'"'"'):
            self.env[name] = subprocess.run(['"'"'go'"'"', '"'"'env'"'"', name], capture_output=True, text=True, check=True).stdout.strip()
        self.env.update({k: config_root for k in ('"'"'XDG_CONFIG_HOME'"'"', '"'"'XDG_CACHE_HOME'"'"', '"'"'XDG_DATA_HOME'"'"', '"'"'XDG_RUNTIME_DIR'"'"')})
        self.env.update(TMPDIR=str(root / '"'"'tmp'"'"'), GORTEX_DAEMON_SOCKET=str(root / '"'"'d.sock'"'"'), GORTEX_DAEMON_PIDFILE=str(root / '"'"'d.pid'"'"'),
                        GORTEX_DAEMON_LOGFILE=str(root / '"'"'daemon.log'"'"'), GORTEX_POTION_DOWNLOAD='"'"'0'"'"', GORTEX_DAEMON_HTTP_TOKEN='"'"'trial-only'"'"')
        self.git('"'"'init'"'"', '"'"'-q'"'"', '"'"'-b'"'"', '"'"'start'"'"', '"'"'.'"'"')
        for branch, tree in reversed(trees):  # the first one stays checked out
            for x in self.repo.iterdir():
                if x.name != '"'"'.git'"'"':
                    shutil.rmtree(x) if x.is_dir() else x.unlink()
            shutil.copytree(tree, self.repo, dirs_exist_ok=True)
            self.git('"'"'checkout'"'"', '"'"'-q'"'"', '"'"'-B'"'"', branch)
            self.git('"'"'add'"'"', '"'"'-A'"'"', '"'"'-f'"'"', '"'"'.'"'"')
            self.git('"'"'commit'"'"', '"'"'-qm'"'"', branch)
        self.log = open(root / '"'"'stdout.txt'"'"', '"'"'w'"'"')
        self.p = subprocess.Popen([binary, '"'"'daemon'"'"', '"'"'start'"'"', '"'"'--backend-path'"'"', str(self.store), '"'"'--http-addr'"'"', f'"'"'127.0.0.1:{port}'"'"'],
                                  cwd=root, env=self.env, stdin=subprocess.DEVNULL, stdout=self.log, stderr=subprocess.STDOUT)
        self.wait(lambda: urllib.request.urlopen(urllib.request.Request(f'"'"'http://127.0.0.1:{port}/v1/health'"'"', headers={'"'"'Authorization'"'"': '"'"'Bearer trial-only'"'"'}), timeout=5).status == 200, '"'"'the daemon did not answer'"'"')
        self.wait(lambda: subprocess.run([binary, '"'"'track'"'"', '"'"'--loading-wait'"'"', '"'"'30m'"'"', str(self.repo)], cwd=self.repo, env=self.env,
                                         stdout=subprocess.DEVNULL, stderr=self.log).returncode == 0, '"'"'the repository could not be tracked'"'"')
        self.settle(15)

    def fail(self, why):
        self.log.flush()
        say(why, '"'"'\n'"'"'.join((self.root / '"'"'stdout.txt'"'"').read_text(errors='"'"'replace'"'"').split('"'"'\n'"'"')[-25:]))
        self.p.poll() is None and self.p.kill()
        sys.exit(1)

    def wait(self, ready, failed, limit=600):
        start = time.time()
        while time.time() - start < limit and self.p.poll() is None:
            try:
                if ready():
                    return
            except OSError:
                pass
            time.sleep(1)
        self.fail(failed)

    def git(self, *a):
        own = ['"'"'-c'"'"', '"'"'user.name=t'"'"', '"'"'-c'"'"', '"'"'user.email=t@example.invalid'"'"', '"'"'-c'"'"', '"'"'core.autocrlf=false'"'"', '"'"'-c'"'"', '"'"'gc.auto=0'"'"', '"'"'-c'"'"', '"'"'maintenance.auto=false'"'"']
        subprocess.run(['"'"'git'"'"', *own, *a], cwd=self.repo, env=self.env, check=True, stdout=subprocess.DEVNULL)

    def settle(self, seconds, limit=1800):
        """Waits until the daemon has no child process and uses less than a fifth of one CPU for that long."""
        time.sleep(4)
        start = began = time.time()
        used, _ = cpu(self.p.pid)
        while time.time() - began < seconds:
            time.sleep(1)
            now, kids = cpu(self.p.pid)
            if now - used > .2 or kids:
                began = time.time()
            used = now
            if self.p.poll() is not None or time.time() - start > limit:
                self.fail('"'"'the daemon stopped or never went idle'"'"')

    def put(self, tree, name):
        """Writes one file of a tree in one step, or removes it."""
        source, target = tree / name, self.repo / name
        if source.exists():
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(source, self.root / '"'"'tmp'"'"' / '"'"'next'"'"')
            os.replace(self.root / '"'"'tmp'"'"' / '"'"'next'"'"', target)
        elif target.exists():
            target.unlink()

    def stop(self):
        if self.p.poll() is None:
            subprocess.run([self.binary, '"'"'daemon'"'"', '"'"'stop'"'"'], cwd=self.repo, env=self.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                self.p.wait(300)
            except subprocess.TimeoutExpired:
                self.p.kill()
        self.log.close()

' >"$LINK_RUN/portable_links.py"
printf '%s' 'from pathlib import Path
import os, sqlite3, subprocess, sys, time, urllib.request
sys.path.insert(0,str(Path(__file__).parent))
from portable_links import Daemon

root = Path(os.environ["LINK_RUN"])
src = root / "source"
src.mkdir()
port = 29588
old = Path("pkg/shapes/box.go")
new = Path("pkg/shapes/moved.go")
box = "package shapes\n\ntype Box struct { Size int }\n"
empty = "package shapes\n\nfunc OriginalPackageFile() {}\n"
files = {
    "go.mod": "module example.test/shapes\n\ngo 1.24\n",
    str(old): box,
    "pkg/shapes/methods.go": "package shapes\n\nfunc (b *Box) Area() int { return b.Size }\n",
    "app/crate.go": "package app\n\ntype Crate struct { Size int }\n\nfunc Room(c Crate) int { return c.Size }\n",
    "app/app.go": '"'"'package app\n\nimport "example.test/shapes/pkg/shapes"\n\nfunc Run(b *shapes.Box) int { return b.Size }\n'"'"',
    "lib/boxes/box.go": "package boxes\n\ntype Box struct { Size int }\n\nfunc Width(b *Box) int { return b.Size }\n",
}
for path, text in files.items():
    f = src / path
    f.parent.mkdir(parents=True, exist_ok=True)
    f.write_text(text)


def snapshot(d, state):
    d.settle(5)
    with sqlite3.connect(d.store.resolve().as_uri()+'"'"'?mode=ro'"'"', uri=True, timeout=30) as graph:
        rows = graph.execute("""SELECT f.text, t.text, e.kind, e.line, e.origin
          FROM edges e JOIN symbol_ids f ON f.key=e.from_key JOIN symbol_ids t ON t.key=e.to_key
          WHERE e.view_gen=0 AND e.kind IN ('"'"'reads'"'"','"'"'writes'"'"','"'"'references'"'"')
          AND (f.text LIKE '"'"'%::Run'"'"' OR f.text LIKE '"'"'%::Room'"'"' OR f.text LIKE '"'"'%::Width'"'"' OR f.text LIKE '"'"'%::Box.Area'"'"')""")
        out = {r for r in rows if '"'"'Size'"'"' in r[1]}
    print('"'"'FIELDS'"'"', d.root.name, state, sorted(out), flush=True)
    return {(r[0].split('"'"'::'"'"')[-1], r[1].split('"'"'repo/'"'"')[-1]) for r in out}


def save(d, file, text):
    next_file = d.root / '"'"'tmp'"'"' / '"'"'next.go'"'"'
    next_file.write_text(text)
    os.replace(next_file, d.repo / file)
    time.sleep(2)


def restart(d, binary):
    d.stop()
    d.binary = binary
    d.log = open(d.root / '"'"'stdout.txt'"'"', '"'"'a'"'"')
    d.p = subprocess.Popen([binary,'"'"'daemon'"'"','"'"'start'"'"','"'"'--backend-path'"'"',str(d.store),'"'"'--http-addr'"'"',f'"'"'127.0.0.1:{port}'"'"'],
                           cwd=d.root,env=d.env,stdin=subprocess.DEVNULL,stdout=d.log,stderr=subprocess.STDOUT)
    url = f'"'"'http://127.0.0.1:{port}/v1/health'"'"'
    request = urllib.request.Request(url,headers={'"'"'Authorization'"'"':'"'"'Bearer trial-only'"'"'})
    d.wait(lambda: urllib.request.urlopen(request,timeout=10).status==200,'"'"'restart did not answer'"'"')


gaps = []
controls = {('"'"'Room'"'"','"'"'app/crate.go::Crate.Size'"'"'),('"'"'Width'"'"','"'"'lib/boxes/box.go::Box.Size'"'"')}
for side in ('"'"'base'"'"','"'"'trial'"'"'):
    binary=str(root/'"'"'bin'"'"'/side)
    for release in ('"'"'current'"'"','"'"'15'"'"','"'"'16'"'"'):
        previous=binary if release=='"'"'current'"'"' else os.environ['"'"'LINK_RELEASE'"'"'+release]
        d=Daemon(root/f'"'"'{side}-{release}'"'"',previous,port,[('"'"'main'"'"',src)])
        try:
            if release!='"'"'current'"'"':
                restart(d,binary)
            initial=snapshot(d,'"'"'initial'"'"')
            assert controls <= initial and ('"'"'Run'"'"','"'"'pkg/shapes/box.go::Box.Size'"'"') in initial, initial
            save(d,old,empty)
            removed=snapshot(d,'"'"'after-remove'"'"')
            assert controls <= removed, removed
            save(d,new,box)
            moved=snapshot(d,'"'"'after-move'"'"')
            restart(d,binary)
            after=snapshot(d,'"'"'after-restart'"'"')
        finally:
            d.stop()
        expected=controls | {('"'"'Run'"'"','"'"'pkg/shapes/moved.go::Box.Size'"'"'),('"'"'Box.Area'"'"','"'"'pkg/shapes/moved.go::Box.Size'"'"')}
        for phase, observed in [('"'"'after-move'"'"',moved),('"'"'after-restart'"'"',after)]:
            if expected != observed:
                gaps.append((side,release,phase,sorted(expected-observed),sorted(observed-expected)))
(src/old).write_text(empty)
(src/new).write_text(box)
for side in ('"'"'base'"'"','"'"'trial'"'"'):
    binary=str(root/'"'"'bin'"'"'/side)
    d=Daemon(root/f'"'"'{side}-fresh-final'"'"',binary,port,[('"'"'main'"'"',src)])
    try:
        observed=snapshot(d,'"'"'fresh-moved'"'"')
    finally:
        d.stop()
    if expected != observed:
        gaps.append((side,'"'"'fresh'"'"','"'"'fresh-moved'"'"',sorted(expected-observed),sorted(observed-expected)))

print('"'"'RESULT WITNESS MISSING/EXTRA'"'"',gaps,flush=True)
' >"$LINK_RUN/field-witness.py"
python3 -I "$LINK_RUN/field-witness.py"
