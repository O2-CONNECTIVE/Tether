package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/O2-CONNECTIVE/rescue-host/backend/internal/hostpairoauth"
)

func TestGUIPairConfigurationAcceptsCanonicalJSON(t *testing.T) {
	// Keep the populated bytes in sync with test_pair_config_json_has_fixed_keys_order_and_newline.
	const configured = `{"gateway":"https://gateway.example","issuer":"https://issuer.example","clientID":"public-client"}` + "\n"
	cases := []struct {
		name string
		raw  []byte
		want guiPairConfiguration
	}{
		{"checked-in empty config", embeddedGUIPairConfig, guiPairConfiguration{}},
		{"builder config", []byte(configured), guiPairConfiguration{
			gateway: "https://gateway.example", issuer: "https://issuer.example", clientID: "public-client",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseGUIPairConfiguration(tc.raw)
			if err != nil || got != tc.want {
				t.Fatalf("configuration = %+v, err = %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestGUIPairConfigurationRejectsInvalidJSON(t *testing.T) {
	// Keep three distinct keys in the unknown-key and wrong-case inputs so the count check cannot reject them.
	cases := []struct{ name, raw string }{
		{"truncated", `{`},
		{"unknown key", `{"gateway":"https://gateway.example","issuer":"https://issuer.example","extra":"public-client"}`},
		{"duplicate key", `{"gateway":"https://gateway.example","gateway":"https://gateway.example","issuer":"https://issuer.example","clientID":"public-client"}`},
		{"wrong case", `{"gateway":"https://gateway.example","issuer":"https://issuer.example","clientId":"public-client"}`},
		{"number", `{"gateway":"https://gateway.example","issuer":"https://issuer.example","clientID":1}`},
		{"null", `{"gateway":"https://gateway.example","issuer":"https://issuer.example","clientID":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := parseGUIPairConfiguration([]byte(tc.raw)); err == nil {
				t.Fatalf("accepted invalid configuration: %+v", got)
			}
		})
	}
}

// Why: scripts/build_mac_host_pair.py accepts only a narrow allowlist of values. Every value it
// accepts must also pass here, or a signed release would embed a helper that always reports unavailable.
func TestEverythingTheBuilderAcceptsIsAcceptedByTheHelper(t *testing.T) {
	raw, err := os.ReadFile("../../internal/hostpairoauth/testdata/pair_config_values.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Accepted struct{ Gateway, Issuer, ClientID []string }
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Accepted.Gateway) == 0 || len(table.Accepted.Issuer) == 0 || len(table.Accepted.ClientID) == 0 {
		t.Fatal("accepted table is empty")
	}
	for _, gateway := range table.Accepted.Gateway {
		if !validGatewayForm(gateway) {
			t.Errorf("gateway %q rejected", gateway)
		}
	}
	for _, issuer := range table.Accepted.Issuer {
		if !hostpairoauth.ValidClient(issuer, "client") {
			t.Errorf("issuer %q rejected", issuer)
		}
	}
	for _, clientID := range table.Accepted.ClientID {
		if !hostpairoauth.ValidClient("https://issuer.example", clientID) {
			t.Errorf("clientID %q rejected", clientID)
		}
	}
}
