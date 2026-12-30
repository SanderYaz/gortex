#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/link-replay"
mkdir -p "$LINK_RUN/base" "$LINK_RUN/trial" "$LINK_RUN/bin"
base=39ee5ecfaed91200dd9fc1113c1b347d1ccded24
pr=3575
head=e12199ce6a5c3dede122417460d7e7eadf5fc525
case "$PART" in
  1) project=grpc; source=grpc/grpc-go; pin=a25e0fe9530f67e361a17bf95fcdbb62c5af1d9a; pass=grpc-stub ;;
  2) project=microservices; source=GoogleCloudPlatform/microservices-demo; pin=bcd27649343f6282bdf18deb3c4ede339ace7e4e; pass=grpc-stub ;;
  3) project=mastodon; source=mastodon/mastodon; pin=01cf5c103de6c46b649d4db38b517b51f8bdfb56; pass=rails-resolve ;;
  *) exit 2 ;;
esac
printf 'Comparison of main %s with PR %s head %s\n' "$base" "$pr" "$head"
git fetch -q origin "+refs/pull/$pr/head:refs/remotes/pr/$pr"
test "$(git rev-parse "refs/remotes/pr/$pr")" = "$head"
git worktree add -q --detach "$LINK_RUN/base" "$base"
git worktree add -q --detach "$LINK_RUN/trial" "$base"
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$head"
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
fixture() {
  local project=$1 repo=$2 pin=$3
  local dest="$LINK_RUN/$project"
  mkdir -p "$dest"
  curl -fsSL --retry 2 "https://codeload.github.com/$repo/tar.gz/$pin" -o "$dest/source.tgz"
  gzip -dc "$dest/source.tgz" > "$dest/source.tar"
  test "$(git get-tar-commit-id < "$dest/source.tar")" = "$pin"
  tar -xf "$dest/source.tar" -C "$dest" --strip-components=1 --exclude='source.tar' --exclude='source.tgz'
  rm "$dest/source.tgz" "$dest/source.tar"
}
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
            shutil.copytree(tree, self.repo, dirs_exist_ok=True, symlinks=True)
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
printf '%s' 'from collections import Counter
import json
import os
from pathlib import Path
import sqlite3
import subprocess as sp
import sys
import time
import urllib.request

sys.path.insert(0,str(Path(__file__).parent))
from portable_links import Daemon

root = Path(os.environ["LINK_RUN"])
project = sys.argv[1]
fixture = root / project
port = 29541


def store_edges(d):
    with sqlite3.connect(d.store.resolve().as_uri()+'"'"'?mode=ro'"'"', uri=True, timeout=1) as db:
        return Counter(
            {(a,b,k,f,l):count for a,b,k,f,l,count in db.execute("""
                SELECT f.text,t.text,e.kind,coalesce(p.text,'"'"''"'"'),e.line,count(*)
                FROM edges e JOIN symbol_ids f ON f.key=e.from_key
                             JOIN symbol_ids t ON t.key=e.to_key
                LEFT JOIN edge_paths p ON p.key=e.file_key
                WHERE e.view_gen=0 GROUP BY f.text,t.text,e.kind,p.text,e.line
            """)}
        )


def settled(d):
    until=time.monotonic()+300
    while d.p.poll() is None and time.monotonic()<until:
        try:
            with sqlite3.connect(d.store.resolve().as_uri()+'"'"'?mode=ro'"'"',uri=True,timeout=1) as db:
                pending=db.execute("SELECT EXISTS(SELECT 1 FROM repo_work_outstanding)").fetchone()[0]
                present=db.execute("SELECT EXISTS(SELECT 1 FROM nodes WHERE view_gen=0)").fetchone()[0]
            if present and not pending:
                d.settle(12)
                return
        except sqlite3.OperationalError:
            pass
        time.sleep(1)
    d.fail("outstanding work did not finish")


def fresh(side, binary):
    d=Daemon(root/f"{side}-fresh",binary,port,[("snapshot",fixture)])
    try:
        settled(d)
        return store_edges(d)
    finally:
        d.stop()


def upgrade(side,binary,release):
    old=os.environ[f"LINK_RELEASE{release}"]
    d=Daemon(root/f"{side}-{release}",old,port,[("snapshot",fixture)])
    d.stop()
    d.binary=binary
    d.log=(d.root/"stdout.txt").open("a")
    d.p=sp.Popen([binary,"daemon","start","--backend-path",str(d.store),"--http-addr",f"127.0.0.1:{port}"],
                 cwd=d.root,env=d.env,stdin=sp.DEVNULL,stdout=d.log,stderr=sp.STDOUT)
    url=urllib.request.Request(f"http://127.0.0.1:{port}/v1/health",headers={"Authorization":"Bearer trial-only"})
    try:
        d.wait(lambda:urllib.request.urlopen(url,timeout=5).status==200,"upgraded daemon did not answer")
        settled(d)
        return store_edges(d)
    finally:
        d.stop()


def count(label, rows):
    kinds=Counter()
    for row,n in rows.items():
        kinds[row[2]]+=n
    print("DIFF",project,label,rows.total(),json.dumps(kinds),flush=True)
    for row,n in sorted(rows.items())[:35]:
        print("EDGE",project,label,json.dumps([*row,n]),flush=True)


fresh_graphs={}
for side in ("base","trial"):
    fresh_graphs[side]=fresh(side,str(root/"bin"/side))
for release in (15,16):
    b=upgrade("base",str(root/"bin/base"),release)
    t=upgrade("trial",str(root/"bin/trial"),release)
    bm,be=fresh_graphs["base"]-b,b-fresh_graphs["base"]
    tm,te=fresh_graphs["trial"]-t,t-fresh_graphs["trial"]
    for side, direction, rows in (("base","missing",bm),("base","extra",be),("trial","missing",tm),
                                  ("trial","extra",te),("trial-only","missing",tm-bm),("trial-only","extra",te-be)):
        count(f"v0.64.{release} {side} {direction}",rows)
    print("RESULT",project,f"v0.64.{release}",json.dumps({
        "trial_only_missing":(tm-bm).total(),"trial_only_extra":(te-be).total(),
        "upgraded_graphs_identical":b==t,
    }),flush=True)
' >"$LINK_RUN/gate3575-upgrades.py"
fixture "$project" "$source" "$pin"
python3 -I "$LINK_RUN/gate3575-upgrades.py" "$project"
