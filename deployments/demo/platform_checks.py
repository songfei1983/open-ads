"""Read-only local Compose checks. Never run cross-store joins in the bid path."""
import argparse
import csv
import io
import json
from pathlib import Path
import re
import subprocess
import uuid

from analytics import DC, TENANT, ch

ROOT = Path(__file__).resolve().parent / 'checks'


def query(task, tenant):
    if not re.fullmatch('[0-9a-f]{32}', tenant) or task not in range(8, 14):
        raise ValueError('expected one lowercase tenant ID and a task from 8 to 13')
    sql = (ROOT / f'p{task}.sql').read_text()
    if task == 10:
        return [json.loads(line) for line in ch(sql.format(tenant=uuid.UUID(hex=tenant))).splitlines()]
    sql = f"SET @tenant=UNHEX('{tenant}'), @now=UTC_TIMESTAMP(6);\nSTART TRANSACTION READ ONLY;\n" + sql + '\nCOMMIT;'
    result = subprocess.check_output(DC + ['exec', '-T', 'mariadb', 'sh', '-c',
        'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -B'], input=sql, text=True)
    return list(csv.DictReader(io.StringIO(result), delimiter='\t'))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--tenant', default=TENANT)
    args = parser.parse_args()
    print(json.dumps({f'P{i}': query(i,args.tenant) for i in range(8,14)}, indent=2))
