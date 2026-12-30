"""Collect package-local Go profiles. Keep the default and database runs separate."""
import argparse
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
MODULES = ("dsp", "ssp", "dmp", "identity", "console")
CORE = {"console", "identity", "identity/rbac", "identity/schain", "identity/audience", "identity/requestauth", "identity/securehttp", "identity/vast"}
for module, packages in {
    "dsp": "adapter/http assets control conversion decision domain lease prediction snapshot targeting valkey",
    "ssp": "adapter/http auction control dmp domain ledger limiter netguard noticeoutbox quality render runtime snapshot token valkey",
    "dmp": "adapter/http application/consent authn control domain gate internalapi retention revocation snapshot valkey",
}.items():
    CORE.update(f"{module}/internal/{module}/{p}" for p in packages.split())


def collect(folder, integration):
    flags = ["go", "test", "-count=1", "-covermode=atomic"]
    services = ("DSP_MARIADB_TEST_DSN", "SSP_MARIADB_TEST_DSN", "DMP_CLICKHOUSE_TEST_ADDR",
                "DSP_VALKEY_TEST_ADDR", "DMP_VALKEY_TEST_ADDR", "SSP_VALKEY_TEST_ADDR")
    if not integration and any(os.getenv(key) for key in (*services, "OTEL_TEST_JAEGER_URL")):
        raise SystemExit("Unset integration endpoints before measuring default unit coverage")
    if integration:
        for var in services:
            if not os.getenv(var):
                raise SystemExit(f"Missing isolated test setting: {var}")
        runs = [("integration", ROOT, ["-race", "-tags=integration", "-v",
                                       "./dmp/...", "./dsp/...", "./ssp/..."])]
    else:
        runs = [(m, ROOT / m, ["./..."]) for m in MODULES]
    for name, cwd, args in runs:
        log = folder / f"{name}.log"
        with log.open("w") as out:
            result = subprocess.run([*flags, f"-coverprofile={folder / name}.out", *args],
                                    cwd=cwd, stdout=out, stderr=subprocess.STDOUT, check=False)
        if result.returncode or (integration and "--- SKIP:" in log.read_text()):
            raise SystemExit(f"Failed or skipped integration test, or failed unit test: {log}")


def summarize(folder):
    totals = {}
    for profile in sorted(folder.glob("*.out")):
        for line in profile.read_text().splitlines()[1:]:
            location, statements, count = line.split()
            package = location.split("open-ads/", 1)[1].rsplit("/", 1)[0]
            for key in (package, "module:" + package.split("/")[0], "total"):
                hit, size = totals.get(key, (0, 0))
                totals[key] = hit + int(statements) * (int(count) > 0), size + int(statements)
    return totals


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--integration", action="store_true")
    parser.add_argument("--check", action="store_true", help="fail below 85%% in any core package")
    args = parser.parse_args()
    folder = Path(tempfile.mkdtemp(prefix="open-ads-cover-"))
    print(folder, flush=True)
    collect(folder, args.integration)
    totals = summarize(folder)
    required = {p for p in CORE if not args.integration or p.split("/")[0] in ("ssp", "dsp", "dmp")}
    failed = []
    for key in sorted(required | totals.keys()):
        hit, size = totals.get(key, (0, 0))
        if key in required and (not size or hit * 100 < size * 85):
            failed.append(key)
        pct = f"{hit * 100 / size:.2f}%" if size else "missing"
        print(key, f"{hit}/{size}", pct, "BELOW" if key in failed else "")
    print(f"Core packages meeting 85%: {len(required)-len(failed)}/{len(required)}")
    if args.check and failed:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
