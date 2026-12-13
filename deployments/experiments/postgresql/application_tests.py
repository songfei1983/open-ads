"""Exercise SSP ledger and DSP settlement with disposable PostgreSQL and Valkey."""
from contextlib import ExitStack
import os
from pathlib import Path
import secrets
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / 'deployments/scripts'))
import postgres_sandbox as pg


def docker(*args, **kwargs):
    return subprocess.check_output(['docker', *args], **kwargs)


def fixture(stack, port, *args):
    cid = docker('run', '-d', '-p', f'127.0.0.1::{port}', *args,
                 env=dict(os.environ, POSTGRES_PASSWORD=secrets.token_hex(24))).decode().strip()
    stack.callback(docker, 'rm', '-fv', cid)
    return cid, docker('port', cid, str(port)).decode().strip().split(':')[-1]


def main():
    with ExitStack() as stack:
        cid, port = fixture(stack, 5432, '-e', 'POSTGRES_PASSWORD', pg.IMAGE)
        password = secrets.token_hex(24)
        _, kv = fixture(stack, 6379, 'valkey/valkey:7.2-alpine', 'valkey-server', '--requirepass', password)

        def execute(service, *args, **kwargs):
            return docker('exec', '-i', cid, *args, **kwargs)

        pg.initialize(execute, {'ssp_db': password, 'dsp_db': password})
        env = dict(os.environ, GOWORK='off', OPENADS_PG_TEST_PORT=port,
                   OPENADS_PG_TEST_PASSWORD=password, DSP_VALKEY_TEST_ADDR='127.0.0.1:'+kv,
                   DSP_VALKEY_TEST_USER='default', DSP_VALKEY_TEST_PASSWORD=password)
        failures = []
        for service, package in [('ssp', 'ledger'), ('dsp', 'lease')]:
            result = subprocess.run(['go', 'test', '-race', '-count=1', '-v',
                                     f'./internal/{service}/{package}'], cwd=ROOT / service, env=env)
            if result.returncode:
                failures.append(service)
        if failures:
            raise SystemExit('Failed: ' + ', '.join(failures))


if __name__ == '__main__':
    main()
