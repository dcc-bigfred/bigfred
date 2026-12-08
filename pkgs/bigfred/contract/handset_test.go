package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidHandsetUUID(t *testing.T) {
	for s, want := range map[string]bool{
		"3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f":          true,
		"3F2B8C1E-5D4A-4F6B-9C7D-0A1B2C3D4E5F":          false, // one handset, one key
		"3f2b8c1e5d4a4f6b9c7d0a1b2c3d4e5f":              false,
		"urn:uuid:3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f": false,
		"00000000-0000-0000-0000-000000000000":          false,
		"4242":                                          false,
		"":                                              false,
	} {
		if got := ValidHandsetUUID(s); got != want {
			t.Errorf("ValidHandsetUUID(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestHandsetReportDropsThePassword(t *testing.T) {
	var r HandsetReport
	in := `{"hostname":"h","password":"secret1","network":{"ssid":"hall","password":"secret2","psk":"secret3","dhcp":true}}`
	if err := json.Unmarshal([]byte(in), &r); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "secret") {
		t.Fatalf("password kept: %s", out)
	}
	if r.Network.SSID != "hall" || !r.Network.DHCP {
		t.Fatalf("network = %+v", r.Network)
	}
}

func TestHandsetReportValidate(t *testing.T) {
	ok := HandsetReport{
		Name:    "Yard",
		Battery: &HandsetBattery{Percent: 100, Charge: "fast"},
		Network: &HandsetNetwork{Prefix: 24, Roaming: &HandsetRoaming{R: "on", K: "off", V: "unsupported"}},
	}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]HandsetReport{
		"long text": {Name: strings.Repeat("x", 65)},
		"long ssid": {Network: &HandsetNetwork{SSID: strings.Repeat("x", 65)}},
		"percent":   {Battery: &HandsetBattery{Percent: 101}},
		"charge":    {Battery: &HandsetBattery{Charge: "warp"}},
		"prefix":    {Network: &HandsetNetwork{Prefix: 33}},
		"roaming":   {Network: &HandsetNetwork{Roaming: &HandsetRoaming{R: "yes", K: "off", V: "off"}}},
	} {
		if bad.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
