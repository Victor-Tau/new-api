#!/usr/bin/env python3
"""Partition the root Go module without maintaining a list of allowed tests."""
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

# Large packages share mutable globals. Split them across test processes,
# keeping every subtest of a top-level test in the same process.
LARGE = {"controller": 4, "model": 3, "router": 1, "service": 1}
OTHER = 4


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


def execute(package, index, binary):
    count = LARGE[package]
    os.chdir(package)
    # Ask Go's generated test binary so build tags, external tests, fuzz seeds
    # and runnable examples match this exact build. -list also runs TestMain.
    output = subprocess.check_output([binary, "-test.list=."], text=True)
    tests = [s for s in output.splitlines() if re.fullmatch(r"(Test|Example|Fuzz)\w*", s)]
    if len(tests) < count or len(set(tests)) != len(tests):
        raise ValueError("expected distinct runnable tests for each shard")
    # Each worker uses the same test program with its own package globals
    # and testdb allocates a fresh schema for each fixture, including TestMain.
    workers = 3 if package in ("controller", "router") else 2
    lanes = split_tests(tests, count * workers)
    groups = [names for names in lanes[index::count] if names]
    print(f"Running {sum(map(len, groups))}/{len(tests)} top-level tests", flush=True)
    args = ["-test.v", "-test.timeout=10m", "-test.count=1", "-test.paniconexit0"]
    processes = [
        subprocess.Popen([binary, *args, "-test.run=^(" + "|".join(names) + ")$"])
        for names in groups
    ]
    codes = [process.wait() for process in processes]
    if any(codes):
        raise SystemExit(1)


def build_tests(directory, packages):
    # Full vet runs independently over the entire module in the same workflow.
    subprocess.run([
        "go", "test", "-vet=off", "-ldflags=-s -w", "-c", "-o", str(directory) + "/",
        *("./" + name for name in packages),
    ], check=True)


def main():
    if sys.argv[1] == "matrix":
        print(json.dumps([
            {"package": package, "index": i + 1}
            for package, count in {**LARGE, "other": OTHER}.items()
            for i in range(count)
        ]))
        return
    if sys.argv[1] == "build":
        build_tests(sys.argv[2], LARGE)
        return

    package, index = sys.argv[1], int(sys.argv[2]) - 1
    if package == "other":
        module = subprocess.check_output(["go", "list", "-m"], text=True).strip()
        # Group packages with test binaries together before striping them
        # across runners. Packages without tests still participate in go test.
        listing = subprocess.check_output([
            "go", "list", "-f",
            "{{if or .TestGoFiles .XTestGoFiles}}1{{else}}0{{end}} {{.ImportPath}}",
            "./...",
        ], text=True)
        large = {module + "/" + name for name in LARGE}
        packages = [line.split()[1] for line in sorted(listing.splitlines())]
        others = [name for name in packages if name not in large]
        subprocess.run([
            "go", "test", "-vet=off", "-count=1", "-ldflags=-s -w",
            *select(others, index, OTHER),
        ], check=True)
        return

    if package not in LARGE or not 0 <= index < LARGE[package]:
        raise ValueError("unknown package or shard")
    if len(sys.argv) == 4:
        execute(package, index, Path(sys.argv[3]).resolve() / (package + ".test"))
    else:
        with tempfile.TemporaryDirectory() as directory:
            build_tests(directory, [package])
            execute(package, index, Path(directory) / (package + ".test"))


if __name__ == "__main__":
    os.environ["GOWORK"] = "off"
    main()
