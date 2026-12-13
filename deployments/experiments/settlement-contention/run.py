#!/usr/bin/env python3
"""Run the database contention comparison in disposable local Docker containers."""

import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import time

from restart import restart


IMAGES = {
    'pgx': 'postgres@sha256:f8b826440669ad283328d2ac8326682539eddd91867904ad5abf4ec19269d241',
    'mysql': 'mariadb@sha256:88ac718dafee1e8fb415233c04f314f3c3866af99177ce25d436106c62090461',
}
CASES = [('hot', 1, '0s'), ('spread', 64, '0s'), ('hot_hold', 1, '400ms'), ('spread_hold', 64, '400ms'),
         ('account_hold', 1, '400ms')]


def command(*args, **options):
    return subprocess.run(args, check=True, text=True, stdout=subprocess.PIPE, **options).stdout.strip()


def compare(binary, output, rounds, seconds, drivers, selected_cases, reservations, tuning, allocated):
    variants = [(n, 1, False) for n in reservations]
    if tuning:
        variants = [(4, s, a) for s in (1, 4) for a in (False, True)]
    if allocated:
        variants = [(4, 4, True)]
    images = {driver: IMAGES[driver] for driver in drivers}
    selected = [case for case in CASES if case[0] in selected_cases]
    metadata = {'docker': command('docker', 'info', '--format', '{{.Architecture}} {{.NCPU}} {{.MemTotal}}'),
                'driver_images': images, 'cases': selected_cases, 'variants': variants, 'rounds': rounds, 'seconds': seconds}
    (output / 'environment.json').write_text(json.dumps(metadata, indent=2) + '\n')
    for round_number in range(1, rounds + 1):
        order = tuple(images) if round_number % 2 else tuple(reversed(images))
        cases = selected if round_number % 2 else list(reversed(selected))
        for driver in order:
            password = secrets.token_hex(24)
            name = 'openads-pg-contention-' + secrets.token_hex(6)
            env_file = output / (name + '.env')
            if driver == 'pgx':
                env_file.write_text(f'POSTGRES_PASSWORD={password}\n')
                port = '5432'
                ready = ('pg_isready', '-h', '127.0.0.1', '-U', 'postgres')
            else:
                env_file.write_text(f'MARIADB_ROOT_PASSWORD={password}\nMARIADB_ROOT_HOST=%\n')
                port = '3306'
                ready = ('sh', '-c', 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -h 127.0.0.1 -uroot -Nse "SELECT 1"')
            container = command('docker', 'run', '-d', '--name', name, '--env-file', str(env_file),
                                '-p', f'127.0.0.1::{port}', IMAGES[driver], timeout=180)
            try:
                for _ in range(60):
                    probe = subprocess.run(['docker', 'exec', container, *ready], capture_output=True, timeout=5)
                    if probe.returncode == 0:
                        break
                    time.sleep(1)
                else:
                    raise RuntimeError(f'{driver} did not become ready')
                address = command('docker', 'port', container, f'{port}/tcp')
                if not address.startswith('127.0.0.1:'):
                    raise RuntimeError('experiment database must be bound to IPv4 loopback')
                limits = variants if round_number % 2 else variants[::-1]
                for case, accounts, hold, (limit, shards, atomic) in [(*c, n) for c in cases for n in limits]:
                    suffix = f'_win{limit}' if limit else ''
                    if tuning:
                        suffix += f'_s{shards}_a{int(atomic)}'
                    database = 'poc_' + case + suffix
                    if driver == 'pgx':
                        command('docker', 'exec', container, 'psql', '-U', 'postgres', '-v', 'ON_ERROR_STOP=1',
                                '-c', 'CREATE DATABASE ' + database)
                        dsn = f'postgres://postgres:{password}@{address}/{database}?sslmode=disable&default_query_exec_mode=exec'
                    else:
                        command('docker', 'exec', container, 'sh', '-c',
                                'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -uroot -e "$1"', 'sh',
                                'CREATE DATABASE ' + database)
                        dsn = f'root:{password}@tcp({address})/{database}?interpolateParams=true'
                    report = json.loads(command(str(binary), '-driver', driver, '-seconds', str(seconds), '-accounts',
                                                str(accounts), '-hold', hold, '-win-conns', str(limit), '-shards', str(shards),
                                                '-atomic=' + str(atomic).lower(), '-allocated=' + str(allocated).lower(),
                                                '-account-hold=' + str(case == 'account_hold').lower(), input=dsn, timeout=seconds+50))
                    if allocated and case == cases[-1][0]:
                        report.update(restart(command, driver, container, database, ready))
                    report.update(round=round_number, case=case)
                    (output / f'{round_number}-{driver}-{case}{suffix}.json').write_text(json.dumps(report, indent=2) + '\n')
                    print(round_number, driver, case + suffix, 'settlements', report['settled_rows'], 'wins', report['win_rows'],
                          'pool waits', sum(pool['count'] for pool in report['pool_waits']), flush=True)
                    if not report['ledger_consistent'] or not report['row_identity_consistent']:
                        raise RuntimeError('synthetic reconciliation failed')
                    if any(report[kind]['attempts'] != seconds * 300 or report[kind]['outside'] for kind in ('settlement', 'win')):
                        raise RuntimeError('load generator missed the planned window')
            finally:
                command('docker', 'rm', '-f', '-v', container, timeout=30)
                env_file.unlink()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--rounds', type=int, choices=[1, 2], default=2)
    parser.add_argument('--seconds', type=int, choices=range(2,61), default=20)
    parser.add_argument('--driver', choices=IMAGES, action='append')
    parser.add_argument('--case', choices=[case[0] for case in CASES], action='append')
    group = parser.add_mutually_exclusive_group()
    group.add_argument('--allocated', action='store_true', help='fixed preallocation and periodic projection')
    group.add_argument('--tuning', action='store_true', help='compare lease shards and conditional updates with 12+4')
    group.add_argument('--pool-comparison', action='store_true', help='compare shared, 12+4 and 8+8')
    args = parser.parse_args()
    if args.allocated:
        args.case = args.case or ['hot', 'hot_hold', 'account_hold']
        if args.seconds % 2 or any(c.startswith('spread') for c in args.case):
            parser.error('allocation requires even seconds and a single account')
    os.umask(0o077)
    args.output.mkdir(mode=0o700)
    compare(args.binary.resolve(), args.output, args.rounds, args.seconds,
            args.driver or list(IMAGES), args.case or [case[0] for case in CASES if case[0] != 'account_hold'],
            [0, 4, 8] if args.pool_comparison else [0], args.tuning, args.allocated)
