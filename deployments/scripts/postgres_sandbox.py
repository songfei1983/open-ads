"""Private PostgreSQL service for the manual shared B experiment only."""
from pathlib import Path
import re
import subprocess
import time

SCHEMA = Path(__file__).resolve().parents[1] / 'experiments' / 'postgresql'
IMAGE = 'postgres@sha256:f8b826440669ad283328d2ac8326682539eddd91867904ad5abf4ec19269d241'


def service(credentials):
    return {'image': IMAGE, 'environment': {'POSTGRES_PASSWORD': credentials['root']},
            'networks': ['data'], 'volumes': ['postgres-data:/var/lib/postgresql']}


def psql(execute, db, sql, timeout=30):
    return execute('postgres', 'psql', '-qXAt', '-F', '\t', '-v', 'ON_ERROR_STOP=1',
                   '-U', 'postgres', '-d', db, input=sql.encode(), timeout=timeout).decode().strip()


def initialize(execute, credentials):
    for _ in range(120):
        try:
            execute('postgres', 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres')
            break
        except subprocess.CalledProcessError:
            time.sleep(.5)
    else:
        raise RuntimeError('PostgreSQL startup failed')
    for name in ('ssp', 'dsp'):
        db = name + '_db'
        password = credentials[db]
        if not re.fullmatch('[0-9a-f]{48}', password):
            raise ValueError('expected sandbox credentials')
        psql(execute, 'postgres', f"""
            CREATE ROLE {name}_owner;
            CREATE ROLE {name}_user LOGIN PASSWORD '{password}';
            CREATE DATABASE {db} OWNER {name}_owner;
            REVOKE ALL ON DATABASE {db} FROM PUBLIC;
            GRANT CONNECT ON DATABASE {db} TO {name}_user;
        """)
        psql(execute, db, f'SET ROLE {name}_owner;\n' + (SCHEMA / (name+'.sql')).read_text()
             + f'\nGRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO {name}_user;')
    psql(execute, 'dsp_db', """INSERT INTO tenant
        (tenant_id, display_name, status, default_currency, created_at, updated_at, version)
        VALUES(decode('00000000000000000000000000000001','hex'),'Sandbox','active','USD',now(),now(),1);""")
    for name, other in [('ssp', 'dsp'), ('dsp', 'ssp')]:
        if psql(execute,'postgres',f"SELECT has_database_privilege('{name}_user','{other}_db','connect');") != 'f':
            raise RuntimeError('unexpected cross-database access')


def observe(execute, query, timeout):
    # Only fixed harness SQL enters here. Each database has one read-only snapshot.
    if query.startswith('SHOW ENGINE INNODB'):
        return psql(execute, 'postgres', """SELECT datname,state,wait_event_type,wait_event,
                    cardinality(pg_blocking_pids(pid)),count(*) FROM pg_stat_activity GROUP BY 1,2,3,4,5;""", timeout)
    groups = {'ssp_db': [], 'dsp_db': []}
    for raw in query.split(';'):
        q = raw.strip()
        if not q or q in ('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ',
                          'START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY','COMMIT'):
            continue
        if 'information_schema.GLOBAL_STATUS' in q:
            groups['dsp_db'].append("""SELECT json_build_object('db_status',json_build_object(
                'PG_CONNECTIONS',count(*),'PG_ACTIVE',count(*) FILTER(WHERE state='active'),
                'PG_LOCK_WAITERS',count(*) FILTER(WHERE wait_event_type='Lock')))
                FROM pg_stat_activity WHERE datname IN ('ssp_db','dsp_db')""")
            continue
        db, = [name for name in groups if name+'.' in q]
        q = q.replace(db+'.','').replace('JSON_OBJECT(', 'json_build_object(').replace('JSON_ARRAYAGG(', 'json_agg(')
        q = re.sub(r"UNHEX\('([0-9a-f]{32})'\)", r"decode('\1','hex')", q)
        q = q.replace('TIMESTAMPDIFF(SECOND,o.occurred_at,UTC_TIMESTAMP())',
                      'floor(extract(epoch from (statement_timestamp() at time zone \'UTC\')-o.occurred_at))')
        groups[db].append(q)
    return '\n'.join(psql(execute, db, 'BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;\n'
                          + ';\n'.join(queries)+';\nCOMMIT;', timeout)
                     for db, queries in groups.items() if queries)
