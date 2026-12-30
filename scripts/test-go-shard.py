#!/usr/bin/env python3
"""Partition the root Go module without maintaining a list of allowed tests."""
import os
import re
import shlex
import subprocess
import sys
from pathlib import Path

# Large packages share mutable globals. Split them across test processes,
# keeping every subtest of a top-level test in the same process.
LARGE = {"controller": 5, "model": 3, "router": 2, "service": 1}


def select(items, index, count):
    if not 0 <= index < count <= len(items):
        raise ValueError(f"invalid partition {index + 1}/{count} for {len(items)} items")
    return items[index::count]


# Relative cost of fresh/upgrade pairs, in units of ordinary top-level tests.
# An unknown name always runs, with the default weight.
WEIGHTS = {
    "TestReferralDatabaseMatrix": 80,
    "TestVIPDatabaseLifecycle": 40,
    "TestInvoiceMigrationAndReservations": 35,
    "TestSiteSchemaMatrix": 30,
    "TestAuditDatabaseMatrix": 35,
    "TestRetailLegacyKeyPriceAndRelay": 20,
}


def split_tests(tests, count):
    lanes = [[] for _ in range(count)]
    costs = [0] * count
    for name in sorted(tests, key=lambda name: -WEIGHTS.get(name, 1)):
        lane = costs.index(min(costs))
        lanes[lane].append(name)
        costs[lane] += WEIGHTS.get(name, 1)
    return lanes


def execute(index, count, binary, *args):
    # Ask Go's generated test binary so build tags, external tests, fuzz seeds
    # and runnable examples match this exact build. -list also runs TestMain.
    output = subprocess.check_output([binary, "-test.list=."], text=True)
    tests = [s for s in output.splitlines() if re.fullmatch(r"(Test|Example|Fuzz)\w*", s)]
    if len(tests) < count or len(set(tests)) != len(tests):
        raise ValueError("expected distinct runnable tests for each shard")
    # Both processes share one link step. Each uses its own package globals
    # and testdb allocates a fresh schema for each fixture, including TestMain.
    lanes = split_tests(tests, count * 2)
    groups = [names for names in lanes[index::count] if names]
    print(f"Running {sum(map(len, groups))}/{len(tests)} top-level tests", flush=True)
    processes = [
        subprocess.Popen([binary, *args, "-test.run=^(" + "|".join(names) + ")$"])
        for names in groups
    ]
    codes = [process.wait() for process in processes]
    if any(codes):
        raise SystemExit(1)


def main(index, count):
    # go vet runs independently over the entire module in the same workflow.
    cmd = ["go", "test", "-vet=off", "-count=1", "-ldflags=-s -w"]
    if not 0 <= index < count or count <= sum(LARGE.values()):
        raise ValueError("matrix must cover large packages and at least one remaining shard")
    for package, shards in LARGE.items():
        if index < shards:
            wrapper = shlex.join([
                sys.executable, str(Path(__file__).resolve()), "exec", str(index), str(shards)
            ])
            os.execvp("go", [*cmd, "-v", "-exec", wrapper, "./" + package])
        index -= shards
        count -= shards
    module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
    packages = subprocess.check_output(["go", "list", "./..."], text=True).splitlines()
    others = sorted(set(packages) - {module + "/" + name for name in LARGE})
    os.execvp("go", [*cmd, *select(others, index, count)])


if __name__ == "__main__":
    os.environ["GOWORK"] = "off"
    if sys.argv[1] == "exec":
        execute(int(sys.argv[2]), int(sys.argv[3]), *sys.argv[4:])
    else:
        main(int(sys.argv[1]) - 1, int(sys.argv[2]))
