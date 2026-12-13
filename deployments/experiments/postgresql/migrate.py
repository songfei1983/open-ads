"""PG-02 disposable two-engine schema, migration and rollback rehearsal."""
import argparse
import contextlib
import hashlib
import json
from pathlib import Path
import re
import secrets
import subprocess
import time

from transactions import check_transactions

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
PG = 'postgres@sha256:f8b826440669ad283328d2ac8326682539eddd91867904ad5abf4ec19269d241'
MY = 'mariadb@sha256:88ac718dafee1e8fb415233c04f314f3c3866af99177ce25d436106c62090461'


def run(*args, data='', check=True, timeout=120):
    result = subprocess.run(args, input=data, capture_output=True, text=True, timeout=timeout)
    if check and result.returncode:
        raise RuntimeError(result.stderr[-1500:])
    return result


@contextlib.contextmanager
def database(image, sql_timeout=120):
    pg = image == PG
    variable = 'POSTGRES_PASSWORD' if pg else 'MARIADB_ROOT_PASSWORD'
    import os
    container = subprocess.run(['docker', 'run', '-d', '--network', 'none', '-e', variable, image],
                               env={**os.environ, variable: secrets.token_hex(24)}, capture_output=True,
                               text=True, check=True).stdout.strip()

    def execute(sql, db=None, user=None, fail=False):
        if pg:
            args = ['psql', '-XqAt', '-F', '\t', '-v', 'ON_ERROR_STOP=1', '-U', user or 'postgres',
                    '-d', db or 'postgres']
        else:
            args = ['sh', '-c', 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -uroot -NB --raw "$@"', 'sh']
            if db:
                args.append(db)
        result = run('docker', 'exec', '-i', container, *args, data=sql, check=not fail, timeout=sql_timeout)
        if fail:
            if result.returncode == 0 or fail not in result.stderr:
                raise RuntimeError('unexpected rejection result: ' + result.stderr[-500:])
            return ''
        return result.stdout.rstrip('\n')

    try:
        for _ in range(90):
            try:
                if run('docker', 'exec', container, 'cat', '/proc/1/comm').stdout.strip() in ('postgres', 'mariadbd', 'mysqld') and execute('SELECT 1;') == '1':
                    break
            except RuntimeError:
                pass
            time.sleep(1)
        else:
            raise RuntimeError('database not ready')
        yield execute
    finally:
        run('docker', 'rm', '-fv', container)


def literal(value, binary, pg):
    if value is None:
        return 'NULL'
    if binary:
        return f"decode('{value}', 'hex')" if pg else f"UNHEX('{value}')"
    return "'" + value.replace("'", "''") + "'"


def seed(name, kind, nullable):
    if nullable == 'YES' and name != 'reverses_entry_id':
        return None
    if name == 'reverses_entry_id':
        return None
    if kind.startswith(('binary', 'varbinary')):
        return '00ff' + 'ab' * (min(32, int(re.search(r'\d+', kind)[0])) - 2)
    if name in ('budget_limit_micros', 'daily_budget_micros', 'lifetime_budget_micros'):
        return '90000000'
    if name == 'version' and 'unsigned' in kind:
        return '18446744073709551615'
    if kind.startswith('datetime'):
        return '2026-12-13 00:00:00.123456'
    if kind == 'date':
        return '2026-12-13'
    if 'int' in kind:
        return '1'
    if kind in ('json', 'longtext'):
        return '{"item":1}'
    return {'entry_type': 'billable', 'action': 'reversal', 'status': 'pending',
            'display_name': "東京's", 'currency': 'JPY'}.get(name, 'x')


def insert(table, columns, rows, pg):
    values = []
    for row in rows:
        fields = [literal(v, binary, pg) for v, (_, binary) in zip(row, columns, strict=True)]
        values.append('(' + ','.join(fields) + ')')
    return f"INSERT INTO {table} ({','.join(n for n,_ in columns)}) VALUES " + ','.join(values) + ';'


def read(execute, db, table, fields, pg):
    expressions = []
    for name, binary in fields:
        if binary:
            expr = f"encode({name},'hex')" if pg else f'LOWER(HEX({name}))'
        elif pg and name in ('runtime_managed', 'runtime_install_attempted'):
            expr = name + '::int::text'
        else:
            expr = name + '::text' if pg else 'CAST(' + name + ' AS CHAR)'
        expressions.append(f"COALESCE({expr},'~')")
    text = execute("SELECT " + ','.join(expressions) + ' FROM ' + table + ';', db)
    return sorted([[None if v == '~' else v for v in r.split('\t')] for r in text.splitlines()],
                  key=lambda x: json.dumps(x))


def require(value, message):
    if not value:
        raise RuntimeError(message)


def exercise(my, pg, service):
    schema = (HERE / (service + '.sql')).read_text()
    tables = re.findall(r'^CREATE TABLE (\w+)', schema, re.M)
    source = '\n'.join(p.read_text() for p in sorted((ROOT / service / 'migrations').glob('*.up.sql')))
    pg(f'CREATE ROLE {service}_owner; CREATE ROLE {service}_app LOGIN; CREATE DATABASE {service} OWNER {service}_owner;')
    pg(f'REVOKE ALL ON DATABASE {service} FROM PUBLIC; GRANT CONNECT ON DATABASE {service} TO {service}_app;')
    pg(f'SET ROLE {service}_owner;\n' + schema + f'\nGRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA public TO {service}_app;', service)
    for db in (service, service + '_rollback'):
        my(f'CREATE DATABASE {db} CHARACTER SET utf8mb4;')
        my(source, db)
    info = my("SELECT table_name,column_name,column_type,is_nullable FROM information_schema.columns "
              f"WHERE table_schema='{service}' ORDER BY table_name,ordinal_position;")
    cols = {}
    seeds = []
    for line in info.splitlines():
        table, name, kind, nullable = line.split('\t')
        require(re.fullmatch('[a-z_][a-z_0-9]*', name), name)
        cols.setdefault(table, []).append((name, kind.startswith(('binary', 'varbinary'))))
        seeds.append((table, seed(name, kind, nullable)))
    require(set(cols) == set(tables), 'source schema mismatch')
    actual = pg("SELECT table_name,column_name FROM information_schema.columns WHERE table_schema='public';", service)
    require(set(actual.splitlines()) == {t+'\t'+n for t in tables for n,_ in cols[t]}, 'target column mismatch')
    my('\n'.join(insert(t, cols[t], [[v for k, v in seeds if k == t]], False) for t in tables), service)
    rows = {t: read(my, service, t, cols[t], False) for t in tables}
    batch = [insert(t, cols[t], rows[t], True) for t in tables]
    user = service + '_app'
    pg('BEGIN;\n' + batch[0] + '\nSELECT 1/0;', service, user, fail='division by zero')
    require(pg('SELECT count(*) FROM tenant;', service, user) == '0', 'partial migration')
    pg('BEGIN;\n' + '\n'.join(batch) + '\nCOMMIT;', service, user)
    hashes = {}
    for t in tables:
        loaded = read(pg, service, t, cols[t], True)
        require(loaded == rows[t] and len(loaded) == 1, 'migration mismatch '+t)
        hashes[t] = hashlib.sha256(json.dumps(loaded).encode()).hexdigest()
    pg(batch[0], service, user, fail='duplicate key')
    pg("UPDATE tenant SET tenant_id=decode('01','hex');", service, user, fail='check constraint')
    pg("UPDATE tenant SET display_name='post-cutover';", service, user)
    after = {t: read(pg, service, t, cols[t], True) for t in tables}
    require(after['tenant'] != rows['tenant'], 'cutover missing')
    target = service + '_rollback'
    my('START TRANSACTION;\n' + '\n'.join(insert(t, cols[t], after[t], False) for t in tables) + '\nCOMMIT;', target)
    for t in tables:
        require(read(my, target, t, cols[t], False) == after[t], 'rollback mismatch '+t)
    return {'table_sha256': hashes, 'columns': len(actual.splitlines()), 'rollback_verified': True}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--report', type=Path, required=True)
    args = parser.parse_args()
    with database(MY) as my, database(PG) as pg:
        report = {s: exercise(my, pg, s) for s in ('ssp', 'dsp')}
        for app, other in [('ssp', 'dsp'), ('dsp', 'ssp')]:
            pg('SELECT 1;', other, app+'_app', fail='permission denied for database')
        report['transactions'] = check_transactions(pg)
        report.update(images=[MY, PG], cross_service_denied=True)
    args.report.write_text(json.dumps(report, indent=2)+'\n')
