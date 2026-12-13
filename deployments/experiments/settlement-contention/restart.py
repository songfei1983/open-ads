"""Verify durable settlement and projection recovery in a disposable PG-01E database."""
import time
import subprocess


def restart(command, driver, container, database, ready):
    def sql(statement):
        if driver == 'pgx':
            return command('docker', 'exec', container, 'psql', '-XAtq', '-v', 'ON_ERROR_STOP=1',
                           '-U', 'postgres', '-d', database, '-c', statement)
        return command('docker', 'exec', container, 'sh', '-c',
                       'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb -uroot -N -B "$1" -e "$2"',
                       'sh', database, statement)

    # A new epoch with one durable debit and an intentionally stale projection.
    sql("""BEGIN;
        INSERT INTO poc_account VALUES (1000,0,8400);
        INSERT INTO poc_lease VALUES (10000,0,8400);
        UPDATE poc_lease SET consumed=consumed+4200 WHERE id=10000 AND consumed<=cap-4200;
        INSERT INTO poc_settlement VALUES (1000000,4200);
        COMMIT;""")
    started = time.monotonic()
    command('docker', 'restart', '-t', '0', container, timeout=60)
    for _ in range(60):
        if not subprocess.run(['docker', 'exec', container, *ready], capture_output=True, timeout=5).returncode:
            break
        time.sleep(1)
    else:
        raise RuntimeError('database did not return after restart')
    state = """SELECT CONCAT(spent,':',consumed,':',(SELECT SUM(amount) FROM poc_settlement WHERE id=1000000))
               FROM poc_account JOIN poc_lease ON poc_lease.id=10000 WHERE poc_account.id=1000"""
    if sql(state) != '0:4200:4200':
        raise RuntimeError('committed debit missing or incorrect before recovery')
    for _ in range(2):
        sql("""UPDATE poc_account SET spent=GREATEST(spent,
          (SELECT consumed FROM poc_lease WHERE id=10000)) WHERE id=1000""")
    if sql(state) != '4200:4200:4200':
        raise RuntimeError('projection replay failed')
    return {'interrupted_projection_verified': True, 'restart_and_verify_seconds': round(time.monotonic()-started, 3)}
