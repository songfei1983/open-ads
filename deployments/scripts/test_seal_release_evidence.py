import importlib.util
import io
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest import mock

spec=importlib.util.spec_from_file_location('seal',Path(__file__).with_name('seal-release-evidence.py'))
seal=importlib.util.module_from_spec(spec);spec.loader.exec_module(seal)


class EvidenceTests(unittest.TestCase):
    def test_authenticated_private_evidence_round_trip_and_tamper_refusal(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);private=root/'private';private.mkdir();(private/'report.json').write_text(json.dumps({'status':'failed','candidate':{'revision':'a'*40},'secret':'fixture-private-value'}))
            (private/'key.pem').write_text('fixture private key material');(private/'source').mkdir();(private/'source/ignored').write_text('reproducible source')
            (private/'binary').write_bytes(b'\x7fELFbinary');(private/'baseline.tar.gz').write_bytes(b'restore evidence')
            key=root/'recipient-key.pem';cert=root/'recipient.pem'
            subprocess.run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=evidence test','-keyout',str(key),'-out',str(cert)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            result=seal.seal(private,cert,root/'sealed','a'*40)
            self.assertNotIn('fixture-private',str(result));self.assertFalse(result['release_approved'])
            cipher=root/'sealed/evidence.cms'
            command=['openssl','cms','-decrypt','-binary','-inform','DER','-recip',str(cert),'-inkey',str(key)]
            plain=subprocess.check_output(command+['-in',str(cipher)],stderr=subprocess.DEVNULL)
            with tarfile.open(fileobj=io.BytesIO(plain),mode='r:gz') as archive:
                self.assertEqual(archive.extractfile('evidence/key.pem').read(),b'fixture private key material')
                self.assertIn('evidence/baseline.tar.gz',archive.getnames())
                self.assertNotIn('evidence/binary',archive.getnames());self.assertNotIn('evidence/source',archive.getnames())
            damaged=bytearray(cipher.read_bytes());damaged[-10]^=1;(root/'damaged.cms').write_bytes(damaged)
            refused=subprocess.run(command+['-in',str(root/'damaged.cms')],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            self.assertNotEqual(refused.returncode,0)
            with mock.patch.object(seal,'MAX_BYTES',1):
                with self.assertRaises(RuntimeError):seal.seal(private,cert,root/'over-budget','a'*40)
            self.assertFalse((root/'over-budget/inventory.json').exists());self.assertFalse((root/'over-budget/evidence.cms').exists())
            with self.assertRaises(ValueError):seal.seal(private,cert,root/'wrong-revision','b'*40)
            with self.assertRaises(ValueError):seal.seal(private,cert,private/'nested','a'*40)
            (private/'report.json').write_text(json.dumps({'status':'failed','candidate':None}))
            failed=seal.seal(private,cert,root/'failed-preflight','a'*40)
            self.assertEqual(failed['status'],'failed')
            self.assertTrue((root/'failed-preflight/evidence.cms').is_file())
            (private/'report.json').write_text(json.dumps({'status':'diagnostic-completed','passed':False,'candidate':{'revision':'a'*40}}))
            diagnostic=seal.seal(private,cert,root/'diagnostic','a'*40)
            self.assertEqual(diagnostic['status'],'diagnostic-completed')
            self.assertFalse(diagnostic['release_approved'])
