#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/link-replay"
mkdir -p "$LINK_RUN/base" "$LINK_RUN/trial" "$LINK_RUN/bin"
base=31b705ccfa9dd4ec315c31896d2ccd52262695fb
pr=3575
head=e12199ce6a5c3dede122417460d7e7eadf5fc525
project=mastodon
source=mastodon/mastodon
pin=01cf5c103de6c46b649d4db38b517b51f8bdfb56
printf 'Comparison of main %s with PR %s head %s\n' "$base" "$pr" "$head"
git fetch -q origin "+refs/pull/$pr/head:refs/remotes/pr/$pr"
test "$(git rev-parse "refs/remotes/pr/$pr")" = "$head"
git worktree add -q --detach "$LINK_RUN/base" "$base"
git worktree add -q --detach "$LINK_RUN/trial" "$base"
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$head"
for side in base trial; do
  (cd "$LINK_RUN/$side" && go build -trimpath -buildvcs=false -o "$LINK_RUN/bin/$side" ./cmd/gortex/)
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
import selectors
import shutil
import sqlite3
import subprocess as sp
import sys
import time
import urllib.request

sys.path.insert(0, str(Path(__file__).parent))
from portable_links import Daemon

root = Path(os.environ["LINK_RUN"])
fixture = root / "mastodon"
status = "app/models/status.rb"
interactions = "app/models/concerns/account/interactions.rb"
statuses_controller = "app/controllers/statuses_controller.rb"
accounts_controller = "app/controllers/accounts_controller.rb"
removed_model = "app/models/account.rb"
anchors = (
    (status, "  def reblog?\n"),
    (status, "  def reblog?\n"),
    (interactions, "  def following?(other_account)\n"),
    (interactions, "  def following?(other_account)\n"),
    (statuses_controller, "  def show\n"),
    (accounts_controller, "  def show\n"),
)


def connect(daemon):
    return sqlite3.connect(daemon.store.resolve().as_uri() + '"'"'?mode=ro'"'"', uri=True, timeout=1)


def graph(daemon):
    with connect(daemon) as db:
        return Counter({
            (a,b,kind,file,line): count
            for a,b,kind,file,line,count in db.execute("""
                SELECT f.text,t.text,e.kind,coalesce(p.text, '"'"''"'"'),e.line,count(*)
                FROM edges e JOIN symbol_ids f ON f.key=e.from_key
                             JOIN symbol_ids t ON t.key=e.to_key
                LEFT JOIN edge_paths p ON p.key=e.file_key
                    WHERE e.view_gen=0
                GROUP BY f.text,t.text,e.kind,p.text,e.line
            """)
        })


def settle(daemon, predicate):
    until = time.monotonic() + 180
    while time.monotonic() < until:
        if daemon.p.poll() is not None:
            daemon.fail("daemon stopped during an edit")
        try:
            with connect(daemon) as db:
                pending = db.execute("SELECT EXISTS(SELECT 1 FROM repo_work_outstanding)").fetchone()[0]
                if not pending and predicate(db):
                    daemon.settle(10)
                    return
        except sqlite3.OperationalError:
            pass
        time.sleep(0.25)
    daemon.fail("edited graph state did not settle")


def named(db, file, name):
    return db.execute(
        "SELECT EXISTS(SELECT 1 FROM nodes WHERE view_gen=0 AND file_path=? AND name=?)",
        ("repo/"+file, name),
    ).fetchone()[0]


def edges_for(daemon, search):
    with connect(daemon) as db:
        return db.execute(
            "SELECT count(*) FROM edges e JOIN symbol_ids t ON t.key=e.to_key "
            "WHERE e.view_gen=0 AND e.kind='"'"'calls'"'"' AND t.text=?",
            ("repo/"+search,),
        ).fetchone()[0]


def rpc_client(daemon):
    log = (daemon.root / "edit-client.log").open("a")
    client = sp.Popen([daemon.binary, "mcp", "--proxy", "--tools", "full"],
                      cwd=daemon.repo, env=daemon.env, stdin=sp.PIPE, stdout=sp.PIPE,
                      stderr=log, text=True, bufsize=1)
    seq = 0

    def request(method, params, notification=False):
        nonlocal seq
        seq += 1
        message = {"jsonrpc":"2.0", "method":method, "params":params}
        if not notification:
            message["id"] = seq
        client.stdin.write(json.dumps(message)+"\n")
        client.stdin.flush()
        if notification:
            return
        deadline = time.monotonic()+120
        with selectors.DefaultSelector() as selector:
            selector.register(client.stdout, selectors.EVENT_READ)
            while time.monotonic() < deadline and selector.select(max(0, deadline-time.monotonic())):
                raw = client.stdout.readline()
                if not raw:
                    break
                row = json.loads(raw)
                if row.get("id") == seq:
                    if "error" in row or row.get("result", {}).get("isError"):
                        raise RuntimeError(row)
                    return
        raise TimeoutError(method)

    def close():
        client.stdin.close()
        try:
            client.wait(timeout=15)
        except sp.TimeoutExpired:
            client.kill()
            client.wait()
        log.close()

    request("initialize", {"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"rails-save-check","version":"1.0"}})
    request("notifications/initialized", {}, notification=True)
    return request, close


def edit(daemon, request, file, old, new):
    target = daemon.repo / file
    before = target.read_text(encoding="utf-8")
    assert before.count(old) == 1, (file, old)
    request("tools/call", {"name":"edit_file","arguments":{"path":str(target),"old_string":old,"new_string":new}})
    assert target.read_text(encoding="utf-8") == before.replace(old,new,1), file


def resume(d, binary):
    d.binary = binary
    d.log = (d.root / "stdout.txt").open("a")
    d.p = sp.Popen([binary,"daemon","start","--backend-path",str(d.store),"--http-addr","127.0.0.1:29541"],
                   cwd=d.root,env=d.env,stdin=sp.DEVNULL,stdout=d.log,stderr=sp.STDOUT)
    url = urllib.request.Request("http://127.0.0.1:29541/v1/health", headers={"Authorization":"Bearer trial-only"})
    d.wait(lambda: urllib.request.urlopen(url,timeout=5).status==200,"daemon did not respond after restart")
    settle(d, lambda db: db.execute("SELECT EXISTS(SELECT 1 FROM nodes WHERE view_gen=0)").fetchone()[0])


def difference(label, x, y):
    missing, extra = y-x, x-y
    print("DIFF",label,"missing",missing.total(),"extra",extra.total(),flush=True)
    for word, rows in (("missing",missing),("extra",extra)):
        by_kind=Counter()
        for row, count in rows.items():
            by_kind[row[2]] += count
        print("KINDS",label,word,json.dumps(by_kind),flush=True)
        for row, count in sorted(rows.items())[:35]:
            print("EDGE",label,word,json.dumps([*row,count]),flush=True)
    return missing.total(),extra.total()


def work(side):
    binary = str(root/"bin"/side)
    parent = root/f"rails-{side}"
    d = Daemon(parent,binary,29541,[("snapshot",fixture)])
    try:
        initial = graph(d)
        witnesses = {
            "status":edges_for(d,status+"::Status.reblog?"),
            "concern":edges_for(d,interactions+"::Account::Interactions.following?"),
            "account":edges_for(d,removed_model+"::Account"),
        }
        assert all(witnesses.values()), witnesses
        print("WITNESS",side,json.dumps(witnesses),flush=True)
        request, close = rpc_client(d)
        try:
            for n,(path,anchor) in enumerate(anchors,1):
                name=f"gortex_review_method_{n}"
                edit(d,request,path,anchor,f"  def {name}\n    true\n  end\n\n"+anchor)
                settle(d,lambda db: named(db,path,name))
                print("SAVE",side,n,path,name,flush=True)
            edit(d,request,status,"  def reblog?\n","  def gortex_review_reblog?\n")
            settle(d,lambda db: named(db,status,"gortex_review_reblog?") and not named(db,status,"reblog?"))
            print("SAVE",side,7,status,"renamed method with callers",flush=True)
            edit(d,request,interactions,"  def following?(other_account)\n","  def gortex_review_following?(other_account)\n")
            settle(d,lambda db: named(db,interactions,"gortex_review_following?") and not named(db,interactions,"following?"))
            print("SAVE",side,8,interactions,"renamed method with callers",flush=True)
        finally:
            close()
        model=d.repo/removed_model
        body=model.read_bytes()
        model.unlink()
        settle(d,lambda db: not named(db,removed_model,"Account"))
        print("SAVE",side,9,removed_model,"removed",flush=True)
        deleted=graph(d)
        model.write_bytes(body)
        settle(d,lambda db: named(db,removed_model,"Account"))
        print("SAVE",side,10,removed_model,"restored",flush=True)
        edited=graph(d)
        d.stop()
        resume(d,binary)
        restarted=graph(d)
        d.stop()
        changed=parent/"edited-source"
        shutil.copytree(d.repo,changed,symlinks=True,ignore=shutil.ignore_patterns(".git"))
        fresh=Daemon(parent/"rebuilt",binary,29541,[("snapshot",changed)])
        try:
            final = graph(fresh)
        finally:
            fresh.stop()
        return dict(initial=initial,deleted=deleted,edited=edited,restarted=restarted,final=final)
    finally:
        if d.p.poll() is None:
            d.stop()


baseline,candidate=[work(side) for side in ("base","trial")]
deltas={}
for label,graph_set in (("base",baseline),("trial",candidate)):
    deltas[label]=difference(label+" saved to fresh",graph_set["edited"],graph_set["final"])
    difference(label+" restarted to fresh",graph_set["restarted"],graph_set["final"])
difference("baseline to candidate deleted",candidate["deleted"],baseline["deleted"])
difference("baseline to candidate final fresh",candidate["final"],baseline["final"])
passed=all(pos<=limit for pos,limit in zip(deltas["trial"],deltas["base"]))
print("RESULT rails save gate", "PASS" if passed else "FAIL",json.dumps(deltas),flush=True)
' >"$LINK_RUN/gate3575-rails-saves.py"

fixture "$project" "$source" "$pin"
python3 -I "$LINK_RUN/gate3575-rails-saves.py"
