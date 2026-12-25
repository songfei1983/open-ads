"""Smoke readiness follows outbox delivery and a subsequent successful refresh."""
import hashlib
import hmac
import json
import os
from pathlib import Path
import subprocess
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

REPO = Path(__file__).resolve().parents[2]


class ReadinessRegression(unittest.TestCase):
    def run_smoke(self, initial_version, final_version):
        state = {'created': 0, 'published': 0, 'outbox_reads': 0, 'metric_reads': 0,
                 'installed': False, 'supply_calls': 0}

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def reply(self, status, body):
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.end_headers()
                self.wfile.write(json.dumps(body, separators=(',', ':')).encode())

            def do_GET(self):
                if self.path == '/healthz':
                    return self.reply(200, {'status': 'ok'})
                if self.path.startswith('/admin/v1/config-outbox?status=pending'):
                    state['outbox_reads'] += 1
                    return self.reply(200, [{'event_id': 'pending-fixture'}] if state['outbox_reads'] < 3 else [])
                if self.path.startswith('/admin/v1/config-outbox?status=failed'):
                    return self.reply(200, [])
                if self.path == '/metrics':
                    # The first read after draining is a baseline; a later cycle installs the manifest.
                    state['metric_reads'] += 1
                    state['installed'] = state['outbox_reads'] >= 3 and state['metric_reads'] >= 3
                    self.send_response(200)
                    self.end_headers()
                    self.wfile.write(f"open_ads_ssp_config_syncs_total {11 if state['installed'] else 10}\n".encode())
                    return
                if self.path == '/readyz':
                    version = final_version if state['installed'] else initial_version
                    return self.reply(200, {'status': 'ready', 'config_version': f'{version:020d}'})
                if self.path == '/admin/v1/publishers':
                    return self.reply(200 if self.headers.get('Authorization') == 'Bearer admin-fixture' else 401, [])
                self.reply(404, {})

            def do_POST(self):
                raw_body = self.rfile.read(int(self.headers['Content-Length']))
                body = json.loads(raw_body)
                if self.path.endswith('/publish'):
                    state['published'] += 1
                    # Each distinct new aggregate advances from version 1 to 2, independently of batching.
                    return self.reply(202, {'config_version': f'{2:020d}'})
                if self.path.startswith('/admin/v1/'):
                    state['created'] += 1
                    return self.reply(201, {'id': f"{state['created']:032x}"})
                if self.path == '/openrtb2/auction':
                    state['supply_calls'] += 1
                    if self.headers.get('X-Supply-Key') != 'supply-fixture' or not state['installed']:
                        return self.reply(401, {})
                    timestamp = self.headers.get('X-OpenAds-Timestamp', '')
                    nonce = self.headers.get('X-OpenAds-Nonce', '')
                    signature = self.headers.get('X-OpenAds-Signature', '')
                    canonical = '\n'.join((
                        'v1', timestamp, nonce, 'POST', self.headers.get('Host', '').lower(),
                        self.path, hashlib.sha256(raw_body).hexdigest(),
                    ))
                    expected = 'v1=' + hmac.new(
                        b'supply-fixture', canonical.encode(), hashlib.sha256
                    ).hexdigest()
                    if not hmac.compare_digest(signature, expected):
                        return self.reply(401, {})
                    return self.reply(200, {'id': body['id'], 'nbr': 2})
                if self.path == '/sdk/v1/ad-requests':
                    return self.reply(403 if self.headers.get('Origin') == 'https://evil.test' else 200, {'status': 'no_fill'})
                self.reply(404, {})

        with ThreadingHTTPServer(('127.0.0.1', 0), Handler) as server:
            worker = threading.Thread(target=server.serve_forever, daemon=True)
            worker.start()
            try:
                result = subprocess.run(['bash', str(REPO/'ssp/scripts/integration.sh')],
                    env=os.environ | {'SSP_BASE_URL': f'http://127.0.0.1:{server.server_port}',
                                      'SSP_ADMIN_TOKEN': 'admin-fixture', 'SSP_SUPPLY_KEY': 'supply-fixture'},
                    capture_output=True, text=True, timeout=15)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertGreaterEqual(state['outbox_reads'], 3)
                self.assertGreaterEqual(state['metric_reads'], 3)
                self.assertEqual(state['published'], 6)
                self.assertEqual(state['supply_calls'], 2)
            finally:
                server.shutdown()
                worker.join(timeout=2)

    def test_single_batch_manifest_is_independent_of_resource_version(self):
        self.run_smoke(1, 1)

    def test_old_ready_snapshot_waits_for_draining_and_another_refresh(self):
        self.run_smoke(2, 3)


if __name__ == '__main__':
    unittest.main()
