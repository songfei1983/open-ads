import importlib.util
import ssl
import subprocess
import tempfile
from pathlib import Path
import unittest
import urllib.error

spec=importlib.util.spec_from_file_location('rotation',Path(__file__).with_name('certificate-rotation.py'))
rotation=importlib.util.module_from_spec(spec);spec.loader.exec_module(rotation)


class RotationTests(unittest.TestCase):
    def test_issued_fixtures_pass_strict_chain_and_expiry_is_the_only_invalidity(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);ca=root/'ca';ca.mkdir()
            config=ca/'ca.cnf';config.write_text('[req]\ndistinguished_name=dn\nx509_extensions=root\n[dn]\n[root]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n')
            def run(*args,**options):subprocess.run(args,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,check=True,timeout=10,**options)
            run('openssl','req','-config',str(config),'-extensions','root','-x509','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-days','1','-subj','/CN=fixture CA','-keyout',str(ca/'key.pem'),'-out',str(ca/'ca.pem'))
            rotation.issue_leaf(root/'valid','operator',ca,run)
            rotation.issue_leaf(root/'expired','operator',ca,run,expired=True)
            for name in ('valid','expired'):rotation.context((ca/'ca.pem').read_bytes(),root/name)
            result=subprocess.run(['openssl','verify','-x509_strict','-CAfile',str(ca/'ca.pem'),str(root/'expired/cert.pem')],capture_output=True,text=True)
            self.assertNotEqual(result.returncode,0)
            self.assertIn('expired',result.stderr.lower())

    def report(self):
        stages=[{'step':name,'probes':[]} for name in rotation.STEPS]
        stages[0]['new_clients_rejected']=list(rotation.SERVICES)
        stages[1]['both_clients_accepted']=list(rotation.SERVICES)
        stages[2]['rotated_services']=list(rotation.SERVICES)
        stages[3].update(old_leaf_rollback=True,new_leaf_restored=True)
        stages[4]['old_clients_rejected']=list(rotation.SERVICES)
        for i in (1,4):stages[i]['boundaries']=dict.fromkeys(rotation.BOUNDARIES,True)
        stages[5].update(expired_server_rejected=True,new_only_recovery=True,old_client_still_rejected=True)
        number=0
        for stage,count in zip(stages,(1,1,5,2,1,1)):
            for _ in range(count):
                stage['probes'].append({'accepted':1,'duplicate':1 if number==0 else 2,'both_ledger_count_delta':1,
                    'both_ledger_micros_delta':4200,'budget_errors':0,'underflow':0,'quarantined':0,'readiness_no_fill':0})
                number+=1
        return {'revision':'a'*40,'passed':True,'stages':stages,'ca_fingerprints':{'old':'1'*64,'new':'2'*64},
                'leaf_fingerprints':{name:{'old':'3'*64,'new':'4'*64} for name in rotation.IDENTITIES}}

    def test_complete_rotation_is_sanitized_and_exactly_reconciled(self):
        report=self.report();report['private_key']='do not copy';report['stages'][0]['private_token']='do not copy'
        result=rotation.summary(report,'a'*40)
        self.assertEqual(result['accepted_impressions'],11)
        self.assertEqual(result['duplicate_impressions'],21)
        self.assertEqual(result['both_ledger_micros_delta'],46200)
        self.assertNotIn('do not copy',str(result))

    def test_missing_reordered_or_failed_stage_cannot_pass(self):
        for kind in ('failed','revision','missing','order','service','old-trusted','boundary','recovery','leaf-unchanged','root-unchanged','empty-probes','ledger','duplicate','budget'):
            report=self.report()
            if kind=='failed':report['passed']=False
            if kind=='revision':report['revision']='b'*40
            if kind=='missing':report['stages'].pop()
            if kind=='order':report['stages'].reverse()
            if kind=='service':report['stages'][2]['rotated_services'].pop()
            if kind=='old-trusted':report['stages'][4]['old_clients_rejected'].pop()
            if kind=='boundary':report['stages'][1]['boundaries']['cross_tenant']=False
            if kind=='recovery':report['stages'][5]['new_only_recovery']=False
            if kind=='leaf-unchanged':report['leaf_fingerprints']['ssp']['new']='3'*64
            if kind=='root-unchanged':report['ca_fingerprints']['new']='1'*64
            if kind=='empty-probes':report['stages'][0]['probes']=[]
            if kind=='ledger':report['stages'][2]['probes'][0]['both_ledger_micros_delta']=4199
            if kind=='duplicate':report['stages'][0]['probes'][0]['duplicate']=2
            if kind=='budget':report['stages'][4]['probes'][0]['budget_errors']=1
            with self.subTest(kind=kind),self.assertRaises(RuntimeError):rotation.summary(report,'a'*40)

    def test_only_tls_failures_count_as_certificate_rejection(self):
        def fail(error):raise error
        for error in (ssl.SSLError('certificate rejected'),urllib.error.URLError(ssl.SSLCertVerificationError('expired'))):
            rotation.expect_tls_rejection(lambda:fail(error))
        for error in (urllib.error.URLError(ConnectionRefusedError()),TimeoutError(),urllib.error.HTTPError('https://local',403,'forbidden',{},None)):
            with self.subTest(error=type(error).__name__),self.assertRaises(type(error)):rotation.expect_tls_rejection(lambda:fail(error))
            if isinstance(error,urllib.error.HTTPError):error.close()
        with self.assertRaises(RuntimeError):rotation.expect_tls_rejection(lambda:None)
