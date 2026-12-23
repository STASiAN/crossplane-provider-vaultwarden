package clients

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crossplane/upjet/v2/pkg/terraform"

	tfprovider "github.com/STASiAN/crossplane-provider-vaultwarden/third_party/terraform-provider-vaultwarden"

	clusterv1beta1 "github.com/STASiAN/crossplane-provider-vaultwarden/apis/cluster/v1beta1"
	namespacedv1beta1 "github.com/STASiAN/crossplane-provider-vaultwarden/apis/namespaced/v1beta1"
)

const (
	// error messages
	errNoProviderConfig     = "no providerConfigRef provided"
	errGetProviderConfig    = "cannot get referenced ProviderConfig"
	errTrackUsage           = "cannot track ProviderConfig usage"
	errExtractCredentials   = "cannot extract credentials"
	errUnmarshalCredentials = "cannot unmarshal vaultwarden credentials as JSON"
	errEndpointMissing      = "vaultwarden credentials: endpoint is required"
	errEndpointInvalid      = "vaultwarden credentials: endpoint is not a valid URL"
	errEndpointScheme       = "vaultwarden credentials: endpoint must be an absolute http:// or https:// URL"
	errEndpointHost         = "vaultwarden credentials: endpoint must have a host"
	errEndpointUserinfo     = "vaultwarden credentials: endpoint must not contain user:password@"

	// Vaultwarden Terraform provider configuration attribute names.
	keyEndpoint       = "endpoint"
	keyAdminToken     = "admin_token"
	keyEmail          = "email"
	keyMasterPassword = "master_password"
	keyClientID       = "client_id"
	keyClientSecret   = "client_secret"
	keyMaxRetryWait   = "max_retry_wait"

	// defaultMaxRetryWait mirrors the Terraform provider's default, in seconds.
	defaultMaxRetryWait = 60
)

// stringKeys are the string attributes of the Terraform provider.
var stringKeys = []string{
	keyEndpoint,
	keyAdminToken,
	keyEmail,
	keyMasterPassword,
	keyClientID,
	keyClientSecret,
}

// buildConfiguration turns the credentials JSON of a ProviderConfig into the
// Terraform provider configuration. Only endpoint is required;
// email/master_password authenticate as a user and admin_token as the server
// admin, and both can be combined.
func buildConfiguration(creds map[string]any) (map[string]any, error) {
	cfg := map[string]any{}
	for _, k := range stringKeys {
		// The Terraform provider reads every null attribute from the
		// VAULTWARDEN_* environment of the pod, which would hand credentials
		// set there to whatever endpoint a ProviderConfig names. An explicit
		// empty string is not null, so the environment is never consulted.
		cfg[k] = ""
		v, ok := creds[k]
		if !ok || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return nil, errors.Errorf("vaultwarden credentials: %q must be a string", k)
		}
		cfg[k] = s
	}
	if err := checkEndpoint(cfg[keyEndpoint].(string)); err != nil {
		return nil, err
	}
	// Same reason as above: never leave it to VAULTWARDEN_MAX_RETRY_WAIT.
	cfg[keyMaxRetryWait] = defaultMaxRetryWait
	if v, ok := creds[keyMaxRetryWait]; ok && v != nil {
		cfg[keyMaxRetryWait] = v
	}
	return cfg, nil
}

// checkEndpoint requires an absolute http(s) URL with a host. Plain http is
// allowed for in-cluster services. The endpoint is kept out of the errors, as
// a rejected one may embed credentials.
func checkEndpoint(endpoint string) error {
	if endpoint == "" {
		return errors.New(errEndpointMissing)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return errors.New(errEndpointInvalid)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New(errEndpointScheme)
	}
	if u.Hostname() == "" {
		return errors.New(errEndpointHost)
	}
	if u.User != nil {
		return errors.New(errEndpointUserinfo)
	}
	return nil
}

// TerraformSetupBuilder builds Terraform a terraform.SetupFn function which
// returns Terraform provider setup configuration
func TerraformSetupBuilder(version, providerSource, providerVersion string) terraform.SetupFn {
	return func(ctx context.Context, client client.Client, mg resource.Managed) (terraform.Setup, error) {
		ps := terraform.Setup{
			Version: version,
			Requirement: terraform.ProviderRequirement{
				Source:  providerSource,
				Version: providerVersion,
			},
		}

		pcSpec, err := resolveProviderConfig(ctx, client, mg)
		if err != nil {
			return terraform.Setup{}, errors.Wrap(err, "cannot resolve provider config")
		}

		data, err := resource.CommonCredentialExtractor(ctx, pcSpec.Credentials.Source, client, pcSpec.Credentials.CommonCredentialSelectors)
		if err != nil {
			return ps, errors.Wrap(err, errExtractCredentials)
		}
		creds := map[string]any{}
		if err := json.Unmarshal(data, &creds); err != nil {
			return ps, errors.Wrap(err, errUnmarshalCredentials)
		}

		ps.Configuration, err = buildConfiguration(creds)
		if err != nil {
			return ps, err
		}
		// A fresh instance per setup: upjet configures it with this
		// ProviderConfig's credentials.
		ps.FrameworkProvider = tfprovider.New(providerVersion)()
		return ps, nil
	}
}

func toSharedPCSpec(pc *clusterv1beta1.ProviderConfig) (*namespacedv1beta1.ProviderConfigSpec, error) {
	if pc == nil {
		return nil, nil
	}
	data, err := json.Marshal(pc.Spec)
	if err != nil {
		return nil, err
	}

	var mSpec namespacedv1beta1.ProviderConfigSpec
	err = json.Unmarshal(data, &mSpec)
	return &mSpec, err
}

func resolveProviderConfig(ctx context.Context, crClient client.Client, mg resource.Managed) (*namespacedv1beta1.ProviderConfigSpec, error) {
	switch managed := mg.(type) {
	case resource.LegacyManaged: //nolint:staticcheck // still handling cluster-scoped behavior
		return resolveLegacy(ctx, crClient, managed)
	case resource.ModernManaged:
		return resolveModern(ctx, crClient, managed)
	default:
		return nil, errors.New("resource is not a managed resource")
	}
}

func resolveLegacy(ctx context.Context, client client.Client, mg resource.LegacyManaged) (*namespacedv1beta1.ProviderConfigSpec, error) { //nolint:staticcheck // still handling cluster-scoped behavior
	configRef := mg.GetProviderConfigReference()
	if configRef == nil {
		return nil, errors.New(errNoProviderConfig)
	}
	pc := &clusterv1beta1.ProviderConfig{}
	if err := client.Get(ctx, types.NamespacedName{Name: configRef.Name}, pc); err != nil {
		return nil, errors.Wrap(err, errGetProviderConfig)
	}

	t := resource.NewLegacyProviderConfigUsageTracker(client, &clusterv1beta1.ProviderConfigUsage{})
	if err := t.Track(ctx, mg); err != nil {
		return nil, errors.Wrap(err, errTrackUsage)
	}

	return toSharedPCSpec(pc)
}

func resolveModern(ctx context.Context, crClient client.Client, mg resource.ModernManaged) (*namespacedv1beta1.ProviderConfigSpec, error) {
	configRef := mg.GetProviderConfigReference()
	if configRef == nil {
		return nil, errors.New(errNoProviderConfig)
	}

	pcRuntimeObj, err := crClient.Scheme().New(namespacedv1beta1.SchemeGroupVersion.WithKind(configRef.Kind))
	if err != nil {
		return nil, errors.Wrap(err, "unknown GVK for ProviderConfig")
	}
	pcObj, ok := pcRuntimeObj.(client.Object)
	if !ok {
		// This indicates a programming error, types are not properly generated
		return nil, errors.New(" is not an Object")
	}

	// Namespace will be ignored if the PC is a cluster-scoped type
	if err := crClient.Get(ctx, types.NamespacedName{Name: configRef.Name, Namespace: mg.GetNamespace()}, pcObj); err != nil {
		return nil, errors.Wrap(err, errGetProviderConfig)
	}

	var pcSpec namespacedv1beta1.ProviderConfigSpec
	pcu := &namespacedv1beta1.ProviderConfigUsage{}
	switch pc := pcObj.(type) {
	case *namespacedv1beta1.ProviderConfig:
		pcSpec = pc.Spec
		if err := checkNamespacedSource(pcSpec.Credentials.Source); err != nil {
			return nil, err
		}
		if pcSpec.Credentials.SecretRef != nil {
			pcSpec.Credentials.SecretRef.Namespace = mg.GetNamespace()
		}
	case *namespacedv1beta1.ClusterProviderConfig:
		pcSpec = pc.Spec
	default:
		return nil, errors.New("unknown provider config type")
	}
	t := resource.NewProviderConfigUsageTracker(crClient, pcu)
	if err := t.Track(ctx, mg); err != nil {
		return nil, errors.Wrap(err, errTrackUsage)
	}
	return &pcSpec, nil
}
