import copy
import importlib.util
import json
from pathlib import Path
import unittest
import tempfile
from unittest import mock

spec = importlib.util.spec_from_file_location('shared_capacity', Path(__file__).with_name('shared-capacity.py'))
capacity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(capacity)


class SharedCapacityTests(unittest.TestCase):
    def test_database_diagnostic_preserves_binary_innodb_output(self):
        raw=b'INNODB STATUS\nSELECT lock_key = "\xff\x80"\n'
        def binary_status(query, **options):
            self.assertTrue(query.startswith('SHOW ENGINE INNODB STATUS'))
            self.assertEqual(options['timeout'],8)
            return raw.decode('utf-8')
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory)
            result=capacity.capture_database_diagnostic(root,binary_status)
            self.assertTrue(result['database_diagnostic_captured'])
            self.assertEqual((root/'database-diagnostic.bin').read_bytes(),raw)
            self.assertIn('INNODB STATUS',(root/'database-diagnostic.txt').read_text())
            self.assertIn('\\xff\\x80',(root/'database-diagnostic.txt').read_text())

    def test_database_disk_rejects_invalid_observations(self):
        valid = 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/vda 20000000 10000000 9000000 53% /var/lib/mysql\n'
        with mock.patch.object(capacity.subprocess, 'check_output', return_value=valid):
            self.assertEqual(capacity.database_disk('owned-db')['available_bytes'], 9000000*1024)
        for raw in ('', valid+valid, valid.replace('9000000', '-1'), valid.replace('9000000', '30000000')):
            with self.subTest(raw=raw), mock.patch.object(capacity.subprocess, 'check_output', return_value=raw):
                with self.assertRaises(RuntimeError): capacity.database_disk('owned-db')

    def test_low_disk_prevents_any_warmup_write(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with (mock.patch.object(capacity.subprocess, 'check_output', return_value='4'),
                  mock.patch.object(capacity, 'database_disk', return_value={'total_bytes':64*1024**3,'available_bytes':7*1024**3}),
                  mock.patch.object(capacity.subprocess, 'Popen') as sender):
                with self.assertRaises(RuntimeError):
                    capacity.measure(root, 'a'*40, {'amount_micros':4200}, root/'unused', {}, {'mariadb':'owned-db'},
                        lambda role:{}, lambda *a,**kw:'', 1800, 'per-instance')
                sender.assert_not_called()
            report = json.loads((root/'capacity-report.json').read_text())
            self.assertEqual(report['phase'],'failed')
            self.assertEqual(report['database_disk_before']['available_bytes'],7*1024**3)

    def test_low_or_missing_disk_sample_cannot_pass(self):
        report = self.report()
        report['samples'][-1]['database_disk']['available_bytes'] = capacity.DISK_FLOOR_BYTES-1
        self.assertFalse(capacity.checks(report,4200)['disk_headroom'])
        del report['samples'][-1]['database_disk']
        with self.assertRaises(KeyError):capacity.checks(report,4200)

    def test_preparation_failure_still_retains_private_diagnostics(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def unavailable(*args, **kwargs):
                raise RuntimeError('unavailable')
            with mock.patch.object(capacity.subprocess, 'check_output', side_effect=RuntimeError('host observation failed')):
                with self.assertRaises(RuntimeError):
                    capacity.measure(root, 'a'*40, {'amount_micros':4200}, root/'unused', {}, {},
                        lambda role:{'ready':1}, unavailable, 20, 'per-instance', diagnostic=lambda:{'private':'metadata'})
            report = json.loads((root/'capacity-report.json').read_text())
            self.assertEqual(report['phase'], 'failed')
            self.assertEqual(report['error_diagnostic'], {'private':'metadata'})
            self.assertEqual(set(report['error_metrics']), set(capacity.APPLICATIONS))

    def report(self, duration=20, qps=300):
        target = qps * duration
        state = {'notice_pending':0, 'notice_oldest':0, 'notice_failed':0, 'notice_delivered':0, 'budget_errors': 0, 'underflow': 0, 'pending': 0, 'oldest_pending_seconds': 0,
                 'quarantined': 0, 'budget_spent_errors': 0, 'payable_count': 0, 'payable_micros': 0,
                 'spend_count': 0, 'spend_micros': 0, 'db_status': {k: '0' for k in (
                     'THREADS_CONNECTED', 'THREADS_RUNNING', 'INNODB_ROW_LOCK_WAITS', 'INNODB_ROW_LOCK_TIME')}}
        metrics = {role: {**{key: 1 for key in capacity.RUNTIME_KEYS}, 'open_ads_http_errors_total': 0,
                         'open_ads_dsp_decision_duration_seconds_count': 0, 'open_ads_dsp_decision_errors_total': 0,'open_ads_dsp_decision_timeouts_total':0,
                         'open_ads_ssp_notice_outbox_stats_age_seconds':1,
                         'open_ads_ssp_notice_outbox_stats_errors_total':0,
                         'open_ads_ssp_dsp_calls_total': 0, 'open_ads_ssp_dsp_errors_total': 0,
                         'open_ads_ssp_dsp_timeouts_total': 0,'open_ads_ssp_notices_failed_total':0,
                         **{'open_ads_dsp_db_'+key:0 for key in capacity.POOL_KEYS}} for role in capacity.APPLICATIONS}
        resources = {role: {'cpu_percent': 1, 'memory_usage_bytes': 100, 'memory_percent': 1, 'pids': 1,
                           'network_rx_bytes': 0, 'network_tx_bytes': 0, 'disk_read_bytes': 0, 'disk_write_bytes': 0}
                     for role in capacity.ROLES}
        containers = {role: {'id': role, 'running': True, 'oom_killed': False, 'restarts': 0} for role in capacity.ROLES}
        after = copy.deepcopy(metrics)
        for role in ('dspa', 'dspb'):
            after[role]['open_ads_dsp_decision_duration_seconds_count'] = target
        after['ssp']['open_ads_ssp_dsp_calls_total'] = 2 * target
        minutes = [{'minute': i, 'sdk': {'count': min(60, duration-i*60)*qps, 'p99_ms': 3},
                    'operation': {'p99_ms': 4}, 'outcomes': {'accepted': min(60, duration-i*60)*qps},
                    'stage_outcomes':{'impression':{'accepted':min(60,duration-i*60)*qps}},'stage_transport_errors':{}}
                   for i in range((duration+59)//60)]
        return {'passed': True, 'revision': 'a'*40, 'notice_routing':'per-instance', 'duration_seconds': duration, 'warmup_seconds': 120 if duration in (600, 1800) else 5,
                'amount_micros': 4200, 'baseline': state,
                'final': state | {'notice_delivered':2*target,'payable_count': target, 'spend_count': target, 'payable_micros': target*4200, 'spend_micros': target*4200},
                'samples': [{'elapsed_seconds': t, 'database': copy.deepcopy(state), 'metrics': metrics,
                             'database_disk': {'total_bytes':64*1024**3,'available_bytes':10*1024**3},
                             'containers': copy.deepcopy(resources), 'loader': {'rss_bytes': 100, 'cpu_percent': 1}} for t in range(0, duration, 10)],
                'sample_errors': [], 'metrics_before': metrics, 'metrics_after': after,
                'containers_before': copy.deepcopy(containers), 'containers_after': copy.deepcopy(containers), 'drain_seconds': 1,
                'host': {'loader_system': 'Linux', 'loader_architecture': 'arm64', 'docker_cpus': 4, 'docker_memory_bytes': 10**9},
                'load': {'target': target, 'window_seconds': duration, 'target_qps': qps, 'sent': target,
                         'written_in_window': target, 'not_sent': 0, 'written_after_window': 0,
                         'not_written': 0, 'missed_schedule': 0, 'concurrency_limited': 0,
                         'outcomes': {'accepted': target}, 'transport_errors': {}, 'p95_ms': 3, 'p99_ms': 4,
                         'http_status':{'200':target},
                         'billable': {'impression_written': target, 'impression_written_after_window': 0,
                                      'sdk': {'p95_ms': 2, 'p99_ms': 3}, 'minutes': minutes,
                                      'impression':{'count':target},'impression_http_status':{'202':target},
                                      'stage_outcomes':{'impression':{'accepted':target}},'stage_transport_errors':{}}}}

    def local_report(self, count=0, *, spread=True, timeout=False, qps=300):
        report=self.report(1800, qps)
        report['capacity_scope']='local' if qps == 100 else 'release'
        report['acceptance_profile']='local-dev'
        load=report['load'];target=load['target'];accepted=target-count
        key='transport_error' if timeout else 'no_fill'
        load['outcomes']={'accepted':accepted,**({key:count} if count else {})}
        if timeout and count:load['transport_errors']={'timeout':count}
        billable=load['billable']
        billable.update(impression_written=accepted,impression={'count':accepted},impression_http_status={'202':accepted},
                        stage_outcomes={'impression':{'accepted':accepted},**({'sdk':{key:count}} if count else {})},
                        stage_transport_errors={'sdk':{'timeout':count}} if timeout and count else {})
        for i,m in enumerate(billable['minutes']):
            failures=count//30+int(i<count%30) if spread else (count if i==0 else 0)
            successes=m['sdk']['count']-failures
            m['outcomes']={'accepted':successes,**({key:failures} if failures else {})}
            m['stage_outcomes']={'impression':{'accepted':successes},**({'sdk':{key:failures}} if failures else {})}
            m['stage_transport_errors']={'sdk':{'timeout':failures}} if timeout and failures else {}
        report['final'].update(payable_count=accepted,spend_count=accepted,payable_micros=accepted*4200,spend_micros=accepted*4200)
        return report

    def test_notice_steady_and_drain(self):
        for key, value in [('notice_pending',3001),('notice_oldest',5.01),('notice_failed',1)]:
            report = self.report()
            report['samples'][1]['database'][key] = value
            self.assertFalse(capacity.checks(report,4200)['steady_notices'])
        for key in ('notice_pending','notice_failed'):
            report = self.report()
            report['final'][key] += 1
            self.assertFalse(capacity.checks(report,4200)['notices_drained'])
        report = self.report()
        report['final']['notice_delivered'] -= 1
        checks = capacity.checks(report,4200)
        self.assertTrue(checks['notices_drained'])
        self.assertFalse(checks['durable_notice_count'])
        for age in (-1,31,None):
            report = self.report()
            metrics = report['samples'][0]['metrics']['ssp']
            metrics['open_ads_ssp_notice_outbox_stats_age_seconds'] = age
            self.assertFalse(capacity.checks(report,4200)['notice_stats_fresh'])

    def test_local_100_qps_failure_budget_and_minute_boundaries(self):
        for count, spread, expected in [(180,True,True), (181,True,False), (60,False,True), (61,False,False)]:
            for timeout in (False, True):
                with self.subTest(count=count, spread=spread, timeout=timeout):
                    report = self.local_report(count, spread=spread, timeout=timeout, qps=100)
                    self.assertEqual(all(capacity.checks(report,4200).values()), expected)
                    if expected:
                        self.assertEqual(capacity.public_summary(report)['both_ledger_deltas'], 180000-count)

    def test_release_local_dev_failure_budget_and_minute_boundaries(self):
        for count,spread,expected in [(0,True,True),(540,True,True),(541,True,False),(180,False,True),(181,False,False)]:
            for timeout in (False,True):
                with self.subTest(count=count,spread=spread,timeout=timeout):
                    report=self.local_report(count,spread=spread,timeout=timeout)
                    self.assertEqual(all(capacity.checks(report,4200).values()),expected)
                    if expected:
                        summary=capacity.public_summary(report)
                        self.assertEqual(summary['both_ledger_deltas'],540000-count)
                        self.assertEqual(summary['auction_failures'],count)
                    if count:
                        self.assertFalse(all(capacity.checks(report|{'acceptance_profile':'strict'},4200).values()))

    def test_local_profile_does_not_relax_exposure_money_or_hard_failures(self):
        for failure in ('exposure_timeout','unknown_transport','unknown_no_fill','extra_money','missing_money','http500','notice','unknown_decision','write','latency','classification_missing'):
            report=self.local_report(1,timeout=True);load=report['load']
            if failure=='exposure_timeout':load['billable']['stage_transport_errors']={'impression':{'timeout':1}}
            if failure=='unknown_transport':load['transport_errors']={'connection_reset':1}
            if failure=='unknown_no_fill':load['outcomes']={'accepted':539999,'unclassified_no_fill':1}
            if failure=='extra_money':report['final']['payable_micros']+=4200
            if failure=='missing_money':report['final']['spend_count']-=1
            if failure=='http500':load['http_status']['500']=1
            if failure=='notice':report['metrics_after']['ssp']['open_ads_ssp_notices_failed_total']=1
            if failure=='unknown_decision':report['metrics_after']['dspa']['open_ads_dsp_decision_errors_total']=1
            if failure=='write':load['written_in_window']-=1
            if failure=='latency':load['p99_ms']=101
            if failure=='classification_missing':del load['billable']['stage_outcomes']
            with self.subTest(failure=failure):self.assertFalse(all(capacity.checks(report,4200).values()))

    def test_component_timeout_budget_is_explicit_and_unknown_errors_stop(self):
        report=self.report();before,after=report['metrics_before'],report['metrics_after']
        for count,expected in [(6,False),(7,True)]:
            after['dspa']['open_ads_dsp_decision_errors_total']=count
            after['dspa']['open_ads_dsp_decision_timeouts_total']=count
            self.assertEqual(bool(capacity.component_errors(before,after,'local-dev',6000)),expected)
            self.assertTrue(capacity.component_errors(before,after))
        after['dspa']['open_ads_dsp_decision_errors_total']=2
        after['dspa']['open_ads_dsp_decision_timeouts_total']=1
        self.assertTrue(capacity.component_errors(before,after,'local-dev',6000))
        with self.assertRaises(RuntimeError):capacity.checks(self.report()|{'acceptance_profile':'unknown'},4200)

    def test_local_bidder_shortfall_needs_timeout_evidence_and_keeps_real_counts(self):
        report=self.local_report()
        report['metrics_after']['dspa']['open_ads_dsp_decision_duration_seconds_count']-=1
        self.assertFalse(capacity.checks(report,4200)['both_bidders'])
        report['metrics_after']['ssp']['open_ads_ssp_dsp_timeouts_total']=1
        self.assertTrue(all(capacity.checks(report,4200).values()))
        self.assertEqual(capacity.public_summary(report)['both_bidder_decisions']['dspa'],539999)
        report['metrics_after']['dspa']['open_ads_dsp_decision_duration_seconds_count']=539459
        report['metrics_after']['ssp']['open_ads_ssp_dsp_timeouts_total']=541
        self.assertFalse(capacity.checks(report,4200)['both_bidders'])

    def test_continuous_window_preserves_errors_and_finishes_before_rejection(self):
        for duration in (600, 1800):
            with self.subTest(duration=duration):
                self.run_continuous_failure(duration)

    def run_continuous_failure(self, duration):
        base=self.report(duration);warmup=self.report(120)['load'];calls={role:0 for role in capacity.APPLICATIONS}
        state=copy.deepcopy(base['baseline']);state['budget_accounts']=[{'limit':10**10,'spent':0,'leased':0}]
        def metrics(role):
            calls[role]+=1;value=copy.deepcopy(base['metrics_before'][role])
            if calls[role] >= 4:
                value = copy.deepcopy(base['metrics_after'][role])
                if role == 'ssp':
                    value['open_ads_ssp_notices_failed_total'] = 1 if calls[role] < 50 else 2
                if role == 'dspa':
                    value['open_ads_http_errors_total'] = 1
            return value
        def sql(query,**options):return 'captured InnoDB state' if query.startswith('SHOW ENGINE') else json.dumps(state)
        def output(arguments,**options):
            if arguments[1]=='info':return '6' if arguments[-1]=='{{.NCPU}}' else '4106805248'
            if arguments[1]=='inspect':return json.dumps([{'Id':role,'State':{'StartedAt':'same','Running':True,'OOMKilled':False},'RestartCount':0} for role in capacity.ROLES])
            if arguments[1]=='exec':return 'Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/vda 20000000 1000000 18000000 5% /var/lib/mysql\n'
            raise AssertionError('unexpected subprocess')
        clock = [0]
        class Process:
            pid = 9876543
            def __init__(self, arguments, **options):
                self.warmup = '120s' in arguments
                self.completed = False
                options['stdout'].write(json.dumps(warmup if self.warmup else base['load']).encode())

            def poll(self):
                return 0 if self.completed else None

            def wait(self, timeout):
                if not self.warmup and not self.completed:
                    clock[0] += timeout
                    if clock[0] < duration:
                        raise capacity.subprocess.TimeoutExpired('loader', timeout)
                    state.update(base['final'])
                self.completed = True
                return 0

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with (mock.patch.object(capacity.subprocess, 'check_output', side_effect=output),
                  mock.patch.object(capacity.subprocess, 'run', return_value=mock.Mock(returncode=0, stdout='1 100')),
                  mock.patch.object(capacity, 'observe_container_stats', return_value=base['samples'][0]['containers']),
                  mock.patch.object(capacity.time, 'monotonic', side_effect=lambda: clock[0]),
                  mock.patch.object(capacity.subprocess, 'Popen', Process),
                  mock.patch.object(capacity.os, 'killpg') as terminate):
                with self.assertRaisesRegex(RuntimeError, 'final checks failed'):
                    capacity.measure(root, 'a'*40, {'amount_micros':4200, 'placement':'a'*32,
                        'line_item':'b'*32, 'origin':'https://synthetic.test'}, root/'unused', {},
                        dict(zip(capacity.ROLES, capacity.ROLES)), metrics, sql, duration, 'per-instance',
                        diagnostic=lambda: {'safe':'cache'})
            report = json.loads((root/'capacity-report.json').read_text())
            self.assertTrue(report['window_completed'])
            self.assertFalse(report['passed'])
            self.assertTrue(report['checks']['spend_reconciled'])
            self.assertIn('all_notices_delivered', report['failed_checks'])
            self.assertEqual(len(report['samples']), duration // 10)
            self.assertEqual(report['warmup_seconds'], 120)
            self.assertEqual(report['load']['written_in_window'], duration * 300)
            self.assertEqual(report['sample_errors'], [])
            key = 'open_ads_ssp_notices_failed_total'
            self.assertEqual(report['error_metrics']['ssp'][key], 1)
            self.assertEqual(report['component_error_totals']['ssp'][key], 2)
            self.assertEqual(sum(s['component_error_deltas'].get('ssp', {}).get(key, 0)
                                 for s in report['samples']), 2)
            self.assertEqual(report['error_diagnostic'],{'safe':'cache'})
            self.assertTrue(report['database_diagnostic_captured'])
            self.assertEqual((root/'database-diagnostic.txt').read_text(),'captured InnoDB state')
            terminate.assert_not_called()

    def test_warmup_and_transient_errors_remain_visible_at_end(self):
        for profile in ('strict', 'local-dev'):
            report = self.report(1800)
            report.update(acceptance_profile=profile, observation_mode='continuous',
                          warmup_checks={'components':False}, triggered_component_errors={'ssp':{'errors':1}})
            checks = capacity.checks(report, 4200)
            self.assertFalse(checks['warmup_healthy'])
            self.assertFalse(checks['observed_components_healthy'])
            report['warmup_checks']['components'] = True
            del report['triggered_component_errors']
            self.assertTrue(all(capacity.checks(report, 4200).values()))

    def test_local_windows_and_release_are_not_interchangeable(self):
        for seconds in (20, 600, 1800):
            local = self.report(seconds, 100)
            local.update(acceptance_profile='local-dev', capacity_scope='local')
            summary = capacity.public_summary(local)
            self.assertEqual((summary['capacity_scope'], summary['qps']), ('local', 100))
            self.assertEqual(summary['primary_writes'], 100 * seconds)
            with self.assertRaises(RuntimeError):
                capacity.public_summary(local | {'capacity_scope':'release'})
            with self.assertRaises(RuntimeError):
                capacity.public_summary(local | {'acceptance_profile':'strict'})
            with self.assertRaises(RuntimeError):
                capacity.public_summary(self.report(seconds) | {'acceptance_profile':'local-dev', 'capacity_scope':'local'})

    def test_local_timeout_budget_scales_but_cancellation_is_not_allowed(self):
        local = self.report(1800, 100)
        local.update(acceptance_profile='local-dev', capacity_scope='local')
        dsp = local['metrics_after']['dspb']
        for errors, timeouts, allowed in [(180,180,True), (181,181,False), (13,10,False)]:
            dsp['open_ads_dsp_decision_errors_total'] = errors
            dsp['open_ads_dsp_decision_timeouts_total'] = timeouts
            self.assertEqual(all(capacity.checks(local,4200).values()), allowed)

    def test_short_and_formal_counts_are_distinct_and_summary_is_safe(self):
        for duration, target in ((20, 6000), (600, 180000), (1800, 540000)):
            with self.subTest(duration=duration):
                report = self.report(duration)
                report['credential'] = 'private-token'
                report['diagnostic_before'] = {'valkey_info':'private-server-metadata'}
                report['error_diagnostic'] = {'valkey_info':'private-error-metadata'}
                report['samples'][0]['raw_subject'] = 'private-subject'
                report['metrics_before']['ssp']['private_label'] = 'private-token'
                self.assertTrue(all(capacity.checks(report, 4200).values()))
                summary = capacity.public_summary(report)
                self.assertEqual(summary['primary_writes'], target)
                self.assertEqual(len(summary['minutes']), (duration+59)//60)
                self.assertNotIn('private-', json.dumps(summary))

    def test_failures_cannot_pass_sustained_acceptance(self):
        for failure in ('write', 'one_bidder', 'fanout', 'money', 'sample', 'gap', 'backlog', 'age', 'memory', 'restart', 'minute','notice'):
            report = self.report(1800)
            if failure == 'write': report['load']['written_in_window'] -= 1
            if failure == 'one_bidder': report['metrics_after']['dspb']['open_ads_dsp_decision_duration_seconds_count'] -= 1
            if failure == 'fanout': report['metrics_after']['ssp']['open_ads_ssp_dsp_calls_total'] -= 1
            if failure == 'money': report['final']['spend_micros'] -= 1
            if failure == 'sample': report['sample_errors'].append({'error_type': 'TimeoutError'})
            if failure == 'gap': report['samples'] = report['samples'][10:]
            if failure == 'backlog': report['samples'][0]['database']['pending'] = 601
            if failure == 'age': report['samples'][0]['database']['oldest_pending_seconds'] = 6
            if failure == 'memory': report['samples'][0]['containers']['dspa']['memory_percent'] = 95
            if failure == 'restart': report['containers_after']['dspa']['restarts'] = 1
            if failure == 'minute': report['load']['billable']['minutes'][5]['outcomes'] = {'duplicate': 18000}
            if failure == 'notice': report['metrics_after']['ssp']['open_ads_ssp_notices_failed_total'] = 1
            with self.subTest(failure=failure):
                self.assertFalse(all(capacity.checks(report, 4200).values()))
                with self.assertRaises(RuntimeError): capacity.public_summary(report)

    def test_resource_units_and_missing_containers_are_checked(self):
        self.assertEqual(capacity.size('1.5MiB'), 1.5*1024**2)
        self.assertEqual(capacity.size('2kB'), 2000)
        self.assertEqual(capacity.size('1e+03MB'), 10**9)
        self.assertEqual(capacity.size('1.024E3KiB'), 1024**2)
        for invalid in ('NaNMB','InfB','-1MB','1e309GB','1.2.3MB','1e+MB','1XB'):
            with self.subTest(invalid=invalid), self.assertRaises(RuntimeError):capacity.size(invalid)
        row = {'ID': 'abc', 'NetIO': '1e+03MB / 2kB', 'BlockIO': '3MB / 4MB', 'CPUPerc': '1.2%',
               'MemUsage': '5MiB / 1GiB', 'MemPerc': '0.5%', 'PIDs': '2'}
        parsed = capacity.container_stats(json.dumps(row), {'ssp': 'abcdef'})
        self.assertEqual(parsed['ssp']['memory_usage_bytes'], 5*1024**2)
        self.assertEqual(parsed['ssp']['network_rx_bytes'],10**9)
        for raw in ('', json.dumps(row)+'\n'+json.dumps(row)):
            with self.subTest(raw=raw), self.assertRaises(RuntimeError):
                capacity.container_stats(raw, {'ssp': 'abcdef'})

    def test_unparseable_docker_stats_retains_exact_private_output(self):
        raw = '{"ID":"owned","NetIO":"unexpected"}\n'
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory)
            with mock.patch.object(capacity.subprocess,'check_output',return_value=raw):
                with self.assertRaises(RuntimeError):capacity.observe_container_stats(root,{'ssp':'owned'})
            self.assertEqual((root/'container-stats-failed.jsonl').read_text(),raw)

    def test_notice_errors_trigger_diagnostics_without_request_data(self):
        report=self.report()
        self.assertEqual(capacity.component_errors(report['metrics_before'],report['metrics_after']),{})
        report['metrics_after']['ssp']['open_ads_ssp_notices_failed_total']=1
        changed=capacity.component_errors(report['metrics_before'],report['metrics_after'])
        self.assertEqual(changed,{'ssp':{'open_ads_ssp_notices_failed_total':1}})


class ViewabilityChecks(unittest.TestCase):
    def test_reconciles_first_replay_and_server_deltas(self):
        load = dict(outcomes={'accepted': 100}, viewability=dict(visible=60, below=40,
                    first={'accepted': 100}, replay={'unmatched': 100}))
        totals = dict(viewable=60, below_threshold=40, unmatched=100, missing=0, overflow=0)
        before = {f'open_ads_ssp_viewability_total{{outcome="{k}"}}': 123 for k in totals}
        after = {f'open_ads_ssp_viewability_total{{outcome="{k}"}}': 123 + v for k,v in totals.items()}
        after['open_ads_ssp_viewability_pending'] = 0
        check = capacity.view_checks
        self.assertTrue(all(check(load,before,after).values()))
        for key in after:
            self.assertFalse(check(load,before,after | {key: after[key]+1})['view_reconciled'])
        self.assertFalse(check(load,{},after)['view_reconciled'])
        for key in ('first','replay','visible','below'):
            modified = copy.deepcopy(load)
            del modified['viewability'][key]
            self.assertFalse(all(check(modified,before,after).values()))


if __name__ == '__main__':
    unittest.main()
