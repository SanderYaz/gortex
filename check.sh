#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/commons-receiver-links"
mkdir -p "$LINK_RUN/bin" "$LINK_RUN/commons-lang"
base=39ee5ecfaed91200dd9fc1113c1b347d1ccded24
pin=385efca70b134ce2dc54c24758ee0c8bced1f928
git fetch -q origin +refs/pull/3591/head:refs/remotes/pr/3591
test "$(git rev-parse refs/remotes/pr/3591)" = "$pin"
for side in base trial; do git worktree add -q --detach "$LINK_RUN/$side" "$base"; done
git -C "$LINK_RUN/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$LINK_RUN/trial" rev-parse HEAD^{tree})" = c3cb54b9b9af8a1a53106a98b5e32b03ad92087a
for side in base trial; do
  (cd "$LINK_RUN/$side" && go build -trimpath -buildvcs=false -o "$LINK_RUN/bin/$side" ./cmd/gortex/)
done
fixture=562de6e40e0742f471adefcf05bd4b273d995028
curl -fsSL --retry 2 "https://codeload.github.com/apache/commons-lang/tar.gz/$fixture" -o "$LINK_RUN/fixture.tgz"
gzip -dc "$LINK_RUN/fixture.tgz" > "$LINK_RUN/fixture.tar"
test "$(git get-tar-commit-id < "$LINK_RUN/fixture.tar")" = "$fixture"
tar -xf "$LINK_RUN/fixture.tar" --strip-components=1 -C "$LINK_RUN/commons-lang"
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
import json, os, sqlite3, subprocess, sys, time, urllib.request
sys.path.insert(0,str(Path(__file__).parent))
import portable_links as L

root=Path(os.environ['"'"'LINK_RUN'"'"']); src=root/'"'"'commons-lang'"'"'
port=29563
caller=Path('"'"'src/test/java/org/apache/commons/lang3/AnnotationUtilsTest.java'"'"')
removed=Path('"'"'src/main/java/org/apache/commons/lang3/StringUtils.java'"'"')
instance='"'"'annotation.hashCode(), AnnotationUtils.hashCode(annotation)'"'"'
static='"'"'AnnotationUtils.hashCode(annotation), annotation.hashCode()'"'"'
original=(src/caller).read_text()
lines=[i for i,line in enumerate(original.splitlines(),1) if instance in line]
assert {617,632,638}.issubset(lines), lines
static_first=original.replace(instance,static)


def start(d):
    d.log=open(d.root/'"'"'stdout.txt'"'"','"'"'a'"'"')
    d.p=subprocess.Popen([d.binary,'"'"'daemon'"'"','"'"'start'"'"','"'"'--backend-path'"'"',str(d.store),'"'"'--http-addr'"'"',f'"'"'127.0.0.1:{port}'"'"'],cwd=d.root,env=d.env,stdin=subprocess.DEVNULL,stdout=d.log,stderr=subprocess.STDOUT)
    d.wait(lambda: urllib.request.urlopen(urllib.request.Request(f'"'"'http://127.0.0.1:{port}/v1/health'"'"',headers={'"'"'Authorization'"'"':'"'"'Bearer trial-only'"'"'}),timeout=10).status==200,'"'"'restart did not answer'"'"')


def snapshot(d,label,stage):
    d.settle(12)
    q='"'"''"'"''"'"'SELECT f.text, t.text, e.kind, e.line, e.origin,
         CASE WHEN json_valid(e.meta) THEN json_extract(e.meta, "$.receiver_name") END,
         CASE WHEN json_valid(e.meta) THEN json_extract(e.meta, "$.receiver_type") END
         FROM edges e JOIN symbol_ids f ON f.key=e.from_key JOIN symbol_ids t ON t.key=e.to_key
         WHERE e.kind IN ("calls","tests") AND e.view_gen=0 AND f.text LIKE "%AnnotationUtilsTest.java::%"'"'"''"'"''"'"'
    with sqlite3.connect(d.store.resolve().as_uri()+'"'"'?mode=ro'"'"',uri=True,timeout=60) as con:
        owed=con.execute('"'"'SELECT count(*) FROM repo_work_outstanding'"'"').fetchone()[0]
        if owed:
            time.sleep(8)
            d.settle(12)
            owed=con.execute('"'"'SELECT count(*) FROM repo_work_outstanding'"'"').fetchone()[0]; assert not owed,owed
        rows=[r for r in con.execute(q) if r[3] in lines and '"'"'hashCode'"'"' in r[1]]
    print('"'"'STAGE'"'"',label,stage,json.dumps(sorted(rows,key=str)),flush=True)
    return rows


def save(d,file,text):
    tmp=d.root/'"'"'tmp'"'"'/'"'"'next'"'"'
    tmp.write_bytes(text)
    os.replace(tmp,d.repo/file)
    time.sleep(3)


def correct(rows):
    return {r[3] for r in rows if '"'"'AnnotationUtils.java::'"'"' in r[1] and r[1].endswith('"'"'.hashCode'"'"') and r[4] in ('"'"'ast_resolved'"'"','"'"'lsp_resolved'"'"','"'"'lsp_dispatch'"'"')}


gaps=[]
for side in ('"'"'base'"'"','"'"'trial'"'"'):
    path=str(root/'"'"'bin'"'"'/side)
    for order, text in (('"'"'instance-first'"'"',original),('"'"'static-first'"'"',static_first)):
        (src/caller).write_text(text)
        label=f'"'"'{side}-{order}'"'"'
        d=L.Daemon(root/label,path,port,[('"'"'main'"'"',src)])
        try:
            snap={'"'"'fresh'"'"':snapshot(d,label,'"'"'fresh'"'"')}
            save(d,caller,(text+'"'"'\n// review-save witness\n'"'"').encode()); snap['"'"'comment-save'"'"']=snapshot(d,label,'"'"'comment-save'"'"')
            saved=(d.repo/removed).read_bytes()
            (d.repo/removed).unlink(); time.sleep(3); snap['"'"'away'"'"']=snapshot(d,label,'"'"'away'"'"')
            save(d,removed,saved); snap['"'"'restored'"'"']=snapshot(d,label,'"'"'restored'"'"')
            d.stop(); start(d); snap['"'"'restart'"'"']=snapshot(d,label,'"'"'restart'"'"')
        finally: d.stop()
        for stage,rows in snap.items():
            missing={617,632,638}-correct(rows)
            if missing: gaps.append((label,stage,sorted(missing)))
print('"'"'RESULT WITNESSES'"'"',json.dumps(gaps),flush=True)
assert not gaps, gaps
' >"$LINK_RUN/shared-receivers-commons.py"
python3 -I "$LINK_RUN/shared-receivers-commons.py"
