"""Explicit component-only latency profiles; shared auction limits are separate."""

PROFILES = ('standard', 'dmp-relaxed')
SCENARIOS = ('sdk', 'bid', 'bid-no-match', 'resolve', 'resolve-hit', 'resolve-miss',
             'resolve-revoked', 'outbox', 'impression', 'replay', 'settlement', 'fanout')
DMP_SCENARIOS = ('resolve', 'resolve-hit', 'resolve-miss', 'resolve-revoked')


def limits(scenario, profile='standard'):
    if profile not in PROFILES or scenario not in SCENARIOS:
        raise ValueError('unknown component latency profile or scenario')
    if profile == 'dmp-relaxed' and scenario in DMP_SCENARIOS:
        return {'p95_ms': 200, 'p99_ms': 500}
    return {'p95_ms': 100, 'p99_ms': 100}
