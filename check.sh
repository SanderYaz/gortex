#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
export LINK_RUN="$RUNNER_TEMP/link-replay"
mkdir -p "$LINK_RUN/base" "$LINK_RUN/trial" "$LINK_RUN/bin"
base=31b705ccfa9dd4ec315c31896d2ccd52262695fb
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
from pathlib import Path
import shutil
import sqlite3
import statistics
import subprocess as sp
import sys
import time
import urllib.request

sys.path.insert(0, str(Path(__file__).parent))
from portable_links import Daemon, cpu

root, fixture, project, pass_name = sys.argv[1:]
root, fixture = Path(root), Path(fixture)
binaries = {name: str(root / "bin" / name) for name in ("base", "trial")}


class TimedDaemon(Daemon):
    def __init__(self, path, binary, configured):
        self.configured = configured
        self.track_started = None
        super().__init__(path, binary, 29541, [("snapshot", fixture)])

    def wait(self, ready, failed, limit=600):
        if failed == "the repository could not be tracked":
            if self.configured:
                return
            self.track_started = time.monotonic()
        return super().wait(ready, failed, limit)

    def settle(self, seconds, limit=1800):
        """Return the first idle mark in a continuous quiet window."""
        begin = time.monotonic()
        quiet_since = None
        last, _ = cpu(self.p.pid)
        while time.monotonic() - begin < limit and self.p.poll() is None:
            time.sleep(0.25)
            now = time.monotonic()
            used, kids = cpu(self.p.pid)
            try:
                with self.db() as db:
                    count = db.execute("SELECT EXISTS(SELECT 1 FROM nodes WHERE view_gen=0)").fetchone()[0]
                    owed = db.execute("SELECT EXISTS(SELECT 1 FROM repo_work_outstanding)").fetchone()[0]
            except sqlite3.Error:
                count, owed = 0, 1
            if count and not owed and not kids and used - last <= 0.05:
                if quiet_since is None:
                    quiet_since = now
                if now - quiet_since >= seconds:
                    self.ended = quiet_since
                    return
            else:
                quiet_since = None
            last = used
        self.fail("the repository did not become quiet")

    def git(self, *args):
        super().git(*args)
        if self.configured and args == ("commit", "-qm", "snapshot"):
            configured = self.root / "home" / "gortex" / "config.yaml"
            configured.parent.mkdir(parents=True, exist_ok=True)
            configured.write_text("repos:\n  - path: " + json.dumps(str(self.repo)) + "\n")

    def db(self):
        return sqlite3.connect(self.store.resolve().as_uri() + '"'"'?mode=ro'"'"', uri=True, timeout=1)

    def edges(self):
        with self.db() as db:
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

    def phase(self):
        log = (self.root / "stdout.txt").read_text(errors="replace")
        for line in reversed(log.splitlines()):
            if "global pass: framework dispatch synthesis" not in line:
                continue
            row = json.loads(line)
            for item in row.get("per_synthesizer", ()):
                if item["name"] == pass_name:
                    return item
        raise RuntimeError(f"No {pass_name} global pass row for {project}")


def run(side, label, mode, graph=False):
    scratch = root / f"arm-{side}-{label}-{mode}"
    daemon = None
    try:
        daemon = TimedDaemon(scratch, binaries[side], configured=mode == "global")
        if mode == "global":
            result = daemon.phase()
            if result.get("edges", 0) <= 0:
                raise RuntimeError(f"{label} {side} {mode} indexed no {pass_name} links")
        else:
            assert daemon.track_started is not None
            result = round(daemon.ended - daemon.track_started, 4)
        return result, daemon.edges() if graph else None
    finally:
        if daemon is not None:
            daemon.stop()
        shutil.rmtree(scratch, ignore_errors=True)


def report_set(label, comparison):
    print("DIFF", label, "total", comparison.total(), "kinds", dict(Counter(
        {kind: sum(n for row, n in comparison.items() if row[2] == kind)
         for kind in sorted({row[2] for row in comparison})}
    )), flush=True)
    for row, count in sorted(comparison.items())[:40]:
        print("EDGE", label, json.dumps([*row, count]), flush=True)


measurements = []
graphs = {}
for pair in range(1, 6):
    turns = ("base", "trial") if pair % 2 else ("trial", "base")
    measured = {}
    for mode in ("track", "global"):
        for side in turns:
            sample, graph = run(side, str(pair), mode, graph=mode == "track" and pair == 1)
            measured[mode, side] = sample
            if graph is not None:
                graphs[side] = graph
            print("PAIR", pair, mode, side, json.dumps(sample), flush=True)
    measurements.append(measured)

base, trial = graphs["base"], graphs["trial"]
if base != trial:
    _, control = run("base", "repeat", "track", graph=True)
    report_set("fresh missing", base - trial)
    report_set("fresh extra", trial - base)
    report_set("baseline missing on repeat", base - control)
    report_set("baseline extra on repeat", control - base)
    report_set("missing after baseline control", (base - trial) - (base - control))
    report_set("extra after baseline control", (trial - base) - (control - base))
else:
    print("DIFF identical fresh graph", base.total(), flush=True)

median = statistics.median
wall_ratio = median([x["track","trial"] / x["track","base"] for x in measurements])
b = [x["global","base"]["ms"] for x in measurements]
p = [x["global","trial"]["ms"] for x in measurements]
phase_ratio = median([candidate / reference if reference else float("inf") for reference, candidate in zip(b,p)])
delta = median(p) - median(b)
paired_delta = median([candidate-reference for reference,candidate in zip(b,p)])
if median(b) < 100 and (delta < 10) != (paired_delta < 10) and phase_ratio > 1.05:
    stage = "NEEDS_REVIEW"
else:
    stage = "PASS" if phase_ratio <= 1.05 or (median(b) < 100 and delta < 10) else "FAIL"
print("RESULT", json.dumps({
    "project":project, "pass":pass_name, "whole_median_pair_ratio":wall_ratio,
    "whole_gate":"PASS" if wall_ratio <= 1.02 else "FAIL",
    "phase_median_pair_ratio":phase_ratio, "phase_main_median_ms":median(b), "phase_trial_median_ms":median(p),
    "phase_paired_median_delta_ms":paired_delta, "phase_gate":stage,
}), flush=True)
' >"$LINK_RUN/gate3575-paired.py"

fixture "$project" "$source" "$pin"
python3 -I "$LINK_RUN/gate3575-paired.py" "$LINK_RUN" "$LINK_RUN/$project" "$project" "$pass"
