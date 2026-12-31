#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
test "$RUNNER_OS" = Windows
root=/c/go-platform-link-check
mkdir -p "$root/src"
git config --global core.longpaths true
base=59dac01f89f492b1c5be22ef3a1e0504fe8f1221
pin=728c95d21b8d4dd343e56f85fe895022aa6ec78d
git fetch -q origin +refs/pull/3667/head:refs/remotes/pr/3667
test "$(git rev-parse refs/remotes/pr/3667)" = "$pin"
for side in base trial; do git worktree add -q --detach "$root/$side" "$base"; done
git -C "$root/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$root/trial" rev-parse HEAD^{tree})" = 09413025b5749c2923005e0a874c51a0dbe0dc55
for side in base trial; do
  (cd "$root/$side" && go build -trimpath -buildvcs=false -o "$root/gortex-$side.exe" ./cmd/gortex/)
done
git archive "$base" go.mod go.sum internal/platform | tar -xf - -C "$root/src"
printf '%s' '
from pathlib import Path
import json
import os
import shutil
import sqlite3
import subprocess
import sys
import time

root = Path(sys.argv[1])
file = "repo/internal/platform/process_identity.go"
target_file = "repo/internal/platform/process_identity_windows.go"
cases = [(60, "processBirth"), (71, "processBirthAndRunning")]


def command(argv, cwd, env, timeout=180):
    p = subprocess.run(argv, cwd=cwd, env=env, text=True, capture_output=True,
                       timeout=timeout, errors="replace")
    if p.returncode:
        raise RuntimeError((argv[1:3], p.stdout[-700:], p.stderr[-700:]))
    return p.stdout

def await_startup(exe, repo, scope):
    until = time.monotonic() + 900
    last, diag, saw_status = {}, '"'"''"'"', False
    while time.monotonic() < until:
        result = subprocess.run([exe, '"'"'daemon'"'"', '"'"'status'"'"', '"'"'--format=json'"'"'], cwd=repo, env=scope,
                                text=True, capture_output=True, timeout=60, errors='"'"'replace'"'"')
        if result.returncode == 0:
            try:
                last = json.loads(result.stdout[result.stdout.index('"'"'{'"'"'):])
            except (ValueError, json.JSONDecodeError):
                diag = result.stdout[:500]
            else:
                saw_status = True
                if last.get('"'"'ready'"'"') is True and last.get('"'"'enrichment_complete'"'"') is True:
                    print('"'"'READY FOR TIMING'"'"', {k:v for k,v in last.items() if k in ('"'"'ready'"'"','"'"'enrichment_complete'"'"') or k.startswith('"'"'watch'"'"')}, flush=True)
                    return
        else:
            fresh = (result.stderr or result.stdout).strip().splitlines()[:3]
            if str(fresh) != diag:
                diag = str(fresh)
                print('"'"'STARTUP STATUS'"'"', result.returncode, diag, flush=True)
            if '"'"'unknown flag'"'"' in diag or '"'"'invalid argument'"'"' in diag:
                raise RuntimeError(diag)
        time.sleep(3)
    raise AssertionError(f'"'"'no qualified startup; status_seen={saw_status} last={str(last)[:1800]} detail={diag}'"'"')



def rows(path):
    with sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True, timeout=60) as graph:
        pending = graph.execute("SELECT COUNT(*) FROM repo_work_outstanding").fetchone()[0]
        if pending:
            return None
        return graph.execute("""SELECT f.text,t.text,e.kind,e.line FROM edges e
            JOIN symbol_ids f ON f.key=e.from_key JOIN symbol_ids t ON t.key=e.to_key
            WHERE e.view_gen=0 AND e.kind IN ('"'"'calls'"'"','"'"'arg_of'"'"')
              AND f.text LIKE ? AND e.line IN (60,71)""", (file+"::%",)).fetchall()


def cases_of(rows):
    if rows is None:
        return None
    outcome = {}
    for lineno, function in cases:
        for kind in ("calls", "arg_of"):
            outcome[lineno,kind] = {t for _,t,k,n in rows if n == lineno and k == kind and function in t}
    return outcome


def expected_rows(projection, state):
    if projection is None:
        return False
    for line, fn in cases:
        call = f"{target_file}::{fn}"
        if state == "away":
            if any(t.startswith("repo/internal/platform/process_identity_")
                   for t in projection[line,"calls"] | projection[line,"arg_of"]):
                return False
        elif projection[line,"calls"] != {call} or projection[line,"arg_of"] != {call+"#param:pid"}:
            return False
    return True


def sample(side):
    dest = root / f"case-{side}"
    repo = dest / "repo"
    shutil.copytree(root / "src", repo)
    subprocess.run(["git","init","-q","-b","main"], cwd=repo, check=True)
    subprocess.run(["git","add","-A","-f","."], cwd=repo, check=True)
    subprocess.run(["git","-c","user.name=Validation","-c","user.email=validation@example.invalid","-c","commit.gpgsign=false","commit","-qm","fixture"],cwd=repo,check=True)
    conf = dest / "config"
    (conf / "gortex").mkdir(parents=True)
    (conf / "gortex" / "config.yaml").write_text("watch:\n  enabled: true\n  paths: [\".\"]\n  debounce_ms: 150\n")
    exe = root / f"gortex-{side}.exe"
    scope = {k:v for k,v in os.environ.items() if not k.upper().startswith(("GORTEX_","XDG_","GITHUB_","ACTIONS_","RUNNER_"))}
    for key in ("XDG_CONFIG_HOME","XDG_CACHE_HOME","XDG_DATA_HOME","XDG_RUNTIME_DIR","USERPROFILE","APPDATA","LOCALAPPDATA"):
        scope[key] = str(conf)
    scope.update(GORTEX_DAEMON_PIDFILE=str(dest/"d.pid"), GORTEX_DAEMON_SOCKET=str(dest/"d.sock"),
                 GORTEX_DAEMON_LOGFILE=str(dest/"daemon.log"), GORTEX_POTION_DOWNLOAD="0", GORTEX_GO_TYPES="0",
                 PATH=str(root)+os.pathsep+scope["PATH"])
    store = dest / "store.sqlite"

    def start_client():
        command([exe,"daemon","start","--detach","--backend-path",str(store)],repo,scope,180)

    def verify(state):
        await_startup(exe,repo,scope)
        deadline = time.monotonic() + (80 if side == "trial" else 15)
        projection = None
        while time.monotonic() < deadline:
            try:
                projection = cases_of(rows(store))
                if projection is not None and (side == "base" or expected_rows(projection, state)):
                    break
            except sqlite3.Error:
                pass
            time.sleep(.5)
        for key in sorted(projection or {}):
            print("WITNESS",side,state,*key,sorted(projection[key]),flush=True)
        if side == "trial":
            assert expected_rows(projection,state), (side,state,projection)

    start_client()
    try:
        command([exe,"track","--loading-wait","4m",str(repo)],repo,scope,270)
        verify("fresh")
        caller = repo / file.removeprefix("repo/")
        caller.write_text(caller.read_text()+"\n// Build version save witness.\n")
        time.sleep(8)
        verify("saved")
        target = repo / target_file.removeprefix("repo/")
        prior = target.read_bytes()
        target.unlink()
        time.sleep(8)
        verify("away")
        target.write_bytes(prior)
        time.sleep(8)
        verify("restored")
        command([exe,"daemon","stop"],repo,scope,350)
        start_client()
        verify("restart")
    finally:
        failing = sys.exc_info()[0] is not None
        if failing and (dest / "daemon.log").exists():
            lines = (dest / "daemon.log").read_text(errors="replace").splitlines()
            print("FIXTURE LOG", side, *lines[-25:], sep=chr(10), flush=True)
        try:
            command([exe,"daemon","stop"],repo,scope,60)
        except Exception as stop_error:
            if not failing:
                raise
            print("FIXTURE CLEANUP", side, str(stop_error), flush=True)


for side in ("base","trial"):
    sample(side)
print("RESULT Windows real platform call and parameter parity replay completed",flush=True)
' >"$root/lifecycle.py"
python -I "$root/lifecycle.py" "$root"
