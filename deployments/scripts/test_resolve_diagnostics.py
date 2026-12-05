import copy
import importlib.util
from pathlib import Path
import tempfile
import unittest

def load(name):
    spec=importlib.util.spec_from_file_location(name,Path(__file__).with_name(name+'.py'))
    module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module);return module

diagnostic=load('diagnose-resolve');component=load('component-sandbox');gate=load('release-gate')
pool=load('diagnose-resolve-pool')
host_cpu=load('capture-host-cpu')


class ResolveDiagnosticTests(unittest.TestCase):
    def test_host_cpu_keeps_only_identity_and_counters_without_arguments(self):
        fields=['0']*25;fields[0]='S';fields[1]='7';fields[11]='13';fields[12]='17';fields[19]='99'
        value=host_cpu.process_counters(123,'123 (fixture with spaces) '+' '.join(fields))
        self.assertEqual(value,{'pid':123,'name':'fixture with spaces','parent_pid':7,'start_ticks':99,'user_ticks':13,'system_ticks':17})

    def test_paced_benchmark_requires_exact_window_and_finite_ordered_latency(self):
        good='BenchmarkResolve300QPSCapacity/pool_4-4 6000 3333333 ns/op 6000 dispatched 15.2 p95-ms 20.1 p99-ms\nPASS\n'
        self.assertEqual(pool.parse_sample(good)['dispatched_in_window'],6000)
        for bad in (good.replace('6000 dispatched','5999 dispatched'),good.replace('6000 333','1 333'),
                    good.replace('15.2','NaN'),good.replace('20.1','inf'),good.replace('15.2','21'),good+good):
            with self.subTest(output=bad),self.assertRaises(ValueError):pool.parse_sample(bad)

    def test_only_latency_failures_may_continue_diagnostic_windows(self):
        child={'scenario':'resolve-hit','revision':'a'*40,'status':'failed','target_qps':300,'duration_seconds':20,
               'component_p95_limit_ms':200,'component_p99_limit_ms':500,
               'checks':{'written_target':True,'expected_outcomes':True,'component_p95':False,'component_p99':True},
               'load':{'written_in_window':6000,'p95_ms':330,'p99_ms':340}}
        clean=component.summarize(child,'a'*40,'dmp-relaxed',True)
        self.assertFalse(clean['passed']);self.assertTrue(clean['semantic_checks_passed'])
        with self.assertRaises(RuntimeError):component.summarize(child,'a'*40,'dmp-relaxed')
        for changes in ({'expected_outcomes':False},{'written_target':False},{'component_p95':None},{'component_p95':True}):
            value=copy.deepcopy(child);value['checks'].update(changes)
            with self.subTest(changes=changes),self.assertRaises(RuntimeError):component.summarize(value,'a'*40,'dmp-relaxed',True)
        report={'diagnostic':True,'diagnostic_completed':True,'passed':False,'revision':'a'*40,
                'component_latency_profile':'dmp-relaxed','scenarios':{name:clean.copy() for name in gate.SCENARIOS[:7]}}
        self.assertTrue(diagnostic.diagnostic_result(report,'a'*40)['diagnostic_completed'])
        for changes in ({'passed':True},{'diagnostic':False},{'diagnostic_completed':False},{'revision':'b'*40}):
            with self.subTest(changes=changes),self.assertRaises(RuntimeError):diagnostic.diagnostic_result(report|changes,'a'*40)
        report['scenarios']={name:clean.copy()for name in gate.SCENARIOS};report['passed']=True
        with self.assertRaises(RuntimeError):gate.component_summary(report,'a'*40,'dmp-relaxed')

    def test_process_parser_handles_spaces_and_keeps_only_cpu_and_identity_fields(self):
        with tempfile.TemporaryDirectory() as directory:
            root=Path(directory);process=root/'123';process.mkdir()
            fields=['0']*25;fields[0]='S';fields[11]='13';fields[12]='17';fields[19]='99'
            (process/'stat').write_text('123 (fixture with spaces) '+' '.join(fields))
            (process/'schedstat').write_text('100 200 3')
            data=diagnostic.process_sample(123,root)
            self.assertEqual(data['cpu_ticks'],30);self.assertEqual(data['start_ticks'],99)
            self.assertEqual(data['main_thread_runqueue_wait_ns'],200)
            self.assertNotIn('command',data)
