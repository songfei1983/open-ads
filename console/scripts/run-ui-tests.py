#!/usr/bin/env python3
"""Run repeatable isolated UI behavior tests; this suite uses API substitutes."""
import argparse
import hashlib
import json
import os
import re
from pathlib import Path
import secrets
import subprocess

REPO = Path(__file__).resolve().parents[2]
IMAGE = 'mcr.microsoft.com/playwright@sha256:6e51ecafc37cbc4a35e851b5610767561f89e7f0de7d2e91032b74a24f854199'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--update-overview', action='store_true', help='write candidate screenshots to private output for review')
    parser.add_argument('--update-portal', action='store_true', help='generate portal screenshot candidates only')
    parser.add_argument('--update-analytics', action='store_true', help='generate analytics screenshot candidates only')
    parser.add_argument('--update-ledger', action='store_true', help='generate ledger screenshot candidates only')
    parser.add_argument('--update-dmp', action='store_true', help='generate DMP screenshot candidates only')
    parser.add_argument('--update-dsp', action='store_true', help='generate DSP screenshot candidates only')
    parser.add_argument('--update-ssp', action='store_true', help='generate SSP screenshot candidates only')
    parser.add_argument('--update-design', action='store_true', help='generate gallery screenshot candidates only')
    parser.add_argument('--update-pages', action='store_true', help='generate migrated route screenshots in a private directory')
    args = parser.parse_args()
    targets = [key for key in ('portal', 'overview', 'design', 'ssp', 'dsp', 'dmp', 'ledger', 'analytics', 'pages') if getattr(args, 'update_'+key)]
    if len(targets) > 1:
        parser.error('select one screenshot suite')
    target = targets[0] if targets else None
    output = args.output.resolve()
    if output.is_relative_to(REPO):
        parser.error('private test output must be outside the repository')
    os.umask(0o077)
    output.mkdir(mode=0o700, parents=True, exist_ok=False)
    name = 'openads-i10-ui-' + secrets.token_hex(6)
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'TMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'DOCKER_HOST', 'DOCKER_CONTEXT', 'DOCKER_CONFIG') if k in os.environ}
    env.update(GOTOOLCHAIN='go1.27.5', GOWORK='off', GOENV='off', GOFLAGS='')
    report = {'passed': False, 'api_substitutes': True, 'real_service_acceptance': False, 'image': IMAGE}
    owned = False
    with (output/'execution.log').open('wb') as log:
        def run(command, **kwargs):
            return subprocess.run([str(x) for x in command], cwd=REPO/'console', env=env, stdout=log, stderr=log, check=True, timeout=600, **kwargs)
        try:
            architecture = subprocess.check_output(['docker', 'info', '--format', '{{.Architecture}}'], env=env, text=True).strip()
            arch = {'aarch64': 'arm64', 'arm64': 'arm64', 'x86_64': 'amd64', 'amd64': 'amd64'}[architecture]
            run(['npm', 'ci', '--ignore-scripts', '--no-audit', '--no-fund'])
            run(['make', 'ui'])
            run(['npm', '--prefix', 'ui', 'run', 'build:design'])
            run(['npm', '--prefix', 'ui', 'test'])
            with (output/'unit-tests.tap').open('wb') as unit_log:
                tests = sorted((REPO/'console/tests').glob('*.test.mjs'))
                subprocess.run(['node', '--test', '--test-reporter=tap', *tests], cwd=REPO/'console', env=env, stdout=unit_log, stderr=log, check=True, timeout=60)
            unit_text = (output/'unit-tests.tap').read_text()
            unit_count = int(re.search(r'^# tests (\d+)$', unit_text, re.M)[1])
            assert unit_count > 0 and re.search(r'^# fail 0$', unit_text, re.M)
            def source_hash():
                digest = hashlib.sha256()
                for file in sorted(file for folder in ('web', 'ui/src', 'ui/dist', 'ui/design', 'ui/.design') for file in (REPO/'console'/folder).rglob('*')):
                    if file.is_file():
                        digest.update(str(file.relative_to(REPO)).encode()+b'\0'+file.read_bytes())
                return digest.hexdigest()
            before = source_hash()
            build_env = env | {'GOOS': 'linux', 'GOARCH': arch, 'CGO_ENABLED': '0'}
            subprocess.run(['go', 'build', '-tags', 'consoleui', '-trimpath', '-o', str(output/'console'), '.'], cwd=REPO/'console', env=build_env, stdout=log, stderr=log, check=True, timeout=180)
            subprocess.run(['go', 'build', '-trimpath', '-o', str(output/'console-dev'), '.'], cwd=REPO/'console', env=build_env, stdout=log, stderr=log, check=True, timeout=180)
            run(['docker', 'pull', IMAGE])
            if subprocess.check_output(['docker', 'ps', '-aq', '--filter', 'name=^/'+name+'$'], env=env).strip():
                raise RuntimeError('test container name is already owned')
            owned = True
            baseline = []
            update = ['--update-snapshots=none']
            if target:
                (output/'candidate').mkdir()
                selected = ['ssp', 'dsp', 'dmp', 'ledger', 'analytics', 'portal'] if target == 'pages' else [target]
                for suite_name in selected:
                    baseline.extend(['-v', str(output/'candidate')+f':/work/tests/{suite_name}.spec.mjs-snapshots:rw'])
                update = [r'(^|/)('+ '|'.join(selected) +r')\.spec\.mjs$', '--update-snapshots=all']
            run(['docker', 'run', '--rm', '--init', '--name', name, '--network', 'none', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges', '--shm-size', '512m', '--user', f'{os.getuid()}:{os.getgid()}',
                 '-v', str(REPO/'console')+':/work:ro', '-v', str(output)+':/evidence', *baseline, '-w', '/work',
                 '-e', 'CONSOLE_E2E_OUTPUT=/evidence', '-e', 'CONSOLE_E2E_BINARY=/evidence/console', IMAGE, 'npx', 'playwright', 'test', *update])
            results = json.loads((output/'ui-report.json').read_text())
            for name, count in [('overview', 5), ('portal', 10), ('design', 3), ('ssp', 6), ('dsp', 5), ('dmp', 6), ('ledger', 7), ('analytics', 5), ('migration', 5)]:
                if target and name not in selected:
                    continue
                suite = next(s for s in results['suites'] if s['file'] == name+'.spec.mjs')
                assert len(suite['specs']) >= count, name+' suite incomplete'
            result = results['stats']
            assert result['expected'] > 0 and result['unexpected'] == result['flaky'] == result['skipped'] == 0
            assert source_hash() == before, 'UI source changed during measurement'
            report.update(passed=not target, candidate_only=bool(target), browser_tests=result['expected'], unit_tests=unit_count, source_sha256=before)
        finally:
            if owned:
                subprocess.run(['docker', 'rm', '-f', name], env=env, stdout=log, stderr=log, timeout=30)
            (output/'summary.json').write_text(json.dumps(report, indent=2)+'\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
