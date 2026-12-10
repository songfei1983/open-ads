"""The smoke must wait for its own configuration, not an earlier ready snapshot."""
import json
import os
from pathlib import Path
import subprocess
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

REPO = Path(__file__).resolve().parents[2]


class ReadinessRegression(unittest.TestCase):
    def test_old_ready_snapshot_cannot_start_supply_authentication(self):
        state = {'created': 0, 'published': 0, 'ready_reads': 0, 'supply_calls': 0}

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
                if self.path == '/readyz':
                    state['ready_reads'] += 1
                    version = 2 if state['ready_reads'] < 3 else state['published']
                    return self.reply(200, {'status': 'ready', 'config_version': f'{version:020d}'})
                if self.path == '/admin/v1/publishers':
                    return self.reply(200 if self.headers.get('Authorization') == 'Bearer admin-fixture' else 401, [])
                self.reply(404, {})

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                if self.path.endswith('/publish'):
                    state['published'] += 1
                    return self.reply(202, {'config_version': f"{state['published']:020d}"})
                if self.path.startswith('/admin/v1/'):
                    state['created'] += 1
                    return self.reply(201, {'id': f"{state['created']:032x}"})
                if self.path == '/openrtb2/auction':
                    state['supply_calls'] += 1
                    if self.headers.get('X-Supply-Key') != 'supply-fixture' or state['ready_reads'] < 3:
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
                self.assertGreaterEqual(state['ready_reads'], 3)
                self.assertEqual(state['published'], 6)
                # The two auth assertions are performed once, after configuration loads.
                self.assertEqual(state['supply_calls'], 2)
            finally:
                server.shutdown()
                worker.join(timeout=2)


if __name__ == '__main__':
    unittest.main()
