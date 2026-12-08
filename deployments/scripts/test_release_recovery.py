import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('recovery', Path(__file__).with_name('release-recovery.py'))
recovery = importlib.util.module_from_spec(spec);spec.loader.exec_module(recovery)


class RecoveryTests(unittest.TestCase):
    def test_owned_logs_are_private_and_capture_failure_does_not_mask_original_error(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def run(arguments, **options):
                self.assertEqual(arguments[:3], ['docker', 'logs', '--timestamps'])
                self.assertEqual(options['stderr'], subprocess.STDOUT)
                if arguments[-1] == 'owned-database':
                    options['stdout'].write(b'private-database-diagnostic')
                else:
                    raise subprocess.TimeoutExpired(arguments, 20)
            with patch.object(recovery.subprocess, 'run', side_effect=run) as command:
                recovery.capture_logs(root, ['owned-database', 'owned-cache'])
            self.assertEqual(command.call_count, 2)
            self.assertEqual((root / 'owned-database.container.log').read_bytes(), b'private-database-diagnostic')
            self.assertIn('unavailable', (root / 'owned-cache.container.log').read_text())
