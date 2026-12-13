"""Paired monitor benchmarks. Python 3.12+, Git, Go, and a local airgate-sdk.

Set AIRGATE_BENCH_POSTGRES to a disposable local lib/pq key=value DSN for SQL.
Uses only session-local tables. Never runs application bootstrap or migrations.
"""
import argparse
import os
from pathlib import Path
import re
import shutil
from statistics import median
import subprocess
import tarfile
import tempfile


BACKEND = Path(__file__).resolve().parents[1]
ROOT = BACKEND.parents[1]
COMMON = ["internal/app/monitor/record_benchmark_test.go",
          "internal/infra/store/monitor_postgres_benchmark_test.go"]


def build(source, out, env, sql):
    targets = [("app", "./internal/app/monitor")]
    if sql:
        targets.append(("store", "./internal/infra/store"))
    for name, package in targets:
        subprocess.run(["go", "test", "-c", "-o", out / (name + ".exe"), package],
                       cwd=source, env=env, check=True)


def measure(out, env, sql, duration):
    tests = [("app", 1, "^(BenchmarkMonitorRecord|BenchmarkRequestTraceEnqueue|BenchmarkRequestTracePersist)$"),
             ("app", 8, "^BenchmarkMonitorParallel$")]
    if sql:
        tests.append(("store", 1, "^BenchmarkMonitor(Postgres|Views)$"))
    result = {}
    for name, cpus, pattern in tests:
        cmd = [out / (name + ".exe"), "-test.run=^$", "-test.bench=" + pattern,
               "-test.benchmem", f"-test.cpu={cpus}", "-test.benchtime=" + duration]
        text = subprocess.check_output(cmd, env=env, text=True)
        for line in text.splitlines():
            if not line.startswith("Benchmark"):
                continue
            fields = line.split()
            key = re.sub(r"-\d+$", "", fields[0]).removeprefix("Benchmark")
            result[key] = tuple(float(fields[fields.index(unit) - 1])
                                for unit in ("ns/op", "B/op", "allocs/op"))
    return result


def compare(samples, sql):
    keys = ["MonitorRecord/Success", "MonitorRecord/Rejected", "MonitorRecord/Failed",
            "MonitorParallel", "RequestTraceEnqueue/64KiB", "RequestTraceEnqueue/1024KiB",
            "RequestTracePersist/64KiB", "RequestTracePersist/1024KiB"]
    pairs = [(k, k) for k in keys]
    if sql:
        pairs.extend([("MonitorPostgres/Summary", "MonitorPostgres/Summary"),
                      ("MonitorPostgres/List50", "MonitorViews/Compact50"),
                      ("MonitorPostgres/Insert100", "MonitorPostgres/Insert100")])

    def values(side, key):
        return tuple(map(median, zip(*(sample[key] for sample in samples[side]))))

    print(f"{'benchmark':32} {'base ns':>12} {'new ns':>12} {'delta':>8}  B/op base->new   allocs base->new")
    failures = []
    for before, after in pairs:
        old, new = values("base", before), values("new", after)
        delta = new[0] / old[0] - 1
        print(f"{after:32} {old[0]:12g} {new[0]:12g} {delta:+8.1%}  "
              f"{old[1]:.0f}->{new[1]:.0f}  {old[2]:.0f}->{new[2]:.0f}")
        if delta > -0.05:
            failures.append(after)
    if sql:
        # These return ledger facts that the pre-redesign endpoint never read.
        for key in ("MonitorPostgres/List50", "MonitorViews/Timeline"):
            print(f"{key:32} {'n/a':>12} {values('new', key)[0]:12g}  (includes execution journal)")
    if failures:
        raise SystemExit("Less than 5% faster in median ns/op: " + ", ".join(failures))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", default="41782e51")
    parser.add_argument("--rounds", type=int, default=5)
    parser.add_argument("--duration", default="300ms")
    args = parser.parse_args()
    if args.rounds < 3:
        parser.error("use at least three rounds")
    sql = bool(os.getenv("AIRGATE_BENCH_POSTGRES"))
    cache = ROOT / ".gocache"
    cache.mkdir(exist_ok=True)
    env = dict(os.environ, GOCACHE=str(cache))
    tmp = ROOT / "tmp"
    tmp.mkdir(exist_ok=True)
    samples = {"base": [], "new": []}
    with tempfile.TemporaryDirectory(prefix="monitor-perf-", dir=tmp) as work:
        work = Path(work)
        base = work / "base"
        base.mkdir()
        (work / "new").mkdir()
        archive = work / "base.tar"
        subprocess.run(["git", "archive", "-o", archive, args.base, "backend"],
                       cwd=BACKEND.parent, check=True)
        with tarfile.open(archive) as tar:
            tar.extractall(base, filter="data")
        for path in COMMON:
            shutil.copyfile(BACKEND / path, base / "backend" / path)
        subprocess.run(["go", "work", "init", "./backend", ROOT / "airgate-sdk"],
                       env=dict(env, GOWORK="off"), cwd=base, check=True)
        for side, source in [("base", base / "backend"), ("new", BACKEND)]:
            build(source, work / side, dict(env, GOWORK=str(source.parent / "go.work")), sql)
        for i in range(args.rounds):
            print(f"pair {i+1}/{args.rounds}, postgres={sql}", flush=True)
            for side in (("base", "new") if i % 2 == 0 else ("new", "base")):
                samples[side].append(measure(work / side, env, sql, args.duration))
    compare(samples, sql)


if __name__ == "__main__":
    main()
