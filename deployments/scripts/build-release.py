#!/usr/bin/env python3
"""Build an immutable, reproducible release from a committed source revision."""
import sys
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile

SERVICES = ('ssp', 'dsp', 'dmp', 'console')
TOOLCHAIN = 'go1.27.5'


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def pack(source, destination, epoch):
    with destination.open('xb') as output:
        with gzip.GzipFile(filename='', mode='wb', fileobj=output, mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode='w') as archive:
                for path in sorted(source.rglob('*')):
                    if not path.is_file():
                        continue
                    entry = tarfile.TarInfo(path.relative_to(source).as_posix())
                    entry.size = path.stat().st_size
                    entry.mode = 0o755 if entry.name.startswith('bin/') else 0o644
                    entry.mtime = epoch
                    with path.open('rb') as data:
                        archive.addfile(entry, data)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--revision', required=True)
    parser.add_argument('--arch', choices=('arm64', 'amd64'), required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    def git(*command):
        return subprocess.check_output(['git', *command]).decode().strip()
    revision = git('rev-parse', '--verify', args.revision+'^{commit}')
    epoch = int(git('show', '-s', '--format=%ct', revision))
    tree = git('rev-parse', revision+'^{tree}')
    args.output.mkdir(parents=True, exist_ok=False)
    with tempfile.TemporaryDirectory(prefix='openads-release-') as scratch:
        source = Path(scratch)/'source'
        source.mkdir()
        raw = subprocess.check_output(['git', 'archive', revision])
        with tarfile.open(fileobj=io.BytesIO(raw)) as archive:
            archive.extractall(source, filter='data')
        stage = Path(scratch)/'release'
        (stage/'bin').mkdir(parents=True)
        environment = os.environ | {'GOTOOLCHAIN': TOOLCHAIN, 'GOWORK': 'off',
            'CGO_ENABLED': '0', 'GOOS': 'linux', 'GOARCH': args.arch}
        actual = subprocess.check_output(['go', 'version'], env=environment, text=True).strip()
        if not actual.startswith('go version '+TOOLCHAIN+' '):
            raise RuntimeError('unexpected Go toolchain')
        ui = source/'console/ui'
        bundle = (ui/'package-lock.json').is_file()
        if bundle:
            subprocess.run(['npm', 'ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=ui, check=True, stdout=sys.stderr)
            subprocess.run(['npm', 'run', 'build'], cwd=ui, check=True, stdout=sys.stderr)
        for service in SERVICES:
            tags = ['-tags', 'consoleui'] if bundle and service == 'console' else []
            subprocess.run(['go', 'build', *tags, '-trimpath', '-buildvcs=false', '-ldflags=-buildid=',
                '-o', str(stage/'bin'/service), '.' if service=='console' else './cmd/'+service],
                cwd=source/service, env=environment, check=True)
        import shutil
        # Historical revisions still require the legacy static tree.
        runtime = source/'console/runtime'
        shutil.copytree(runtime if bundle and runtime.is_dir() else source/'console/web', stage/'console-web')
        for service in ('ssp','dsp','dmp'):
            shutil.copytree(source/service/'migrations', stage/'migrations'/service)
        runbook = source/'docs/plan/iteration-8/release-recovery-plan.md'
        if not runbook.exists():
            runbook = source/'docs/plan/iteration-7/operations.md'
        shutil.copy(runbook, stage/'RUNBOOK.md')
        files = {p.relative_to(stage).as_posix(): sha(p) for p in sorted(stage.rglob('*')) if p.is_file()}
        capabilities=[]
        if (source/'identity/securehttp/tls.go').exists() and (source/'dmp/internal/dmp/revocation/journal.go').exists():
            capabilities=['workload-mtls-v1','revocation-journal-v1']
        manifest = {'capabilities':capabilities,'revision':revision, 'tree':tree, 'toolchain':TOOLCHAIN,
            'target':'linux/'+args.arch, 'source_epoch':epoch, 'files':files}
        (stage/'manifest.json').write_text(json.dumps(manifest, sort_keys=True, indent=2)+'\n')
        pack(stage, args.output/'release.tar.gz', epoch)
        (args.output/'manifest.json').write_text((stage/'manifest.json').read_text())
        (args.output/'SHA256SUMS').write_text(sha(args.output/'release.tar.gz')+'  release.tar.gz\n')
        print(json.dumps({'revision':revision, 'target':manifest['target'], 'archive_sha256':sha(args.output/'release.tar.gz')}))


if __name__ == '__main__':
    main()
