import datetime
import hashlib
import importlib.util
from pathlib import Path
import tempfile
import unittest

spec=importlib.util.spec_from_file_location('shared',Path(__file__).with_name('shared-sandbox.py'))
shared=importlib.util.module_from_spec(spec)
spec.loader.exec_module(shared)


class RestoreChecks(unittest.TestCase):
    def test_shared_duration_options(self):
        required = ['--label', 'test', '--output', 'out', '--image-tag', 'test', '--release', 'release']
        for extra, minutes in (([], None), (['--sustained'], 10), (['--sustained', '10'], 10),
                               (['--sustained', '30'], 30)):
            args = shared.argument_parser().parse_args(required + extra + ['--acceptance-profile', 'local-dev'])
            self.assertEqual(args.sustained, minutes)

    def test_instance_notices_and_concentrated_stress_are_distinct(self):
        self.assertEqual(shared.notice_url('dspa'),'https://dspa:8081')
        self.assertEqual(shared.notice_url('dspb'),'https://dspb:8081')
        self.assertEqual(shared.notice_url('dspa',True),'https://dspb:8081')

    def test_inventory_and_age_fail_closed(self):
        with tempfile.TemporaryDirectory() as directory:
            backup=Path(directory)/'backup';journal=Path(directory)/'journal'
            backup.write_bytes(b'backup');journal.write_bytes(b'journal')
            now=datetime.datetime(2026,12,1,tzinfo=datetime.timezone.utc)
            seal={'backup_created_at':now.isoformat(),'backup_sha256':hashlib.sha256(backup.read_bytes()).hexdigest(),
                  'journal_sha256':hashlib.sha256(journal.read_bytes()).hexdigest()}
            shared.verify_restore(seal,backup,journal,now)
            with self.assertRaises(RuntimeError):shared.verify_restore(seal,backup,journal,now+datetime.timedelta(days=90,seconds=1))
            journal.write_bytes(b'corrupt')
            with self.assertRaises(RuntimeError):shared.verify_restore(seal,backup,journal,now)
            journal.unlink()
            with self.assertRaises(FileNotFoundError):shared.verify_restore(seal,backup,journal,now)


class ShadowSandbox(unittest.TestCase):
    def test_fixture_mount_and_default_isolation(self):
        env = {'DSP_SHADOW_MODEL': '/host', 'DSP_SHADOW_SHA256': 'untrusted'}
        mounts = []
        shared.shadow_fixture(env, mounts, False)
        self.assertEqual(env, {'DSP_SHADOW_MODEL': '', 'DSP_SHADOW_SHA256': ''})
        self.assertEqual(mounts, [])
        shared.shadow_fixture(env, mounts, True)
        self.assertTrue(mounts[0]['read_only'])
        self.assertEqual(mounts[0]['target'], env['DSP_SHADOW_MODEL'])
        self.assertEqual(env['DSP_SHADOW_SHA256'], shared.SHADOW_DIGEST)

    def test_alternate_ports(self):
        self.assertEqual(shared.sandbox_ports(False)['ssp'], 8080)
        self.assertEqual(shared.sandbox_ports(True),
                         dict(ssp=28080, dspa=28081, dspb=38081, dmp=28082, console=28083))

    def test_known_score_rejects_prior_and_missing_observations(self):
        values = dict(scored=1, cold=0, invalid_tag=0, pctr=0.050043183, pcvr=0.098935815)
        before = {'open_ads_dsp_shadow_'+k+'_total': 20 for k in values}
        after = {'open_ads_dsp_shadow_'+k+'_total': 20+v for k,v in values.items()}
        shared.check_known_prediction(before, after)
        for key in after:
            with self.assertRaises(RuntimeError):
                shared.check_known_prediction(before, after | {key: after[key]+0.001})
