"""Check weighting and failure behavior independently of local Go services."""
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import runpy
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

coverage = runpy.run_path(str(Path(__file__).with_name('core-coverage.py')))


class CoreCoverageTests(unittest.TestCase):
    def test_weighted_modules_and_root_package(self):
        with TemporaryDirectory() as folder:
            root = Path(folder)
            (root / 'identity.out').write_text(
                'mode: atomic\n'
                'github.com/songfei1983/open-ads/identity/policy.go:1.1,2.2 1 12\n'
                'github.com/songfei1983/open-ads/identity/audience/sign.go:1.1,2.2 9 0\n')
            totals = coverage['summarize'](root)
            self.assertEqual(totals['identity'], (1, 1))
            self.assertEqual(totals['module:identity'], (1, 10))
            self.assertEqual(totals['total'], (1, 10))

    def test_gate_does_not_round_up_or_ignore_missing_packages(self):
        main = coverage['main']
        for totals, passed in [({}, False), ({'identity': (84999, 100000)}, False),
                               ({'identity': (85, 100)}, True)]:
            with self.subTest(totals=totals), TemporaryDirectory() as folder, \
                    patch.dict(main.__globals__, CORE={'identity'}, collect=lambda *_: None,
                               summarize=lambda _: totals), patch('sys.argv', ['coverage', '--check']), \
                    patch('tempfile.mkdtemp', return_value=folder), redirect_stdout(StringIO()):
                if passed:
                    main()
                else:
                    with self.assertRaises(SystemExit) as result:
                        main()
                    self.assertEqual(result.exception.code, 1)

    def test_service_configuration_cannot_mix_measurements(self):
        for integration, env in [(True, {}), (False, {'DSP_MARIADB_TEST_DSN': 'set'})]:
            with patch.dict('os.environ', env, clear=True), self.assertRaises(SystemExit):
                coverage['collect'](Path('.'), integration)


if __name__ == '__main__':
    unittest.main()
