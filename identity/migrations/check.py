"""Run only against a fresh, private, disposable MariaDB container."""
import json
from pathlib import Path
import subprocess
import time

root = Path(__file__).resolve().parent
api = json.loads((root.parent / 'docs/admin-v2.json').read_text())
assert api['security'] == [{'verifiedSession': []}]
for resource in ['organizations','memberships','role-bindings']:
    path = '/admin/v2/' + resource
    collection = api['paths'][path]
    item = api['paths'][path + '/{id}']
    assert '403' in collection['get']['responses']
    assert '404' in item['get']['responses'] and '403' not in item['get']['responses']
    assert {'412','428'} <= item['delete']['responses'].keys()
    assert any(p['name']=='If-Match' and p['required'] for p in item['delete']['parameters'])
    schema = api['components']['schemas']['create_'+resource.replace('-','_')]
    assert not schema['additionalProperties'] and not {'tenant_id','actor'} & schema['properties'].keys()

up, down = [(root / f'000001_rbac.{direction}.sql').read_text() for direction in ('up','down')]
cid = subprocess.check_output(['docker','run','--rm','--network','none','-d','-e',
    'MARIADB_ALLOW_EMPTY_ROOT_PASSWORD=1','-e','MARIADB_DATABASE=iam','mariadb:13.1'],text=True).strip()


def sql(statement, error=None):
    result = subprocess.run(['docker','exec','-i',cid,'mariadb','-N','iam'],
                            input=statement,text=True,capture_output=True)
    if error:
        assert result.returncode and f'ERROR {error} ' in result.stderr, result.stderr
    elif result.returncode:
        raise RuntimeError(result.stderr)
    return result.stdout.strip()


try:
    for _ in range(60):
        if not subprocess.call(['docker','exec',cid,'healthcheck.sh','--connect','--innodb_initialized'],
                               stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL):
            break
        time.sleep(1)
    else:
        raise TimeoutError('MariaDB startup')
    sql(up)
    add, remove = [(root / f'000002_revocation.{direction}.sql').read_text() for direction in ('up','down')]
    sql(add)
    fence, unfence = [(root / f'000003_fence.{direction}.sql').read_text() for direction in ('up','down')]
    sql(fence)
    create, uncreate = [(root / f'000004_create.{direction}.sql').read_text() for direction in ('up','down')]
    sql(create)
    grant, ungrant = [(root / f'000005_grant.{direction}.sql').read_text() for direction in ('up','down')]
    sql(grant)
    decision, undecide = [(root / f'000006_decision.{direction}.sql').read_text() for direction in ('up','down')]
    sql(decision)
    sql(undecide)
    sql(ungrant)
    sql(uncreate)
    sql(unfence)
    sql(remove)
    sql(down)
    assert not sql('SHOW TABLES')
    repo = root.parents[1]
    init = repo / 'deployments/mariadb-init'
    sql((init / '01-init-databases.sql').read_text())
    for service in ('dsp','ssp'):
        for migration in sorted((repo / service / 'migrations').glob('*.up.sql')):
            sql(f'USE {service}_db;\n' + migration.read_text())
    sql((init / '03-seed-sandbox-tenant.sql').read_text())
    legacy = 'SELECT HEX(tenant_id),display_name,status,version FROM dsp_db.tenant'
    before = sql(legacy)
    assert before == '00000000000000000000000000000001\tSandbox\tactive\t1'
    sql(up)
    sql(add)
    sql(fence)
    sql(create)
    sql(grant)
    sql(decision)
    # Import only the existing sandbox boundary, never a default grant.
    sql((root / 'sandbox.sql').read_text())
    sql((root / 'sandbox.sql').read_text())
    assert sql('SELECT count(*) FROM role_binding')=='0'
    sql('INSERT INTO tenant (tenant_id) VALUES (UNHEX(LPAD(2,32,0)))')
    for tenant in (1,2):
        t=f'UNHEX(LPAD({tenant},32,0))'
        sql(f"""INSERT INTO organization(tenant_id,id,name,kind) VALUES ({t},1,'same','advertiser');
        INSERT INTO principal(tenant_id,id,kind) VALUES ({t},1,'human');
        INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES ({t},1,1,1);
        INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id)
        VALUES ({t},1,1,'advertiser_operator','advertiser',1);""")
    assert sql("SELECT count(*) FROM organization WHERE name='same'")=='2'
    sql(f"INSERT INTO organization(tenant_id,id,name,kind) VALUES ({t},2,'B','publisher')")
    a='UNHEX(LPAD(1,32,0))'
    sql(f"INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES ({a},2,1,2)",1452)
    sql(f"INSERT INTO service_account(tenant_id,principal_id) VALUES ({a},1)",1452)
    sql(f"INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES ({a},2,1,'finance','organization',2)",1452)
    lookup = (root.parent / 'rbac/organization.sql').read_text()
    def read(tenant, epoch=1):
        return sql(f"""PREPARE lookup FROM '{lookup.replace("'", "''")}';
        SET @t={tenant}, @epoch={epoch}, @id=CAST('1' AS BINARY(16)), @kind='advertiser';
        SET @human='human', @role='readonly', @scope='organization';
        EXECUTE lookup USING @t,@epoch,@id,@id,@id,@id,@kind,@human,@role,@scope,@id;""")
    assert not read(a)
    for key in [a,t]:
        sql(f"INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES ({key},3,1,'readonly','organization',1)")
    sql(f"UPDATE organization SET name='only B' WHERE tenant_id={t} AND id=CAST('1' AS BINARY(16))")
    assert read(a)=='same\tadvertiser\t1' and read(t)=='only B\tadvertiser\t1'
    sql(f"UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id={t}")
    assert not read(t) and read(a)
    sql(f"UPDATE tenant SET epoch=9 WHERE tenant_id={a}")
    sql((root / 'sandbox.sql').read_text())
    assert not read(a) and read(a,9)
    sql(f"INSERT INTO pending_revocation VALUES ({a},1,1,9,1,1,UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE)")
    sql(f"INSERT INTO fence_release VALUES ({a},9)")
    sql(f"INSERT INTO creation_receipt VALUES ({a},1,1,1,1)")
    sql(f"INSERT INTO grant_request(tenant_id,request_key,digest,epoch,actor_id,membership_id,expires_at) VALUES ({a},1,1,9,1,1,UTC_TIMESTAMP(6))")
    sql(f"INSERT INTO payment_decision VALUES ({a},1,1,1,1,9,1,1,UTC_TIMESTAMP(6),NULL)")
    sql(undecide,1644)
    sql(ungrant,1644)
    sql(uncreate,1644)
    sql(unfence,1644)
    sql(remove,1644)
    sql(down,1644)
    assert sql('SELECT epoch FROM tenant ORDER BY tenant_id')=='9\n1'
    assert sql(legacy) == before
    print('PASS OpenAPI boundaries, empty up/down/up, sandbox import, isolation and guarded rollback')
finally:
    subprocess.run(['docker','stop',cid],check=True)
