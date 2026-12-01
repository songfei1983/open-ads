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

class ReleaseGuardTests(unittest.TestCase):
    def test_legacy_release_rollback_and_tampering_are_refused(self):
        import hashlib
        import json
        guard_spec=importlib.util.spec_from_file_location('guard',Path(__file__).with_name('check-release.py'))
        guard=importlib.util.module_from_spec(guard_spec)
        guard_spec.loader.exec_module(guard)
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);stage=root/'stage';stage.mkdir();output=root/'output';output.mkdir()
            (stage/'bin').mkdir();(stage/'bin/dmp').write_bytes(b'old binary')
            manifest={'revision':'old','tree':'tree','target':'linux/arm64','capabilities':[],
                      'files':{'bin/dmp':hashlib.sha256(b'old binary').hexdigest()}}
            (stage/'manifest.json').write_text(json.dumps(manifest))
            release.pack(stage,output/'release.tar.gz',123)
            (output/'manifest.json').write_text(json.dumps(manifest))
            (output/'SHA256SUMS').write_text(release.sha(output/'release.tar.gz')+'  release.tar.gz\n')
            guard.verify_release(output,'local')
            with self.assertRaisesRegex(RuntimeError,'rollback refused'):guard.verify_release(output,'shared')
            manifest['capabilities']=list(guard.SHARED_CAPABILITIES)
            (output/'manifest.json').write_text(json.dumps(manifest))
            with self.assertRaisesRegex(RuntimeError,'external release identity'):guard.verify_release(output,'shared')
            (output/'release.tar.gz').write_bytes(b'changed archive')
            with self.assertRaisesRegex(RuntimeError,'archive checksum'):guard.verify_release(output,'shared')
