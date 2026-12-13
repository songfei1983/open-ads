package pgstore

import (
	"strings"
	"testing"
)

func TestTemplates(t *testing.T) {
	for q, fragment := range map[string]string{
		"INSERT INTO dsp_endpoint_creative_whitelist (asset_sha256) VALUES (?) ON DUPLICATE KEY UPDATE asset_sha256 = VALUES(asset_sha256)": "asset_sha256 = EXCLUDED.asset_sha256",
		"SELECT '?', ?, ?": "SELECT '?', $1, $2",
		"INSERT INTO tenant (tenant_id,display_name) VALUES (?,?) ON DUPLICATE KEY UPDATE display_name = VALUES(display_name)":                    "ON CONFLICT (tenant_id) DO UPDATE SET display_name = EXCLUDED.display_name",
		"INSERT INTO ssp_billable_outbox (event_id) VALUES (?) ON DUPLICATE KEY UPDATE event_id = event_id":                                       "ON CONFLICT (tenant_id,source_event_key) DO NOTHING",
		"UPDATE budget_lease SET held_micros=held_micros-?, status=IF(runtime_managed AND held_micros > 0, 'active', 'settled') WHERE lease_id=?": "held_micros > $1 THEN 'active' ELSE 'settled' END WHERE lease_id=$2",
	} {
		got, err := translate(q)
		if err != nil || !strings.Contains(got, fragment) {
			t.Errorf("%s: %s %v", q, got, err)
		}
	}
	if _, err := translate("INSERT INTO unknown VALUES (?) ON DUPLICATE KEY UPDATE k=VALUES(k)"); err == nil {
		t.Fatal("unmapped target accepted")
	}
}
