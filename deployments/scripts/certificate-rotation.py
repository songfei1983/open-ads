#!/usr/bin/env python3
"""Exercise controlled workload certificate rotation inside one owned sandbox."""
import datetime
import hashlib
import json
import os
import re
import shutil
import socket
import ssl
import subprocess
import time
import urllib.error

SERVICES = ('ssp','dspa','dspb','dmp','console')
IDENTITIES = ('ssp','dspa','dspb','dmp','operator','other','rogue')
STEPS = ('old-trust','overlap-trust','new-leaves','overlap-rollback','retired-ca','expired-server-recovery')
BOUNDARIES = ('expired_client','wrong_uri','multiple_uris','wrong_server_san','borrowed_operator_token','cross_tenant')


def require(value):
    if not value:raise RuntimeError('certificate rotation acceptance failed')


def expect_tls_rejection(action):
    try:action()
    except ssl.SSLError:return
    except urllib.error.URLError as error:
        if isinstance(error.reason,ssl.SSLError):return
        raise
    raise RuntimeError('expected TLS rejection did not occur')


def fingerprint(path):
    return hashlib.sha256(ssl.PEM_cert_to_DER_cert(path.read_text())).hexdigest()


def context(bundle, leaf=None):
    result=ssl.create_default_context(cadata=bundle.decode())
    result.minimum_version=ssl.TLSVersion.TLSv1_3
    result.options|=ssl.OP_NO_TICKET
    if leaf is not None:result.load_cert_chain(leaf/'cert.pem',leaf/'key.pem')
    return result


def summary(report, revision):
    require(report.get('passed') is True and report.get('revision')==revision)
    stages=report['stages'];require([x['step'] for x in stages]==list(STEPS))
    roots=report['ca_fingerprints'];require(set(roots)=={'old','new'} and roots['old']!=roots['new'])
    require(all(re.fullmatch('[0-9a-f]{64}',v) for v in roots.values()))
    leaves=report['leaf_fingerprints'];require(set(leaves)==set(IDENTITIES))
    require(all(set(v)=={'old','new'} and v['old']!=v['new'] and all(re.fullmatch('[0-9a-f]{64}',p) for p in v.values()) for v in leaves.values()))
    require(stages[0]['new_clients_rejected']==list(SERVICES))
    require(stages[1]['both_clients_accepted']==list(SERVICES))
    require(stages[2]['rotated_services']==list(SERVICES))
    require(stages[3]['old_leaf_rollback'] is True and stages[3]['new_leaf_restored'] is True)
    require(stages[4]['old_clients_rejected']==list(SERVICES))
    for stage in (stages[1],stages[4]):
        require(set(stage['boundaries'])==set(BOUNDARIES) and all(v is True for v in stage['boundaries'].values()))
    require(stages[5]['expired_server_rejected'] is True and stages[5]['new_only_recovery'] is True and stages[5]['old_client_still_rejected'] is True)
    probes=[p for stage in stages for p in stage['probes']]
    require([len(s['probes']) for s in stages]==[1,1,5,2,1,1])
    expected={'accepted':1,'both_ledger_count_delta':1,'both_ledger_micros_delta':4200,'budget_errors':0,'underflow':0,'quarantined':0}
    require(all(all(p.get(key)==value for key,value in expected.items()) and p.get('duplicate')==(1 if i==0 else 2)
                and type(p.get('readiness_no_fill')) is int and 0<=p['readiness_no_fill']<30 for i,p in enumerate(probes)))
    return {'revision':revision,'passed':True,'stages':list(STEPS),'rotated_services':list(SERVICES),
            'ca_fingerprints':dict(roots),'leaf_fingerprints':{key:dict(value) for key,value in leaves.items()},
            'accepted_impressions':len(probes),'both_ledger_count_delta':len(probes),
            'both_ledger_micros_delta':4200*len(probes),'duplicate_impressions':sum(p['duplicate'] for p in probes),
            'readiness_no_fill':sum(p['readiness_no_fill'] for p in probes),'all_boundaries_passed':True,'new_only_recovery':True}


def issue_leaf(directory, identity, authority, run, *, expired=False, extra_uri=False):
    directory.mkdir(mode=0o700)
    run('openssl','req','-new','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-subj','/CN='+identity,'-keyout',str(directory/'key.pem'),'-out',str(directory/'request.csr'))
    extensions=directory/'extensions'
    extensions.write_text('[leaf]\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid,issuer\nbasicConstraints=critical,CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth,clientAuth\nsubjectAltName=DNS:'+identity+',DNS:localhost,IP:127.0.0.1,URI:spiffe://sandbox/'+identity+(',URI:spiffe://sandbox/rogue' if extra_uri else '')+'\n')
    common=['-in',str(directory/'request.csr'),'-out',str(directory/'cert.pem'),'-extfile',str(extensions),'-extensions','leaf']
    if expired:
        (authority/'issued').mkdir(exist_ok=True)
        for name,data in {'index.txt':'','serial':'1000\n','issuer.cnf':'[ca]\ndefault_ca=issuer\n[issuer]\ndatabase=index.txt\nserial=serial\nnew_certs_dir=issued\ndefault_md=sha256\ndefault_days=1\npolicy=subject\n[subject]\ncommonName=supplied\n'}.items():
            if not (authority/name).exists():(authority/name).write_text(data)
        run('openssl','ca','-batch','-notext','-config',str(authority/'issuer.cnf'),'-keyfile',str(authority/'key.pem'),'-cert',str(authority/'ca.pem'),'-startdate','20000101000000Z','-enddate','20000102000000Z',*common,cwd=authority)
    else:
        run('openssl','x509','-req','-CA',str(authority/'ca.pem'),'-CAkey',str(authority/'key.pem'),'-CAcreateserial','-days','1',*common)
    run('openssl','verify','-x509_strict',*(['-no_check_time'] if expired else []),'-CAfile',str(authority/'ca.pem'),str(directory/'cert.pem'))


def exercise(root, revision, dc, ports, contexts, api, ready, probe):
    area=root/'rotation';area.mkdir(mode=0o700)
    report={'revision':revision,'passed':False,'stages':[]}
    path=root/'rotation-report.json'
    def save():path.write_text(json.dumps(report,indent=2)+'\n')
    def record(step,probes,**fields):
        report['stages'].append({'step':step,'at':datetime.datetime.now(datetime.timezone.utc).isoformat(),'probes':probes,**fields});save()
        print('certificate-rotation: '+step,flush=True)
    def run(*args,cwd=None):
        with (area/'operations.log').open('ab') as log:subprocess.run(args,cwd=cwd,stdout=log,stderr=log,check=True,timeout=60)
    def install(path,data):
        temporary=path.with_name(path.name+'.pending');temporary.write_bytes(data);temporary.chmod(0o600);temporary.replace(path)
    def leaf(name,source):
        for filename in ('cert.pem','key.pem'):install(root/'certs'/name/filename,(source/filename).read_bytes())
    def trust(bundle):
        for name in IDENTITIES:install(root/'certs'/name/'ca.pem',bundle)
        refresh()
    def refresh():
        bundle=(root/'certs/operator/ca.pem').read_bytes()
        for name in ('operator','ssp','other','rogue'):contexts[name]=context(bundle,root/'certs'/name)
        contexts['none']=context(bundle)
    def recreate(service,wait=True):
        with (area/f'restart-{len(list(area.glob("restart-*.log"))):02d}-{service}.log').open('wb') as log:
            subprocess.run([*dc,'logs','--no-color','--timestamps',service],stdout=log,stderr=subprocess.STDOUT,check=True,timeout=60)
        run(*dc,'up','-d','--no-deps','--force-recreate',service)
        if wait:ready(service)
    def accepted(service,identity):api(service,'/healthz',identity=identity)
    def rejected(service,identity):expect_tls_rejection(lambda:accepted(service,identity))
    def boundaries():
        for name in ('expired_client','wrong_uri','multiple_uris'):rejected('dmp',name)
        def wrong_san():
            with socket.create_connection(('127.0.0.1',ports['dmp']),timeout=5) as connection:
                with contexts['operator'].wrap_socket(connection,server_hostname='wrong.invalid'):pass
        expect_tls_rejection(wrong_san)
        api('dmp','/admin/v1/namespaces',identity='ssp',expected=(403,))
        api('dmp','/internal/v1/publications',identity='other',expected=(403,))
        accepted('dmp','operator')
        return dict.fromkeys(BOUNDARIES,True)
    save()
    try:
        help_text=subprocess.check_output(['openssl','ca','-help'],stderr=subprocess.STDOUT,text=True)
        require('-startdate' in help_text and '-enddate' in help_text)
        old=area/'old';old.mkdir()
        for name in IDENTITIES:shutil.copytree(root/'certs'/name,old/name)
        new=area/'new';new.mkdir();authority=new/'ca';authority.mkdir()
        run('openssl','req','-config',str(root/'ca/openssl.cnf'),'-extensions','v3_ca','-x509','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-days','1','-subj','/CN=I9 New Sandbox CA','-keyout',str(authority/'key.pem'),'-out',str(authority/'ca.pem'))
        old_bundle=(root/'ca/ca.pem').read_bytes();new_bundle=(authority/'ca.pem').read_bytes();both=old_bundle+new_bundle
        def issue(name,identity,expired=False,extra_uri=False):
            issue_leaf(new/name,identity,authority,run,expired=expired,extra_uri=extra_uri)
        for name in IDENTITIES:issue(name,name)
        issue('expired_client','operator',expired=True);issue('expired_server','dspa',expired=True)
        issue('wrong_uri','operator-extra');issue('multiple_uris','operator',extra_uri=True)
        report['ca_fingerprints']={'old':fingerprint(root/'ca/ca.pem'),'new':fingerprint(authority/'ca.pem')}
        report['leaf_fingerprints']={name:{'old':fingerprint(old/name/'cert.pem'),'new':fingerprint(new/name/'cert.pem')} for name in IDENTITIES}
        contexts['old_probe']=context(both,old/'operator');contexts['new_probe']=context(both,new/'operator')
        for name in ('expired_client','wrong_uri','multiple_uris'):contexts[name]=context(both,new/name)
        for service in SERVICES:
            accepted(service,'old_probe');rejected(service,'new_probe');accepted(service,'old_probe')
        record('old-trust',[probe()],new_clients_rejected=list(SERVICES))
        trust(both)
        for service in SERVICES:
            recreate(service);accepted(service,'old_probe');accepted(service,'new_probe')
        record('overlap-trust',[probe()],both_clients_accepted=list(SERVICES),boundaries=boundaries())
        probes=[]
        for name in ('other','rogue'):leaf(name,new/name)
        for service in SERVICES:
            name='operator' if service=='console' else service
            leaf(name,new/name);refresh();recreate(service)
            accepted(service,'old_probe');accepted(service,'new_probe');probes.append(probe())
        record('new-leaves',probes,rotated_services=list(SERVICES))
        leaf('dspa',old/'dspa');recreate('dspa');accepted('dspa','new_probe');rollback_probe=probe()
        leaf('dspa',new/'dspa');recreate('dspa');accepted('dspa','old_probe')
        record('overlap-rollback',[rollback_probe,probe()],old_leaf_rollback=True,new_leaf_restored=True)
        trust(new_bundle)
        contexts['new_probe']=context(new_bundle,new/'operator')
        for service in SERVICES:
            recreate(service);rejected(service,'old_probe');accepted(service,'new_probe')
        record('retired-ca',[probe()],old_clients_rejected=list(SERVICES),boundaries=boundaries())
        leaf('dspa',new/'expired_server');recreate('dspa',wait=False)
        deadline=time.monotonic()+30
        while True:
            try:
                with socket.create_connection(('127.0.0.1',ports['dspa']),timeout=1):break
            except OSError:
                require(time.monotonic()<deadline);time.sleep(.1)
        rejected('dspa','new_probe')
        leaf('dspa',new/'dspa');recreate('dspa');rejected('dspa','old_probe');accepted('dspa','new_probe')
        record('expired-server-recovery',[probe()],expired_server_rejected=True,new_only_recovery=True,old_client_still_rejected=True)
        result=summary(report|{'passed':True},revision)
        report['passed']=True
        return result
    finally:save()
