import unittest

from shadow_comparison import bidder


class ShadowCoverage(unittest.TestCase):
    def setUp(self):
        self.key = 'open_ads_dsp_shadow_info{state="active",sha256="abc"}'
        values = dict(decision_duration_seconds_count=6000, decision_no_bids_total=1,
                      shadow_scored_total=5999, shadow_invalid_tag_total=0,
                      shadow_cold_total=42, shadow_duration_seconds_total=0.006,
                      shadow_pctr_total=120, shadow_pcvr_total=70)
        self.before = {'open_ads_dsp_'+name: 100 for name in values}
        self.after = {'open_ads_dsp_'+name: 100+value for name,value in values.items()}
        for point in (self.before,self.after):
            point['open_ads_dsp_budget_timeouts_total{operation="reserve"}'] = 0
        self.before[self.key] = self.after[self.key] = 1
        self.report = dict(duration_seconds=20, load=dict(target_qps=300), metrics_before=dict(dspa=self.before),
                           metrics_after=dict(dspa=self.after))

    def test_warmup_and_no_bid_excluded(self):
        result = bidder(self.report,'dspa','abc')
        self.assertEqual(result['scored'],5999)
        self.assertEqual(result['cold'],42)
        self.assertAlmostEqual(result['mean_us'],6000/5999)

    def test_local_coverage_requires_one_decision_per_local_request(self):
        self.report['load']['target_qps'] = 100
        with self.assertRaises(ValueError):
            bidder(self.report,'dspa','abc')
        self.after['open_ads_dsp_decision_duration_seconds_count'] -= 4000
        self.after['open_ads_dsp_shadow_scored_total'] -= 4000
        self.assertEqual(bidder(self.report,'dspa','abc')['scored'],1999)

    def test_wrong_digest_or_mode(self):
        for digest in ('other',''):
            with self.assertRaises(ValueError):
                bidder(self.report,'dspa',digest)

    def test_missing_score_bad_tag_or_reset(self):
        for name, value in [('scored',6098),('invalid_tag',101),('cold',99),('pctr',float('nan'))]:
            key = 'open_ads_dsp_shadow_'+name+'_total'
            old = self.after[key]
            self.after[key] = value
            with self.assertRaises(ValueError):
                bidder(self.report,'dspa','abc')
            self.after[key] = old
