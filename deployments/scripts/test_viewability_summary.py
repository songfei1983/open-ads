import unittest

from viewability_summary import contention, decision_errors, loss_settlements, outbox_observation, settlement_stages


def metrics(waits, seconds, active):
    return dict(open_ads_dsp_db_waits_total=waits,
                open_ads_dsp_db_wait_seconds_total=seconds,
                open_ads_dsp_db_max_open_connections=16,
                open_ads_dsp_db_in_use_connections=active)


class ContentionTest(unittest.TestCase):
    def setUp(self):
        self.report = dict(
            baseline=dict(db_status=dict(INNODB_ROW_LOCK_WAITS='11', INNODB_ROW_LOCK_TIME='121')),
            final=dict(db_status=dict(INNODB_ROW_LOCK_WAITS='15', INNODB_ROW_LOCK_TIME='125')),
            metrics_before=dict(dspa=metrics(10, 1, 0), dspb=metrics(20, 2, 0)),
            metrics_after=dict(dspa=metrics(15, 1.5, 0), dspb=metrics(20, 2, 0)),
            samples=[dict(metrics=dict(dspa=metrics(11, 1, 7), dspb=metrics(20, 2, 1))),
                     dict(metrics=dict(dspa=metrics(12, 1, 3), dspb=metrics(20, 2, 2)))])

    def test_separate_deltas_and_sampled_peaks(self):
        result = contention(self.report)
        self.assertEqual(result['innodb_row_lock_waits'], 4)
        self.assertEqual(result['innodb_row_lock_ms'], 4)
        self.assertEqual(result['dsp_pools']['dspa'],
                         dict(limit=16, waits=5, wait_seconds=0.5, sampled_peak_in_use=7))
        self.assertEqual(result['dsp_pools']['dspb'],
                         dict(limit=16, waits=0, wait_seconds=0, sampled_peak_in_use=2))

    def test_reset_is_not_negative_wait_time(self):
        self.report['metrics_after']['dspb'] = metrics(0, 0, 0)
        with self.assertRaisesRegex(ValueError, 'counter reset'):
            contention(self.report)

    def test_loss_receipts_exclude_warmup_and_missing_metrics(self):
        self.assertEqual(loss_settlements(self.report), {})
        key = 'open_ads_dsp_budget_failures_total{operation="loss_settlement"}'
        self.report['metrics_before']['dspa'][key] = 4
        self.report['metrics_after']['dspa'][key] = 5
        self.assertEqual(loss_settlements(self.report), {'dspa': {'failures': 1}})
        self.report['metrics_after']['dspa'][key] = 1
        with self.assertRaisesRegex(ValueError, 'counter reset'):
            loss_settlements(self.report)

    def test_stage_deltas(self):
        self.assertEqual(settlement_stages(self.report), {})
        for suffix in ('duration_seconds_count', 'duration_seconds_sum', 'slow_total'):
            key = f'open_ads_dsp_settlement_{suffix}{{outcome="loss",stage="queue"}}'
            self.report['metrics_before']['dspa'][key] = 4
            self.report['metrics_after']['dspa'][key] = 10
        self.assertEqual(settlement_stages(self.report)['dspa']['loss']['queue'],
                         dict(calls=6, seconds=6, slow_25ms=6))
        self.report['metrics_after']['dspa'][key] = 1
        with self.assertRaisesRegex(ValueError, 'counter reset'):
            settlement_stages(self.report)

    def test_decision_categories_exclude_warmup(self):
        self.assertEqual(decision_errors(self.report), {})
        counts = dict(errors=6, timeouts=3, canceled=2, other_errors=1)
        for label, value in counts.items():
            key = f'open_ads_dsp_decision_{label}_total'
            self.report['metrics_before']['dspa'][key] = 7
            self.report['metrics_after']['dspa'][key] = 7 + value
        self.assertEqual(decision_errors(self.report), {'dspa': counts})

    def test_outbox_excludes_warmup_and_reports_snapshot_cost(self):
        start, end = {}, {}
        report = dict(metrics_before={'ssp': start}, metrics_after={'ssp': end}, samples=[
            {'observation_intervals': {'database': {'seconds': v}}} for v in (0.02, 0.3, 0.04)])
        self.assertIsNone(outbox_observation(report))
        for stage in ('claim', 'callback', 'ack'):
            for suffix in ('calls_total', 'failures_total', 'duration_seconds_sum'):
                key = f'open_ads_ssp_outbox_{suffix}{{stage="{stage}"}}'
                start[key], end[key] = 5, 9
        result = outbox_observation(report)
        self.assertEqual(result['database_sample_ms'], dict(median=40, maximum=300))
        self.assertEqual(result['callback'], dict(calls=4, failures=4, seconds=4))
        end['open_ads_ssp_outbox_calls_total{stage="ack"}'] = 0
        with self.assertRaisesRegex(ValueError, 'counter reset'):
            outbox_observation(report)
