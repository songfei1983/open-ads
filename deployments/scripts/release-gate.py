#!/usr/bin/env python3
"""Run the I9-02 manual release checks against one immutable Git candidate."""
import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import json
import math
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess
import sys
import tarfile
import tempfile
import traceback

import component_latency

REPO = Path(__file__).resolve().parents[2]
SERVICES = ('ssp', 'dsp', 'dmp', 'console')
MODULES = ('identity', *SERVICES)
SCENARIOS = component_latency.SCENARIOS
GOVULNCHECK_VERSION = 'v1.10.0'


def now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def require(condition):
    if not condition:
        raise RuntimeError('release gate validation failed')


def public_source_filter(member, destination):
    member = tarfile.data_filter(member, destination)
    # data_filter leaves directory modes unset; umask 077 would block datastore UIDs.
    if member is not None and member.isdir():
        member = member.replace(mode=0o755)
    return member


def read_report(path, profile=None):
    value = json.loads(path.read_text())
    require(value.get('passed') is True)
    if profile is not None:
        require(profile in ('strict','local-dev') and value.get('acceptance_profile','strict') == profile)
    return value


def verify_release_capacity(report, measured, sustained):
    require(report.get('capacity_scope') == measured.get('capacity_scope') == 'release')
    duration = 1800 if sustained else 20
    require(measured['duration_seconds'] == duration)
    for key, seconds in (('warmup', 120 if sustained else 5), ('load', duration)):
        window = measured[key]
        require(window['target_qps'] == 300 and window['window_seconds'] == seconds)
        require(window['target'] == window['written_in_window'] == 300 * seconds)


def completed_milestones(sustained, rotation, profile, component_profile='standard'):
    require(profile in ('strict','local-dev'))
    require(component_profile in component_latency.PROFILES)
    scope='I9-02'+('-dmp-relaxed' if component_profile=='dmp-relaxed' else '')+(('+I9-03'+('-local-dev' if profile=='local-dev' else '')) if sustained else '')+('+I9-04' if rotation else '')
    return {'gate_set':scope,'pending_milestones':([] if sustained else ['I9-03'])+([] if rotation else ['I9-04']),
            'strict_capacity_accepted':sustained and profile=='strict' and component_profile=='standard',
            'standard_component_latency_accepted':component_profile=='standard','certificate_rotation_accepted':rotation}


def component_summary(report, revision, profile='standard'):
    require(report.get('diagnostic',False) is False)
    require(report['revision'] == revision and set(report['scenarios']) == set(SCENARIOS))
    require(profile in component_latency.PROFILES and report.get('component_latency_profile','standard')==profile)
    summaries = {}
    for name in SCENARIOS:
        child = report['scenarios'][name]
        require(child['passed'] is True and child['all_checks_passed'] is True and child['written_in_window'] == 6000)
        values = {key: float(child[key]) for key in ('p95_ms', 'p99_ms')}
        thresholds = component_latency.limits(name, profile)
        require(all(math.isfinite(value) and 0 <= value <= thresholds[key] for key,value in values.items()))
        require(values['p95_ms'] <= values['p99_ms'])
        for key,limit in thresholds.items():
            declared = key.replace('_ms','_limit_ms')
            if profile!='standard' or declared in child:
                require(child.get(declared)==limit)
        summaries[name] = {'passed': True, 'written_in_window': 6000, **values,
                           'p95_limit_ms': thresholds['p95_ms'], 'p99_limit_ms': thresholds['p99_ms'], 'all_checks_passed': True}
    return summaries


def validate_release(guard, directory, revision, tree, arch):
    manifest = guard.verify_release(directory, 'shared')
    require(manifest['revision'] == revision and manifest['tree'] == tree)
    require(manifest['target'] == 'linux/' + arch and manifest['toolchain'] == 'go1.27.5')
    required = {*(f'bin/{service}' for service in SERVICES), 'console-web/index.html', 'RUNBOOK.md'}
    require(required <= manifest['files'].keys())
    for service in ('ssp', 'dsp', 'dmp'):
        require(any(name.startswith(f'migrations/{service}/') for name in manifest['files']))
    return manifest


class Gate:
    def __init__(self, output, environment):
        self.output = output
        self.env = environment
        self.report = {'schema_version': 1, 'gate_set': 'I9-02', 'status': 'running',
                       'release_approved': False, 'pending_milestones': ['I9-03', 'I9-04'],
                       'started_at': now(), 'candidate': None, 'rollback': None, 'stages': []}
        self.stage = None
        self.write()

    def write(self):
        temporary = self.output / 'report.json.tmp'
        temporary.write_text(json.dumps(self.report, indent=2) + '\n')
        temporary.replace(self.output / 'report.json')

    def step(self, name, action):
        self.stage = {'name': name, 'status': 'running', 'started_at': now()}
        self.report['stages'].append(self.stage)
        self.write()
        print(name + ': running', flush=True)
        try:
            summary = action()
        except (Exception, KeyboardInterrupt) as error:
            code = error.returncode if isinstance(error, subprocess.CalledProcessError) else 130 if isinstance(error, KeyboardInterrupt) else 1
            self.stage.update(status='failed', exit_code=code, finished_at=now())
            self.report.update(status='failed', finished_at=now())
            self.write()
            with (self.output / (name + '.log')).open('a') as log:
                traceback.print_exc(file=log)
            raise
        self.stage.update(status='passed', exit_code=0, finished_at=now(), summary=summary)
        self.write()
        print(name + ': passed', flush=True)
        return summary

    def command(self, arguments, cwd=None, extra_env=None, capture=False):
        with (self.output / (self.stage['name'] + '.log')).open('ab') as log:
            process = subprocess.Popen([str(a) for a in arguments], cwd=cwd,
                                       env=self.env | (extra_env or {}), start_new_session=True,
                                       stdout=subprocess.PIPE if capture else log, stderr=log)
            try:
                result, _ = process.communicate()
            except KeyboardInterrupt:
                os.killpg(process.pid, signal.SIGINT)
                try:
                    process.wait(timeout=30)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)
                    process.wait()
                raise
            if process.returncode:
                raise subprocess.CalledProcessError(process.returncode, arguments)
            return result.decode().strip() if capture else None

    def sandbox_command(self, arguments, source, projects):
        failure = None
        try:
            self.command(arguments, cwd=source)
        except (Exception, KeyboardInterrupt) as error:
            failure = error
        try:
            for project, config in projects:
                if config.exists():
                    # Keep data volumes and private evidence; release containers and scarce subnets.
                    self.command(['docker', 'compose', '-p', project, '-f', config, 'down', '--remove-orphans'])
                selector = 'label=com.docker.compose.project=' + project
                for command in (['docker', 'ps', '-aq'], ['docker', 'network', 'ls', '-q']):
                    require(not self.command(command + ['--filter', selector], capture=True))
        except (Exception, KeyboardInterrupt):
            if failure is None:
                raise
        if failure is not None:
            raise failure


def execute(args, gate):
    root = gate.output
    source = root / 'source'
    identities = {}
    lock = None

    def preflight():
        nonlocal lock
        lock_path = Path(tempfile.gettempdir()) / f'openads-release-gate-{os.getuid()}.lock'
        lock = os.fdopen(os.open(lock_path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600), 'w')
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        for tool in ('git', 'go', 'gofmt', 'make', 'docker', 'openssl', 'bash', 'curl', 'ps'):
            require(shutil.which(tool, path=gate.env['PATH']) is not None)
        for name, value in [('candidate', args.revision), ('rollback', args.rollback_revision)]:
            revision = gate.command(['git', 'rev-parse', '--verify', '--end-of-options', value + '^{commit}'], cwd=REPO, capture=True)
            require(re.fullmatch('[0-9a-f]{40}', revision) is not None)
            tree = gate.command(['git', 'rev-parse', revision + '^{tree}'], cwd=REPO, capture=True)
            identities[name] = {'revision': revision, 'tree': tree, 'target': 'linux/' + args.arch}
            gate.report[name] = identities[name]
        require(identities['candidate']['revision'] != identities['rollback']['revision'])
        architecture = gate.command(['docker', 'info', '--format', '{{.Architecture}}'], capture=True)
        require({'aarch64': 'arm64', 'arm64': 'arm64', 'x86_64': 'amd64', 'amd64': 'amd64'}.get(architecture) == args.arch)
        for project in ('openads-i8-release-' + args.label, 'openads-i8-release-' + args.label + '-restore',
                        'openads-i9-components-' + args.label, 'openads-i8-shared-' + args.label):
            selector = 'label=com.docker.compose.project=' + project
            for command in (['docker', 'ps', '-aq'], ['docker', 'volume', 'ls', '-q'], ['docker', 'network', 'ls', '-q']):
                require(not gate.command(command + ['--filter', selector], capture=True))
        for port in (8080, 8081, 8082, 8083, 18081):
            with socket.socket() as probe:
                probe.settimeout(1)
                require(probe.connect_ex(('127.0.0.1', port)) != 0)
        archive = root / 'source.tar'
        with archive.open('wb') as output:
            subprocess.run(['git', 'archive', identities['candidate']['revision']], cwd=REPO,
                           env=gate.env, stdout=output, stderr=subprocess.DEVNULL, check=True)
        source.mkdir()
        with tarfile.open(archive) as exported:
            exported.extractall(source, filter=public_source_filter)
        return {'fixed_source_exported': True, 'native_architecture': args.arch, 'ports_available': True}

    def source_checks():
        for module in MODULES:
            cwd = source / module
            require(not gate.command(['gofmt', '-l', '.'], cwd=cwd, capture=True))
            for command in (['go', 'vet', './...'], ['go', 'test', '-race', '-count=1', './...']):
                gate.command(command, cwd=cwd, extra_env={'GOWORK': 'off'})
        gate.command([sys.executable, '-m', 'unittest', 'discover', '-s', 'deployments/scripts', '-p', 'test_*.py'], cwd=source)
        gate.command([sys.executable, '-m', 'unittest', 'discover', '-s', 'ssp/scripts', '-p', 'test_*.py'], cwd=source)
        return {'modules': list(MODULES), 'noncached_race_and_vet': True, 'python_tools_passed': True}

    def vulnerability():
        tools = root / 'tools'
        tools.mkdir()
        gate.command(['go', 'install', 'golang.org/x/vuln/cmd/govulncheck@' + GOVULNCHECK_VERSION],
                     cwd=source, extra_env={'GOBIN': str(tools)})
        gate.command(['make', 'vulnerability-check', 'GOVULNCHECK=' + str(tools / 'govulncheck')], cwd=source)
        return {'scanner_version': GOVULNCHECK_VERSION, 'module_count': len(MODULES), 'including_tests': True}

    manifests = {}

    def artifacts():
        spec = importlib.util.spec_from_file_location('release_guard', source / 'deployments/scripts/check-release.py')
        guard = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(guard)
        for name, identity in [('candidate-a', identities['candidate']), ('candidate-b', identities['candidate']), ('rollback', identities['rollback'])]:
            directory = root / name
            gate.command([sys.executable, source / 'deployments/scripts/build-release.py', '--revision', identity['revision'],
                          '--arch', args.arch, '--output', directory], cwd=REPO)
            manifests[name] = validate_release(guard, directory, identity['revision'], identity['tree'], args.arch)
        require(sha(root / 'candidate-a/release.tar.gz') == sha(root / 'candidate-b/release.tar.gz'))
        expanded = root / 'candidate-files'
        expanded.mkdir()
        with tarfile.open(root / 'candidate-a/release.tar.gz') as archive:
            archive.extractall(expanded, filter='data')
        for service in SERVICES:
            gate.command([root / 'tools/govulncheck', '-mode=binary', expanded / 'bin' / service], cwd=source)
        return {'archive_sha256': sha(root / 'candidate-a/release.tar.gz'),
                'rollback_archive_sha256': sha(root / 'rollback/release.tar.gz'),
                'reproducible': True, 'binary_scans_passed': len(SERVICES), 'capability_profile': 'shared'}

    image_tag = None

    def images():
        nonlocal image_tag
        image_tag = 'gate-' + args.label + '-' + identities['candidate']['revision'][:12]
        summaries = []
        for service in SERVICES:
            image = f'openads-i8-{service}:{image_tag}'
            gate.command(['docker', 'build', '--platform', 'linux/' + args.arch, '--target', 'runtime',
                          '--build-arg', 'VCS_REF=' + identities['candidate']['revision'],
                          '-f', source / service / 'Dockerfile', '-t', image, source], cwd=source)
            info = json.loads(gate.command(['docker', 'image', 'inspect', image], capture=True))[0]
            require(info['Os'] == 'linux' and info['Architecture'] == args.arch)
            require(info['Config']['Labels']['org.opencontainers.image.revision'] == identities['candidate']['revision'])
            digest = gate.command(['docker', 'run', '--rm', '--entrypoint', 'sha256sum', image, '/' + service], capture=True).split()[0]
            require(digest == manifests['candidate-a']['files']['bin/' + service])
            summaries.append({'service': service, 'id': info['Id'], 'architecture': args.arch, 'binary_sha256': digest})
        return {'images': summaries}

    def recovery():
        output = root / 'recovery'
        gate.sandbox_command([sys.executable, source / 'deployments/scripts/release-recovery.py',
                              '--old', root / 'rollback', '--new', root / 'candidate-a', '--label', args.label, '--output', output],
                             source, [('openads-i8-release-' + args.label + suffix, source / 'deployments/docker-compose.yml') for suffix in ('', '-restore')])
        report = read_report(output / 'report.json')
        require(report['artifacts']['new'] == identities['candidate'] | {'toolchain': 'go1.27.5'})
        require(report['artifacts']['old'] == identities['rollback'] | {'toolchain': 'go1.27.5'})
        required = {'quiescent-backup', 'compatible-application-rollback', 'clickhouse-restored-facts-match', 'fresh-volume-restore-with-source-offline'}
        require(required <= {s['step'] for s in report['steps']})
        return {'report_sha256': sha(output / 'report.json'), 'upgrade_rollback_and_offline_restore': True}

    def components():
        output = root / 'components'
        gate.sandbox_command([sys.executable, source / 'deployments/scripts/component-sandbox.py',
                              '--release', root / 'candidate-a', '--label', args.label, '--output', output,
                              *(['--latency-profile',args.component_latency_profile] if args.component_latency_profile!='standard' else [])],
                             source, [('openads-i9-components-' + args.label, source / 'deployments/docker-compose.yml')])
        report = read_report(output / 'report.json')
        summaries = component_summary(report, identities['candidate']['revision'], args.component_latency_profile)
        return {'report_sha256': sha(output / 'report.json'), 'qps': 300, 'duration_seconds': 20,
                'warmup_seconds': 5, 'prewarmed_scenarios': ['sdk', 'fanout'],
                'component_latency_profile': args.component_latency_profile,
                'scenarios': summaries, 'topology': 'one SSP, one DSP, one DMP; fanout uses two endpoints to the same DSP'}

    def shared():
        output = root / 'shared'
        gate.sandbox_command([sys.executable, source / 'deployments/scripts/shared-sandbox.py',
                              '--release', root / 'candidate-a', '--image-tag', image_tag, '--label', args.label, '--output', output,
                              '--acceptance-profile',args.acceptance_profile,'--release-capacity',
                              *(['--rotate-certificates'] if args.rotate_certificates else []),
                              *(['--sustained', '30'] if args.sustained else [])],
                             source, [('openads-i8-shared-' + args.label, output / 'compose.json')])
        report = read_report(output / 'report.json',args.acceptance_profile)
        require(report['revision'] == identities['candidate']['revision'])
        require(report['notice_routing'] == 'per-instance')
        required = {'verified-immutable-runtime-identities', 'TLS-300-QPS-release-gate', 'independent-incremental-restore', 'recovery-fails-closed'}
        require(required <= {s['step'] for s in report['steps']})
        spec = importlib.util.spec_from_file_location('shared_capacity', source / 'deployments/scripts/shared-capacity.py')
        capacity = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(capacity)
        measured = read_report(output / 'capacity-report.json',args.acceptance_profile)
        require(measured['revision'] == identities['candidate']['revision'])
        verify_release_capacity(report, measured, args.sustained)
        require(measured['notice_routing'] == report['notice_routing'])
        summary = capacity.public_summary(measured)
        require(summary['qps'] == 300 and summary['capacity_scope'] == 'release')
        result={'report_sha256': sha(output / 'report.json'), 'native_mtls': True, 'real_dsp_replicas': True,
                'qps': 300, 'duration_seconds': measured['duration_seconds'], 'incremental_revocation_restore': True,
                'capacity_report_sha256': sha(output / 'capacity-report.json'), 'capacity': summary}
        if args.rotate_certificates:
            steps=[s['step'] for s in report['steps']]
            require(steps.count('certificate-rotation')==1 and steps.index('certificate-rotation')<steps.index('independent-incremental-restore'))
            spec=importlib.util.spec_from_file_location('certificate_rotation',source/'deployments/scripts/certificate-rotation.py')
            rotation=importlib.util.module_from_spec(spec);spec.loader.exec_module(rotation)
            result['certificate_rotation']=rotation.summary(read_report(output/'rotation-report.json'),identities['candidate']['revision'])
            recorded=next(s for s in report['steps'] if s['step']=='certificate-rotation')
            require(all(recorded.get(key)==value for key,value in result['certificate_rotation'].items()))
            result['rotation_report_sha256']=sha(output/'rotation-report.json')
        return result

    try:
        for name, action in [('preflight', preflight), ('source-checks', source_checks), ('vulnerability', vulnerability),
                             ('artifacts', artifacts), ('images', images), ('recovery', recovery),
                             ('components', components), ('shared', shared)]:
            gate.step(name, action)
        gate.report.update(status='passed', finished_at=now())
        gate.report.update(completed_milestones(args.sustained,args.rotate_certificates,args.acceptance_profile,args.component_latency_profile))
        gate.write()
    finally:
        if lock is not None:
            lock.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--revision', required=True)
    parser.add_argument('--rollback-revision', required=True)
    parser.add_argument('--arch', choices=('arm64', 'amd64'), required=True)
    parser.add_argument('--label', required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--sustained', action='store_true', help='include the fixed 30-minute I9-03 shared acceptance')
    parser.add_argument('--acceptance-profile',choices=('strict','local-dev'),default='strict')
    parser.add_argument('--component-latency-profile',choices=component_latency.PROFILES,default='standard')
    parser.add_argument('--rotate-certificates',action='store_true',help='include controlled I9-04 certificate rotation and post-rotation recovery')
    args = parser.parse_args()
    if not re.fullmatch('[a-z0-9-]{1,25}', args.label):
        parser.error('label must be 1-25 lowercase letters, digits or hyphens')
    os.umask(0o077)
    args.output = args.output.resolve()
    if args.output.is_relative_to(REPO):
        parser.error('private output must be outside the repository')
    args.output.mkdir(mode=0o700, parents=True, exist_ok=False)
    # Keep tooling configuration; application/Compose credentials must use fresh sandbox defaults.
    allowed = ('PATH', 'HOME', 'TMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'DOCKER_HOST',
               'DOCKER_CONTEXT', 'DOCKER_CONFIG', 'SSL_CERT_FILE', 'SSL_CERT_DIR', 'HTTP_PROXY', 'HTTPS_PROXY', 'NO_PROXY')
    environment = {key: os.environ[key] for key in allowed if key in os.environ}
    environment.update(GOTOOLCHAIN='go1.27.5', GOENV='off', GOFLAGS='', PYTHONDONTWRITEBYTECODE='1')
    gate = Gate(args.output, environment)
    gate.report['acceptance_profile'] = args.acceptance_profile
    gate.report['component_latency_profile'] = args.component_latency_profile
    gate.report['standard_component_latency_accepted'] = False
    if args.component_latency_profile!='standard':
        gate.report['gate_set'] = 'I9-02-dmp-relaxed'
    gate.report['strict_capacity_accepted'] = False
    gate.write()
    try:
        execute(args, gate)
    except (Exception, KeyboardInterrupt):
        print('release gate failed; inspect the private stage logs', file=sys.stderr)
        return 1
    print(args.acceptance_profile+': '+gate.report['gate_set']+' passed; pending='+','.join(gate.report['pending_milestones'])+'; release remains unapproved',flush=True)
    return 0


if __name__ == '__main__':
    sys.exit(main())
