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
