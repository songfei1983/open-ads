import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('build_release', Path(__file__).with_name('build-release.py'))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class ReleaseTests(unittest.TestCase):
    def test_archive_ignores_local_timestamps_and_refuses_overwrite(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root/'stage'
            (source/'bin').mkdir(parents=True)
            (source/'bin/ssp').write_bytes(b'hello')
            (source/'manifest.json').write_text('{}')
            release.pack(source, root/'a.gz', 123)
            import os
            os.utime(source/'bin/ssp', (999,999))
            release.pack(source, root/'b.gz', 123)
            self.assertEqual((root/'a.gz').read_bytes(), (root/'b.gz').read_bytes())
            with self.assertRaises(FileExistsError):
                release.pack(source, root/'a.gz', 123)
