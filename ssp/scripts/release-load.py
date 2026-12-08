#!/usr/bin/env python3
"""Prepare and run a 300 QPS release load scenario against a local sandbox."""

import argparse
import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import uuid
from datetime import datetime, timezone

ROOT = Path(__file__).resolve().parents[2]
QPS = 300
NAMESPACE = "publisher-account-v1"
PROVIDER = "dmp-provider-01"
SEGMENT = "seg-tech-enthusiasts"


class Sandbox:
    def __init__(self, container):
        self.container = container
        self.connections = {}
        self.tokens = {name: os.environ.get(f"{name.upper()}_ADMIN_TOKEN", "")
                       for name in ("ssp", "dsp", "dmp")}
        self.internal_token = os.environ.get("DMP_INTERNAL_TOKEN", "")

    def post(self, port, path, payload, expected, *, token="", origin=""):
        if port not in self.connections:
            self.connections[port] = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
        connection = self.connections[port]
        headers = {"Content-Type": "application/json"}
        if token:
            headers["Authorization"] = "Bearer " + token
        if origin:
            headers["Origin"] = origin
        connection.request("POST", path, json.dumps(payload), headers)
        response = connection.getresponse()
        data = response.read()
        if response.status not in expected:
            raise RuntimeError(f"{path}: HTTP {response.status}, expected {expected}")
        return json.loads(data) if data else {}

    def sql(self, query):
        result = subprocess.run(
            ["docker", "exec", "-i", self.container, "sh", "-c",
             'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mariadb -uroot -NB'],
            input=query + ";\n", text=True, capture_output=True, check=True,
        )
        return result.stdout.strip()

    def metrics(self, port):
        connection = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
        try:
            connection.request("GET", "/metrics")
            response = connection.getresponse()
            data = response.read().decode()
            if response.status != 200:
                raise RuntimeError(f"metrics on port {port}: HTTP {response.status}")
            metrics = {}
            for line in data.splitlines():
                if line.startswith("open_ads_"):
                    name, value = line.rsplit(maxsplit=1)
                    metrics[name] = float(value)
            return metrics
        finally:
            connection.close()


def item(body, expect, group):
    return {"body": body, "expect": expect, "group": group}


def fresh_token():
    return uuid.uuid4().hex + uuid.uuid4().hex


def id_literal(value):
    if not re.fullmatch(r"[0-9a-f]{32}", value):
        raise RuntimeError("unexpected synthetic identity format")
    return f"UNHEX('{value}')"


def ad_request(fixture):
    return {"placement_id": fixture["placement"],
            "slot": {"id": "leaderboard", "width": 728, "height": 90},
            "page": {"origin": fixture["origin"], "path": "/demo"}}


def bid_request(fixture, matched):
    host = fixture["origin"].removeprefix("https://") if matched else "unmatched.test"
    return {"id": uuid.uuid4().hex, "imp": [{"id": "1", "banner": {"w": 728, "h": 90}}],
            "site": {"domain": host, "page": f"https://{host}/demo"}, "cur": ["USD"], "tmax": 80}


def wait_for_fixture(sandbox, scenario, fixture):
    for _ in range(30):
        if scenario in ("sdk", "fanout", "impression", "replay", "outbox"):
            result = sandbox.post(8080, "/sdk/v1/ad-requests", ad_request(fixture), (200,),
                                  origin=fixture["origin"])
            if result.get("status") == "filled":
                return
        else:
            result = sandbox.post(8081, "/openrtb2/bid", bid_request(fixture, True), (200,))
            if result.get("seatbid"):
                return
        time.sleep(1)
    raise RuntimeError("published fixture did not produce a bid before the load window")


def seed_audiences(sandbox):
    if not sandbox.tokens["dmp"] or not sandbox.internal_token:
        raise RuntimeError("set DMP_ADMIN_TOKEN and DMP_INTERNAL_TOKEN")
    admin = sandbox.tokens["dmp"]
    sandbox.post(8082, "/admin/v1/namespaces", {
        "id": NAMESPACE, "display_name": "Publisher account", "hashing_algorithm": "hmac-sha256",
        "subject_key_version": 1, "retention_months": 3,
    }, (201, 409), token=admin)
    sandbox.post(8082, "/admin/v1/providers", {
        "id": PROVIDER, "display_name": "Sandbox provider", "namespace": NAMESPACE, "license_version": "sandbox-v1",
    }, (201, 409), token=admin)
    sandbox.post(8082, "/admin/v1/segments", {
        "id": SEGMENT, "provider_id": PROVIDER, "name": SEGMENT,
    }, (201, 409), token=admin)
    hit, revoked, miss = [fresh_token() for _ in range(3)]
    checksum = hashlib.sha256("".join(f"{token}\t1\t{SEGMENT}\n" for token in sorted([hit, revoked])).encode()).hexdigest()

    def internal(path, body=None, status=(200,)):
        return sandbox.post(8082, "/internal/v1" + path, body or {}, status, token=sandbox.internal_token)

    started = time.monotonic()
    snapshot = internal("/snapshots", {
        "provider_id": PROVIDER, "namespace": NAMESPACE, "schema_version": 1,
        "source_version": "release-load-" + uuid.uuid4().hex, "expected_rows": 2, "expected_checksum": checksum,
    }, (201,))["snapshot_id"]
    internal(f"/snapshots/{snapshot}/rows", {"rows": [
        {"subject_token": token, "subject_key_version": 1, "segment_ids": [SEGMENT]} for token in (hit, revoked)
    ]})
    internal(f"/snapshots/{snapshot}/verify")
    internal(f"/snapshots/{snapshot}/publish")
    snapshot_ms = (time.monotonic() - started) * 1000
    started = time.monotonic()
    receipt = internal("/identity:revoke", {
        "namespace": NAMESPACE, "subject_tokens": [{"token": revoked, "key_version": 1}],
    }, (202,))
    if receipt.get("online_status") != "denied":
        raise RuntimeError("revoked audience fixture is not ready")
    return [(hit, "segments", "hit"), (miss, "empty", "miss"), (revoked, "empty", "revoked")], {
        "snapshot_rows": 2, "snapshot_import_verify_publish_ms": snapshot_ms,
        "revocation_ms": (time.monotonic() - started) * 1000,
    }


def prepare(sandbox, scenario, fixture, count, preparation=None):
    if scenario.startswith("resolve"):
        audience, seed_metrics = seed_audiences(sandbox)
        if scenario != "resolve":
            audience = [entry for entry in audience if entry[2] == scenario.removeprefix("resolve-")]
        tenant = os.environ.get("DMP_TENANT_ID", "tenant-default")
        return [item({"tenant_id": tenant, "namespace": NAMESPACE, "provider_id": PROVIDER,
                      "subject_token": token}, outcome, group)
                for token, outcome, group in (audience[i % len(audience)] for i in range(count))], [], seed_metrics

    if scenario in ("bid", "bid-no-match"):
        matched = scenario == "bid"
        return [item(bid_request(fixture, matched), "bid" if matched else "no_bid", scenario)
                for _ in range(count)], [], {}

    cases, auction_ids = [], []
    if preparation is None:
        preparation = {}
    preparation.update(ad_requests=0, no_fills=0)
    for index in range(count):
        if scenario in ("impression", "replay", "outbox"):
            for _ in range(3):
                preparation["ad_requests"] += 1
                response = sandbox.post(8080, "/sdk/v1/ad-requests", ad_request(fixture), (200,),
                                        origin=fixture["origin"])
                if response.get("status") == "filled":
                    break
                if response.get("status") != "no_fill":
                    raise RuntimeError("unexpected SDK response while preparing signed exposure")
                preparation["no_fills"] += 1
            if response.get("status") != "filled":
                raise RuntimeError(f"prepared {index}/{count} valid exposures; placement did not fill")
            body = {"event_token": response["ad"]["event_token"], "event_id": uuid.uuid4().hex}
            auction_ids.append(response["diagnostics"]["auction_id"])
            expect = "accepted"
            if scenario == "replay":
                original = sandbox.post(8080, "/sdk/v1/impressions", body, (202,))
                if original.get("status") != "accepted":
                    raise RuntimeError("could not seed original impression")
                expect = "duplicate"
            cases.append(item(body, expect, "impression"))
        elif scenario == "settlement":
            request = bid_request(fixture, True)
            response = sandbox.post(8081, "/openrtb2/bid", request, (200,))
            if not response.get("seatbid"):
                raise RuntimeError(f"prepared {index}/{count} valid reservations; DSP did not bid")
            bid = response["seatbid"][0]["bid"][0]
            auction_ids.append(request["id"])
            cases.append(item({
                "event_id": uuid.uuid4().hex, "source_event_key": fresh_token(),
                "auction_id": request["id"], "imp_id": bid["impid"], "bid_id": bid["id"],
                "reservation_ref": bid["ext"]["reservation_ref"], "amount_micros": fixture["amount_micros"],
                "currency": response["cur"],
            }, "settled", "settlement"))
        if index % 500 == 499:
            print(f"prepared {index + 1}/{count} signed fixtures", file=sys.stderr)
    return cases, auction_ids, preparation


def ledger_counts(sandbox, ids, settlement_only):
    literals = ",".join(map(id_literal, ids))
    # Convert hex to the actual auction ID representation without injecting SQL strings.
    scope = f"UNHEX(auction_id) IN ({literals})"
    spend = f"""SELECT COUNT(*), COALESCE(SUM(s.amount_micros),0)
        FROM dsp_db.advertiser_spend_ledger s JOIN dsp_db.dsp_delivery_event e
        ON s.tenant_id=e.tenant_id AND s.source_event_id=e.event_id
        WHERE UNHEX(e.auction_id) IN ({literals}) AND s.entry_type='billable'"""
    statements = [spend]
    if not settlement_only:
        statements.extend([
            f"SELECT COUNT(*),COALESCE(SUM(amount_micros),0) FROM ssp_db.publisher_payable_ledger WHERE {scope} AND entry_type='billable'",
            f"SELECT COUNT(*) FROM ssp_db.ssp_delivery_event WHERE {scope}",
            f"""SELECT COUNT(*),COALESCE(SUM(status='delivered'),0),
                COALESCE(SUM(status IN ('quarantined','rejected')),0),
                COALESCE(MAX(IF(status IN ('pending','sending'),TIMESTAMPDIFF(SECOND,occurred_at,UTC_TIMESTAMP()),0)),0),
                COALESCE(SUM(attempt_count),0)
                FROM ssp_db.ssp_billable_outbox WHERE {scope}""",
        ])
    rows = [list(map(int, line.split())) for line in sandbox.sql(";".join(statements)).splitlines()]
    result = dict(zip(("spend", "payable", "events", "outbox"), rows))
    if not settlement_only:
        result["outbox"] = dict(zip(
            ("created", "delivered", "quarantined_or_rejected", "oldest_pending_seconds", "attempts"),
            result["outbox"],
        ))
        outbox = result["outbox"]
        outbox["pending"] = outbox["created"] - outbox["delivered"] - outbox["quarantined_or_rejected"]
    return result


def run_load(binary, workdir, scenario, fixture, duration, cases, max_p99, container=None, max_p95=None):
    command = [str(binary), "-qps", str(QPS), "-duration", f"{duration}s"]
    if scenario in ("sdk", "fanout"):
        command += ["-placement", fixture["placement"], "-origin", fixture["origin"]]
    else:
        kind = "impression" if scenario in ("replay", "outbox") else scenario.split("-", 1)[0]
        corpus = workdir / "requests.json"
        corpus.write_text(json.dumps({"kind": kind, "cases": cases}))
        command += ["-scenario", str(corpus)]
    if container:
        remote = subprocess.check_output(
            ["docker", "exec", container, "mktemp", "-d", "/tmp/openads-load.XXXXXXXX"], text=True,
        ).strip()
        if not re.fullmatch(r"/tmp/openads-load\.[A-Za-z0-9]+", remote):
            raise RuntimeError("unexpected container temporary directory")
        try:
            subprocess.run(["docker", "cp", str(binary), f"{container}:{remote}/sdk-load"], check=True)
            command[0] = f"{remote}/sdk-load"
            if "-scenario" in command:
                index = command.index("-scenario") + 1
                subprocess.run(["docker", "cp", command[index], f"{container}:{remote}/requests.json"], check=True)
                command[index] = f"{remote}/requests.json"
            load = json.loads(subprocess.check_output(["docker", "exec", container, *command], text=True))
        finally:
            cleanup = subprocess.run(["docker", "exec", container, "rm", "-rf", "--", remote],
                                     capture_output=True)
        if cleanup.returncode != 0:
            load["cleanup_error"] = "sandbox load temporary files could not be removed"
    else:
        load = json.loads(subprocess.check_output(command, text=True))
    checks = {
        "sent_target": load["sent"] == QPS * duration,
        "written_target": load["written_in_window"] == QPS * duration,
        "no_transport_errors": not load["transport_errors"],
        "no_unexpected_responses": not any(key in load["outcomes"] for key in ("unexpected_response", "request_error", "transport_error")),
        "expected_outcomes": all(group["mismatched"] == 0 for group in load["groups"].values()),
    }
    if container:
        checks["load_cleanup_succeeded"] = "cleanup_error" not in load
    if scenario in ("sdk", "fanout"):
        checks["p95_p99"] = load["p95_ms"] <= 100 and load["p99_ms"] <= 100
        checks["produced_filled_ads"] = load["outcomes"].get("filled", 0) > 0
    if max_p99 is not None:
        checks["component_p99"] = load["p99_ms"] <= max_p99
    if max_p95 is not None:
        checks["component_p95"] = load["p95_ms"] <= max_p95
    return load, checks


def wait_for_empty_outbox(sandbox, timeout):
    started = time.monotonic()
    while True:
        pending = int(sandbox.sql(
            "SELECT COUNT(*) FROM ssp_db.ssp_billable_outbox WHERE status IN ('pending','sending')"
        ))
        if pending == 0:
            return round(time.monotonic() - started, 3)
        if time.monotonic() - started >= timeout:
            raise RuntimeError(f"outbox already contains {pending} pending items before the load window")
        time.sleep(1)


def drain(sandbox, ids, scenario, deadline, amount):
    started = time.monotonic()
    history = []
    while True:
        counts = ledger_counts(sandbox, ids, scenario == "settlement")
        elapsed = time.monotonic() - started
        history.append({"seconds_after_load": round(elapsed, 3), **counts})
        if scenario == "settlement":
            complete = counts["spend"] == [len(ids), len(ids) * amount]
        else:
            complete = (counts["outbox"]["created"] == len(ids)
                        and counts["payable"] == [len(ids), len(ids) * amount]
                        and counts["events"] == [len(ids)])
            if scenario in ("outbox", "replay"):
                complete = (complete and counts["outbox"]["delivered"] == len(ids)
                            and counts["outbox"]["quarantined_or_rejected"] == 0
                            and counts["spend"] == counts["payable"])
        if complete or elapsed >= deadline:
            return complete, history
        time.sleep(1)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scenario", choices=("sdk", "fanout", "bid", "bid-no-match", "resolve", "resolve-hit", "resolve-miss", "resolve-revoked", "impression", "replay", "outbox", "settlement"))
    parser.add_argument("--fixture", type=Path, help="file exported by filled-path; required except resolve")
    parser.add_argument("--mariadb-container", required=True, help="local sandbox MariaDB container for ledger and fan-out checks")
    parser.add_argument("--duration", type=int, default=20, help="seconds at 300 QPS")
    parser.add_argument("--drain-timeout", type=int, default=60, help="maximum seconds for asynchronous reconciliation")
    parser.add_argument("--max-p99-ms", type=float, help="approved per-component P99 limit")
    parser.add_argument("--max-p95-ms", type=float, help="approved per-component P95 limit")
    parser.add_argument("--max-end-backlog", type=int, help="approved maximum pending outbox items at the end of load")
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--load-container", help="run the Linux load generator inside the local sandbox application container")
    args = parser.parse_args()
    if args.duration <= 0 or args.drain_timeout < 0 or (args.max_p99_ms is not None and (not math.isfinite(args.max_p99_ms) or args.max_p99_ms <= 0)):
        parser.error("duration and finite P99 limit must be positive; drain timeout must be nonnegative")
    if args.max_p95_ms is not None and (not math.isfinite(args.max_p95_ms) or args.max_p95_ms <= 0
                                      or (args.max_p99_ms is not None and args.max_p95_ms > args.max_p99_ms)):
        parser.error("P95 limit must be finite, positive and no greater than P99")
    if args.max_end_backlog is not None and (args.scenario != "outbox" or args.max_end_backlog < 0):
        parser.error("--max-end-backlog requires the outbox scenario and a nonnegative value")
    if not args.scenario.startswith("resolve") and not args.fixture:
        parser.error("--fixture is required except for resolve")

    fixture_path = args.fixture.resolve() if args.fixture else None
    args.report = args.report.resolve()
    os.chdir(ROOT)
    sandbox = Sandbox(args.mariadb_container)
    ports = {"bid": (8081,), "settlement": (8081,), "resolve": (8082,)}.get(args.scenario.split("-", 1)[0], (8080, 8081))
    report = {"scenario": args.scenario, "target_qps": QPS, "duration_seconds": args.duration,
              "component_p99_limit_ms": args.max_p99_ms, "component_p95_limit_ms": args.max_p95_ms,
              "drain_timeout_seconds": args.drain_timeout,
              "max_end_backlog": args.max_end_backlog,
              "load_container": args.load_container,
              "setup": {},
              "revision": os.environ.get("OPENADS_GATE_REVISION") or subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip(),
              "started_at": datetime.now(timezone.utc).isoformat(), "status": "failed"}
    try:
        with tempfile.TemporaryDirectory(prefix="openads-release-load-") as path:
            directory = Path(path)
            binary = directory / "sdk-load"
            build_env = os.environ.copy()
            if args.load_container:
                architecture = subprocess.check_output(
                    ["docker", "exec", args.load_container, "uname", "-m"], text=True,
                ).strip()
                if architecture not in ("aarch64", "x86_64"):
                    raise RuntimeError(f"unsupported sandbox architecture {architecture}")
                build_env.update(GOOS="linux", GOARCH={"aarch64": "arm64", "x86_64": "amd64"}[architecture], CGO_ENABLED="0")
            subprocess.run(["go", "build", "-o", binary, "./ssp/scripts/sdk-load"], env=build_env, check=True)
            fixture = json.loads(fixture_path.read_text()) if args.fixture else {}
            if args.scenario in ("sdk", "fanout"):
                expected = 1 if args.scenario == "sdk" else 2
                if int(sandbox.sql("SELECT COUNT(*) FROM ssp_db.dsp_endpoint WHERE status='active'")) != expected:
                    raise RuntimeError(f"expected {expected} active DSP endpoints")
                wait_for_fixture(sandbox, args.scenario, fixture)
                cases, ids, setup = [], [], {}
            else:
                if args.scenario == "outbox":
                    report["initial_outbox_drain_seconds"] = wait_for_empty_outbox(sandbox, args.drain_timeout)
                if args.scenario in ("bid", "impression", "replay", "outbox", "settlement"):
                    wait_for_fixture(sandbox, args.scenario, fixture)
                cases, ids, setup = prepare(sandbox, args.scenario, fixture, QPS * args.duration, report["setup"])
            report["setup"] = setup
            if args.scenario == "replay":
                complete, history = drain(sandbox, ids, "replay", args.drain_timeout, fixture["amount_micros"])
                report["preparation_reconciliation"] = history
                if not complete:
                    raise RuntimeError("original exposures did not reconcile before replay")
            before = {port: sandbox.metrics(port) for port in ports}
            report["load"], report["checks"] = run_load(
                binary, directory, args.scenario, fixture, args.duration, cases, args.max_p99_ms, args.load_container,
                max_p95=args.max_p95_ms)
            after = {port: sandbox.metrics(port) for port in ports}
            report["metrics_delta"] = {
                port: {key: round(value - before[port].get(key, 0), 9) for key, value in after[port].items()}
                for port in ports
            }
            if args.scenario in ("sdk", "fanout"):
                metrics = report["metrics_delta"][8080]
                report["checks"]["expected_fanout"] = metrics["open_ads_ssp_dsp_calls_total"] == expected * report["load"]["sent"]
                report["checks"]["no_bidder_errors"] = (
                    metrics["open_ads_ssp_dsp_errors_total"] == metrics["open_ads_ssp_dsp_timeouts_total"] == 0)
            if ids:
                complete, history = drain(sandbox, ids, args.scenario, args.drain_timeout, fixture["amount_micros"])
                report["drain"] = history
                report["checks"]["ledger_reconciled"] = complete
                if args.scenario == "outbox" and args.max_end_backlog is not None:
                    report["checks"]["end_backlog_within_limit"] = (
                        history[0]["outbox"]["pending"] <= args.max_end_backlog)
            report["status"] = "passed" if all(report["checks"].values()) else "failed"
    except (OSError, RuntimeError, ValueError, KeyError, http.client.HTTPException, subprocess.CalledProcessError) as error:
        report["error"] = str(error)
    finally:
        for connection in sandbox.connections.values():
            connection.close()
        report["finished_at"] = datetime.now(timezone.utc).isoformat()
        args.report.write_text(json.dumps(report, indent=2) + "\n")
        print(f'{args.scenario}: {report["status"]} ({args.report})')
    return 0 if report["status"] == "passed" else 1


if __name__ == "__main__":
    sys.exit(main())
