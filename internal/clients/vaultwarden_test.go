package clients

import (
	"context"
	"reflect"
	"testing"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"

	tfprovider "github.com/STASiAN/crossplane-provider-vaultwarden/third_party/terraform-provider-vaultwarden"
)

func TestBuildConfiguration(t *testing.T) {
	for name, tc := range map[string]struct {
		creds map[string]any
		want  map[string]any
	}{
		"UserOnly": {
			creds: map[string]any{keyEndpoint: "https://vault.example.com", keyEmail: "a@example.com", keyMasterPassword: "pw"},
			want: map[string]any{
				keyEndpoint: "https://vault.example.com", keyEmail: "a@example.com", keyMasterPassword: "pw",
				keyAdminToken: "", keyClientID: "", keyClientSecret: "", keyMaxRetryWait: 60,
			},
		},
		"AdminOnlyInCluster": {
			creds: map[string]any{keyEndpoint: "http://vaultwarden.ns.svc", keyAdminToken: "t"},
			want: map[string]any{
				keyEndpoint: "http://vaultwarden.ns.svc", keyAdminToken: "t",
				keyEmail: "", keyMasterPassword: "", keyClientID: "", keyClientSecret: "", keyMaxRetryWait: 60,
			},
		},
		"Everything": {
			creds: map[string]any{
				keyEndpoint: "https://vault.example.com:8443/base", keyEmail: "a@example.com", keyMasterPassword: "pw",
				keyClientID: "user.1", keyClientSecret: "s", keyAdminToken: "t", keyMaxRetryWait: float64(0),
				"unknown": "dropped",
			},
			want: map[string]any{
				keyEndpoint: "https://vault.example.com:8443/base", keyEmail: "a@example.com", keyMasterPassword: "pw",
				keyClientID: "user.1", keyClientSecret: "s", keyAdminToken: "t", keyMaxRetryWait: float64(0),
			},
		},
		// A JSON null must not reach the Terraform provider as a null either.
		"NullsAndEndpointOnly": {
			creds: map[string]any{keyEndpoint: "https://vault.example.com", keyEmail: nil, keyAdminToken: nil, keyMaxRetryWait: nil},
			want: map[string]any{
				keyEndpoint: "https://vault.example.com", keyEmail: "", keyMasterPassword: "",
				keyAdminToken: "", keyClientID: "", keyClientSecret: "", keyMaxRetryWait: 60,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := buildConfiguration(tc.creds)
			if err != nil {
				t.Fatalf("got error %v, want none", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildConfigurationErrors(t *testing.T) {
	for name, creds := range map[string]map[string]any{
		"NoEndpoint":      {keyAdminToken: "t"},
		"NullEndpoint":    {keyEndpoint: nil},
		"EmptyEndpoint":   {keyEndpoint: ""},
		"NonStringSecret": {keyEndpoint: "https://vault.example.com", keyAdminToken: 42},
		"NonStringURL":    {keyEndpoint: 42},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := buildConfiguration(creds); err == nil {
				t.Error("got no error, want one")
			}
		})
	}
}

// The environment fallback of the Terraform provider applies to every null
// attribute, so each attribute of its schema has to be set explicitly. This
// fails when an upgrade of the vendored provider adds an attribute.
func TestBuildConfigurationSetsEverySchemaAttribute(t *testing.T) {
	var resp fwprovider.SchemaResponse
	tfprovider.New("test")().Schema(context.Background(), fwprovider.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("cannot get the provider schema: %v", resp.Diagnostics)
	}
	cfg, err := buildConfiguration(map[string]any{keyEndpoint: "https://vault.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Schema.Attributes) == 0 {
		t.Fatal("the provider schema has no attributes")
	}
	for name := range resp.Schema.Attributes {
		if v, ok := cfg[name]; !ok || v == nil {
			t.Errorf("attribute %q is left null, so it would be read from the environment", name)
		}
	}
	if len(resp.Schema.Blocks) != 0 {
		t.Errorf("the provider schema has blocks, which buildConfiguration does not set: %v", resp.Schema.Blocks)
	}
}

const leadingSpace = " "

func TestCheckEndpoint(t *testing.T) {
	for endpoint, allowed := range map[string]bool{
		"https://vault.example.com":            true,
		"https://vault.example.com:8443/base/": true,
		"http://vaultwarden.ns.svc":            true,
		"http://vaultwarden.ns.svc:80":         true,
		"HTTPS://vault.example.com":            true,
		"https://[::1]:8443":                   true,
		"":                                     false,
		"vault.example.com":                    false,
		"vault.example.com:8443":               false,
		"//vault.example.com":                  false,
		"/vault":                               false,
		"ftp://vault.example.com":              false,
		"file:///etc/passwd":                   false,
		"https://":                             false,
		"https:///path":                        false,
		"https://:8443":                        false,
		"https:vault.example.com":              false,
		"https://user@vault.example.com":       false,
		"https://user:pass@vault.example.com":  false,
		"https://vault.example.com/%zz":        false,
		// Not a literal: gocritic takes a key with a leading space for a typo.
		leadingSpace + "https://vault.example.com": false,
	} {
		err := checkEndpoint(endpoint)
		if allowed && err != nil {
			t.Errorf("endpoint %q: got error %v, want none", endpoint, err)
		}
		if !allowed && err == nil {
			t.Errorf("endpoint %q: got no error, want one", endpoint)
		}
	}
}
