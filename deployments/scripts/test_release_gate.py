import contextlib
import copy
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('-', '_'), Path(__file__).with_name(name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


gate = load('release-gate')
component = load('component-sandbox')
builder = load('build-release')
guard = load('check-release')


class ReleaseGateTests(unittest.TestCase):
    def test_release_requires_300_qps_even_for_local_dev_error_limits(self):
        def window(seconds, qps):
            return dict(target_qps=qps, window_seconds=seconds, target=seconds*qps, written_in_window=seconds*qps)
        for sustained, seconds, warm in [(False,20,5), (True,1800,120)]:
            report = dict(capacity_scope='release', acceptance_profile='local-dev')
            measured = dict(report, duration_seconds=seconds, warmup=window(warm,300), load=window(seconds,300))
            gate.verify_release_capacity(report, measured, sustained)
            for change in [dict(capacity_scope='local'), dict(load=window(seconds,100)),
                           dict(warmup=window(warm,100)), dict(duration_seconds=600),
                           dict(load=dict(measured['load'], written_in_window=100*seconds))]:
                with self.assertRaises(RuntimeError):
                    gate.verify_release_capacity(report, measured | change, sustained)
            with self.assertRaises(RuntimeError):
                gate.verify_release_capacity(dict(report, capacity_scope='local'), measured, sustained)

    def test_relaxed_dmp_profile_is_explicit_bounded_and_not_a_strict_pass(self):
        children = {name: {'passed': True, 'written_in_window': 6000, 'all_checks_passed': True,
            'p95_ms': 5, 'p99_ms': 20,
            'p95_limit_ms': gate.component_latency.limits(name,'dmp-relaxed')['p95_ms'],
            'p99_limit_ms': gate.component_latency.limits(name,'dmp-relaxed')['p99_ms']} for name in gate.SCENARIOS}
        for name in gate.component_latency.DMP_SCENARIOS:
            children[name].update(p95_ms=200,p99_ms=500)
        report={'revision':'a'*40,'component_latency_profile':'dmp-relaxed','scenarios':children}
        self.assertEqual(gate.component_summary(report,'a'*40,'dmp-relaxed')['resolve-hit']['p99_limit_ms'],500)
        with self.assertRaises(RuntimeError):gate.component_summary(report,'a'*40)
        for scenario, field, invalid in [('resolve-hit','p95_ms',200.001),('resolve-miss','p99_ms',500.001),
                ('sdk','p99_ms',100.001),('bid','p95_ms',100.001),('outbox','all_checks_passed',False),
                ('settlement','written_in_window',5999),('resolve','p99_ms',float('nan')),
                ('resolve-hit','p99_limit_ms',501)]:
            bad=copy.deepcopy(report);bad['scenarios'][scenario][field]=invalid
            with self.subTest(scenario=scenario,field=field),self.assertRaises(RuntimeError):
                gate.component_summary(bad,'a'*40,'dmp-relaxed')
        bad=copy.deepcopy(report);bad['component_latency_profile']='standard'
        with self.assertRaises(RuntimeError):gate.component_summary(bad,'a'*40,'dmp-relaxed')
        for sustained in (False,True):
            for rotation in (False,True):
                result=gate.completed_milestones(sustained,rotation,'strict','dmp-relaxed')
                self.assertFalse(result['strict_capacity_accepted'])
                self.assertFalse(result['standard_component_latency_accepted'])
                self.assertTrue(result['gate_set'].startswith('I9-02-dmp-relaxed'))
                self.assertEqual(result['pending_milestones'],([] if sustained else ['I9-03'])+([] if rotation else ['I9-04']))

    def test_component_applies_p95_and_p99_in_the_selected_profile(self):
        report={'scenario':'resolve-hit','status':'passed','revision':'a'*40,'target_qps':300,'duration_seconds':20,
                'component_p95_limit_ms':200,'component_p99_limit_ms':500,
                'checks':{'expected_outcomes':True,'component_p95':True,'component_p99':True},
                'load':{'written_in_window':6000,'p95_ms':200,'p99_ms':500}}
        self.assertEqual(component.summarize(report,'a'*40,'dmp-relaxed')['p95_limit_ms'],200)
        with self.assertRaises(RuntimeError):component.summarize(report,'a'*40)
        for change in ({'checks':{'expected_outcomes':False}}, {'load':{'written_in_window':6000,'p95_ms':201,'p99_ms':400}},
                       {'scenario':'bid'}, {'load':{'written_in_window':5999,'p95_ms':100,'p99_ms':300}}):
            with self.subTest(change=change),self.assertRaises(RuntimeError):
                component.summarize(report|change,'a'*40,'dmp-relaxed')
        with self.assertRaises(ValueError):gate.component_latency.limits('resolve','unknown')
        with self.assertRaises(ValueError):gate.component_latency.limits('unknown','dmp-relaxed')

    def test_component_query_diagnostics_follow_measurement_and_do_not_mask_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            with patch.object(component.subprocess, 'run', side_effect=[subprocess.TimeoutExpired('docker',30), None]) as command:
                component.capture_query_diagnostics(Path(directory), 'owned-clickhouse')
            self.assertEqual(command.call_count, 2)
            for call in command.call_args_list:
                self.assertEqual(call.args[0][:5], ['docker','exec','owned-clickhouse','clickhouse-client','--query'])
            query = command.call_args_list[1].args[0][-1]
            self.assertIn('GROUP BY second, kind',query)
            self.assertNotIn('SELECT query,',query)
            self.assertIn('unavailable',(Path(directory)/'clickhouse-query-diagnostics.log').read_text())

    def test_public_source_mount_directories_are_readable_under_private_umask(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            archive = root / 'source.tar'
            with tarfile.open(archive, 'w') as output:
                folder = tarfile.TarInfo('mariadb-init');folder.type = tarfile.DIRTYPE;folder.mode = 0o777
                output.addfile(folder)
                file = tarfile.TarInfo('mariadb-init/init.sql');file.size = 7;file.mode = 0o666
                output.addfile(file, io.BytesIO(b'fixture'))
            private = root / 'private';private.mkdir(mode=0o700)
            previous = os.umask(0o077)
            try:
                with tarfile.open(archive) as source:source.extractall(private, filter=gate.public_source_filter)
            finally:
                os.umask(previous)
            self.assertEqual(private.stat().st_mode & 0o777, 0o700)
            self.assertEqual((private / 'mariadb-init').stat().st_mode & 0o777, 0o755)
            self.assertEqual((private / 'mariadb-init/init.sql').stat().st_mode & 0o777, 0o644)
            outside = tarfile.TarInfo('../outside')
            with self.assertRaises(tarfile.FilterError):gate.public_source_filter(outside, str(private))

    def test_rotation_and_short_capacity_cannot_clear_unexecuted_milestones(self):
        for profile in ('strict','local-dev'):
            for sustained in (False,True):
                for rotation in (False,True):
                    with self.subTest(profile=profile,sustained=sustained,rotation=rotation):
                        result=gate.completed_milestones(sustained,rotation,profile)
                        self.assertEqual(result['pending_milestones'],([] if sustained else ['I9-03'])+([] if rotation else ['I9-04']))
                        self.assertEqual(result['strict_capacity_accepted'],sustained and profile=='strict')
                        self.assertEqual(result['certificate_rotation_accepted'],rotation)
                        self.assertNotIn('release_approved',result)
                        if sustained and rotation:self.assertEqual(result['gate_set'],'I9-02+I9-03'+('-local-dev' if profile=='local-dev' else '')+'+I9-04')

    def test_reports_cannot_impersonate_another_acceptance_profile(self):
        with tempfile.TemporaryDirectory() as directory:
            path=Path(directory)/'report.json'
            for actual in ('strict','local-dev',None,'unknown'):
                path.write_text(json.dumps({'passed':True,**({'acceptance_profile':actual} if actual is not None else {})}))
                for expected in ('strict','local-dev'):
                    with self.subTest(actual=actual,expected=expected):
                        if (actual or 'strict')==expected:gate.read_report(path,expected)
                        else:
                            with self.assertRaises(RuntimeError):gate.read_report(path,expected)

    def test_warmup_keeps_cold_no_fill_separate_from_formal_window(self):
        with tempfile.TemporaryDirectory() as directory:
            result = {'written_in_window': 1500, 'transport_errors': {}, 'outcomes': {'filled': 1498, 'no_fill': 2}}
            with patch.object(component.subprocess, 'check_output', return_value=json.dumps(result).encode()):
                observed = component.warmup(Path(directory), {'placement': 'synthetic', 'origin': 'https://single.test'}, 'owned-app', 'sdk')
            self.assertEqual(observed['no_fill'], 2)
            self.assertEqual(observed['written_in_window'], 1500)
            self.assertTrue((Path(directory) / 'sdk-warmup.json').exists())
            result['outcomes'] = {'no_fill': 1500}
            with patch.object(component.subprocess, 'check_output', return_value=json.dumps(result).encode()):
                with self.assertRaises(RuntimeError):
                    component.warmup(Path(directory), {'placement': 'synthetic', 'origin': 'https://single.test'}, 'owned-app', 'sdk')

    def test_fanout_uses_fresh_domain_and_syncs_both_endpoint_registries(self):
        environment = {'FILLED_PATH_SITE_DOMAIN': 'single.test', 'SSP_ADMIN_TOKEN': 'private-ssp', 'DSP_ADMIN_TOKEN': 'private-dsp'}
        responses = [io.BytesIO(json.dumps([{'id': 'endpoint-a'}, {'id': 'endpoint-b'}]).encode()),
                     io.BytesIO(b'{"accepted_count":2}'),
                     io.BytesIO(b'{"whitelist":[{"creative_id":"creative-a","review_state":"pending"}]}'),
                     io.BytesIO(b'{}'),
                     io.BytesIO(b'{"accepted_count":2}'),
                     io.BytesIO(b'{"whitelist":[{"creative_id":"creative-b","review_state":"approved"}]}')]
        with (patch.object(component.subprocess, 'run') as seed,
              patch.object(component.urllib.request, 'urlopen', side_effect=responses) as request,
              patch.object(component.time, 'sleep')):
            component.prepare_fanout(environment)
        self.assertEqual(seed.call_args.kwargs['env']['FILLED_PATH_SITE_DOMAIN'], 'single-fanout.test')
        self.assertEqual(environment['FILLED_PATH_SITE_DOMAIN'], 'single.test')
        synced = [json.loads(call.args[0].data)['dsp_endpoint_id'] for call in request.call_args_list
                  if call.args[0].full_url.endswith('/ssp/creative-registry/sync')]
        self.assertEqual(synced, ['endpoint-a', 'endpoint-b'])
        reviewed = [call.args[0].full_url for call in request.call_args_list
                    if '/creative-reviews/' in call.args[0].full_url]
        self.assertEqual(len(reviewed), 1)
        self.assertIn('creative-a', reviewed[0])

    def test_failed_sandbox_still_releases_its_network_and_retains_original_exit(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config = root / 'compose.json'
            config.write_text('{}')
            runner = gate.Gate(root, {})
            failure = subprocess.CalledProcessError(37, ['sandbox'])
            for cleanup_failure in (None, RuntimeError('cleanup unavailable')):
                results = [failure, cleanup_failure, '', ''] if cleanup_failure else [failure, None, '', '']
                with self.subTest(cleanup_failure=bool(cleanup_failure)), patch.object(runner, 'command', side_effect=results) as command:
                    with self.assertRaises(subprocess.CalledProcessError) as caught:
                        runner.sandbox_command(['sandbox'], root, [('owned-project', config)])
                    self.assertEqual(caught.exception.returncode, 37)
                    cleanup = command.call_args_list[1].args[0]
                    self.assertIn('owned-project', cleanup)
                    self.assertIn('down', cleanup)
                    self.assertNotIn('--volumes', cleanup)

    def test_real_subprocess_failure_is_nonzero_and_output_stays_private(self):
        with tempfile.TemporaryDirectory() as directory:
            runner = gate.Gate(Path(directory), {})
            with contextlib.redirect_stdout(io.StringIO()), self.assertRaises(subprocess.CalledProcessError):
                runner.step('source-checks', lambda: runner.command([
                    sys.executable, '-c', 'import sys; print("secret-token"); sys.exit(37)']))
            report = json.loads((Path(directory) / 'report.json').read_text())
            self.assertEqual(report['stages'][0]['exit_code'], 37)
            self.assertNotIn('secret-token', json.dumps(report))
            self.assertIn('secret-token', (Path(directory) / 'source-checks.log').read_text())

    def test_command_failure_and_interrupt_persist_failure_without_secrets(self):
        for failure in (subprocess.CalledProcessError(37, ['secret-command'], output='secret-token'),
                        KeyboardInterrupt('secret-token'), RuntimeError('secret-token')):
            with self.subTest(failure=type(failure).__name__), tempfile.TemporaryDirectory() as directory:
                runner = gate.Gate(Path(directory), {})

                def fail():
                    raise failure

                with contextlib.redirect_stdout(io.StringIO()), self.assertRaises(type(failure)):
                    runner.step('components', fail)
                report = json.loads((Path(directory) / 'report.json').read_text())
                self.assertEqual(report['status'], 'failed')
                self.assertFalse(report['release_approved'])
                self.assertEqual(report['stages'][0]['exit_code'], 37 if isinstance(failure, subprocess.CalledProcessError) else 130 if isinstance(failure, KeyboardInterrupt) else 1)
                self.assertNotIn('secret', json.dumps(report))

    def test_missing_or_unsuccessful_child_report_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'child.json'
            with self.assertRaises(FileNotFoundError):
                gate.read_report(path)
            for value in ({}, {'passed': False}, {'passed': 'true'}, {'passed': 1}):
                with self.subTest(value=value):
                    path.write_text(json.dumps(value))
                    with self.assertRaises(RuntimeError):
                        gate.read_report(path)

    def test_component_reports_require_every_scenario_and_only_copy_safe_scalars(self):
        child = {'passed': True, 'written_in_window': 6000, 'p95_ms': 5, 'p99_ms': 20,
                 'all_checks_passed': True, 'raw_subject': 'secret-subject', 'token': 'secret-token'}
        report = {'revision': 'a' * 40, 'scenarios': {name: dict(child) for name in gate.SCENARIOS}}
        clean = gate.component_summary(report, 'a' * 40)
        self.assertEqual(len(clean), 12)
        self.assertNotIn('secret', json.dumps(clean))
        for kind in ('wrong_revision', 'missing_scenario', 'failed', 'missing_write', 'tail_latency', 'nan'):
            value = copy.deepcopy(report)
            if kind == 'wrong_revision':
                value['revision'] = 'b' * 40
            elif kind == 'missing_scenario':
                del value['scenarios']['replay']
            else:
                key, data = {'failed': ('passed', False), 'missing_write': ('written_in_window', 5999),
                             'tail_latency': ('p99_ms', 101), 'nan': ('p99_ms', float('nan'))}[kind]
                value['scenarios']['sdk'][key] = data
            with self.subTest(kind=kind), self.assertRaises(RuntimeError):
                gate.component_summary(value, 'a' * 40)

    def test_component_summary_does_not_accept_empty_checks_or_other_candidate(self):
        report = {'status': 'passed', 'scenario': 'sdk', 'revision': 'a' * 40, 'target_qps': 300, 'duration_seconds': 20,
                  'checks': {'actual_writes': True}, 'load': {'written_in_window': 6000, 'p95_ms': 2, 'p99_ms': 3},
                  'subject': 'secret-subject'}
        self.assertNotIn('secret', json.dumps(component.summarize(report, 'a' * 40)))
        for change in ({'checks': {}}, {'checks': {'actual_writes': False}}, {'revision': 'b' * 40},
                       {'duration_seconds': 1}, {'target_qps': 299}, {'load': {'written_in_window': 5999}}):
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                component.summarize(report | change, 'a' * 40)

    def test_release_identity_inventory_and_tampering_fail_closed(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            stage = root / 'stage'
            files = [*(f'bin/{s}' for s in gate.SERVICES), 'console-web/index.html', 'RUNBOOK.md',
                     *(f'migrations/{s}/001.sql' for s in ('ssp', 'dsp', 'dmp'))]
            for name in files:
                path = stage / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text('fixture')
            manifest = {'revision': 'a' * 40, 'tree': 'b' * 40, 'target': 'linux/arm64', 'toolchain': 'go1.27.5',
                        'capabilities': sorted(guard.SHARED_CAPABILITIES),
                        'files': {name: builder.sha(stage / name) for name in files}}

            def pack():
                (stage / 'manifest.json').write_text(json.dumps(manifest))
                (root / 'release.tar.gz').unlink(missing_ok=True)
                builder.pack(stage, root / 'release.tar.gz', 123)
                (root / 'manifest.json').write_text(json.dumps(manifest))
                (root / 'SHA256SUMS').write_text(builder.sha(root / 'release.tar.gz') + '  release.tar.gz\n')

            pack()
            gate.validate_release(guard, root, 'a' * 40, 'b' * 40, 'arm64')
            manifest['toolchain'] = 'go1.27.4'
            pack()
            with self.assertRaises(RuntimeError):
                gate.validate_release(guard, root, 'a' * 40, 'b' * 40, 'arm64')
            manifest['toolchain'] = 'go1.27.5'
            pack()
            for revision, tree, arch in [('c' * 40, 'b' * 40, 'arm64'), ('a' * 40, 'c' * 40, 'arm64'), ('a' * 40, 'b' * 40, 'amd64')]:
                with self.subTest(revision=revision, tree=tree, arch=arch), self.assertRaises(RuntimeError):
                    gate.validate_release(guard, root, revision, tree, arch)
            (stage / 'bin/console').unlink()
            del manifest['files']['bin/console']
            pack()
            with self.assertRaises(RuntimeError):
                gate.validate_release(guard, root, 'a' * 40, 'b' * 40, 'arm64')
            (root / 'release.tar.gz').write_bytes(b'tampered')
            with self.assertRaises(RuntimeError):
                gate.validate_release(guard, root, 'a' * 40, 'b' * 40, 'arm64')


if __name__ == '__main__':
    unittest.main()
