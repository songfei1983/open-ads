"""Validate and package the PG-01E 20-second windows and independent restart probes."""
import itertools
import json
from pathlib import Path
import sys


def require(condition, path):
    if not condition:
        raise ValueError(f'failed allocation check in {path}')


def verify(root, restart_root):
    data = []
    for case, driver, number in itertools.product(('hot', 'hot_hold', 'account_hold'), ('mysql', 'pgx'), (1, 2)):
        path = root / f'{number}-{driver}-{case}_win4.json'
        x = json.loads(path.read_text())
        require((x['case'], x['driver'], x['round']) == (case, driver, number), path)
        require(all(x[k] for k in ('allocated', 'atomic', 'ledger_consistent', 'row_identity_consistent',
                                   'guards_passed')), path)
        require(x['shards'] == x['win_reserved'] == 4 and x['batches'] > 0 and x['seconds'] == 20, path)
        require(x['hold_ms'] == (0 if case == 'hot' else 400) and x['account_hold'] == (case == 'account_hold'), path)
        for kind, rows in [('win', 'win_rows'), ('settlement', 'settled_rows')]:
            a = x[kind]
            require(a['attempts'] == 6000 and not a['outside'], path)
            require(a['success'] + sum(a['errors_by_stage'].values()) == 6000, path)
            require(a['success'] + a['commit_error_but_persisted'] == x[rows], path)
        data.append(x)
    probes = []
    for driver in ('mysql', 'pgx'):
        path = restart_root / f'1-{driver}-hot_win4.json'
        x = json.loads(path.read_text())
        require(x['interrupted_projection_verified'] and x['ledger_consistent'] and x['row_identity_consistent'], path)
        probes.append(x)
    return dict(environments=[json.loads((p / 'environment.json').read_text()) for p in (root, restart_root)],
                windows=data, restart_probes=probes)


if __name__ == '__main__':
    print(json.dumps(verify(Path(sys.argv[1]), Path(sys.argv[2])), indent=2))
