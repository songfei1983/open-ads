"""Application API JSON is data for the fixed filled-path assertion programs."""
import ast
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest


class FilledPathJSONTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        source = (Path(__file__).resolve().parents[2] / 'ssp/scripts/filled-path.sh').read_text()
        cls.programs = re.findall(r"python3 -c '\n(import json, sys\n.*?)\n'", source, re.S)[:3]
        if len(cls.programs) != 3:
            raise AssertionError('the three checked-in JSON consumers were not found')
        for program in cls.programs:
            tree = ast.parse(program)
            imports = [name.name for node in ast.walk(tree) if isinstance(node, ast.Import) for name in node.names]
            if imports != ['json', 'sys'] or any(
                isinstance(node, ast.Call) and isinstance(node.func, ast.Name)
                and node.func.id in {'eval', 'exec', 'compile', '__import__', 'open'}
                for node in ast.walk(tree)
            ):
                raise AssertionError('JSON consumer now includes a new execution boundary')

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.marker = Path(temporary.name) / 'data-was-executed'
        self.payload = f"__import__('pathlib').Path({str(self.marker)!r}).touch()"

    def run_consumer(self, index, data, arguments, success=True, output=None):
        result = subprocess.run([sys.executable, '-c', self.programs[index], *arguments],
                                input=json.dumps(data), text=True, capture_output=True, timeout=5)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        if output is not None:
            self.assertEqual(result.stdout.strip(), output)
        self.assertFalse(self.marker.exists(), 'API JSON was executed as code')

    def test_payable_count_and_amount_are_enforced(self):
        row = {'auction_id': 'auction', 'entry_type': 'billable', 'amount_micros': 4200, 'entry_id': self.payload}
        self.run_consumer(0, [row], ['auction', '4200'])
        for data, amount in [([], '4200'), ([row, row], '4200'), ([row], '4201')]:
            with self.subTest(data=data, amount=amount):
                self.run_consumer(0, data, ['auction', amount], success=False)

    def test_outbox_status_is_data_and_filtered_to_the_auction(self):
        for data, expected in [
            ([{'auction_id': 'auction', 'status': 'delivered'}], 'delivered'),
            ([], 'missing'),
            ([{'auction_id': 'other', 'status': 'delivered'}], 'missing'),
            ([{'auction_id': 'auction', 'status': self.payload}], self.payload),
        ]:
            with self.subTest(expected=expected):
                self.run_consumer(1, data, ['auction'], output=expected)

    def test_spend_count_and_amount_are_enforced(self):
        row = {'line_item_id': 'line-item', 'entry_type': 'billable', 'amount_micros': 4200, 'entry_id': self.payload}
        self.run_consumer(2, [row], ['line-item', '4200'])
        for data, amount in [([], '4200'), ([row, row], '4200'), ([row], '4201')]:
            with self.subTest(data=data, amount=amount):
                self.run_consumer(2, data, ['line-item', amount], success=False)


if __name__ == '__main__':
    unittest.main()
