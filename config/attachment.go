package config

import "github.com/crossplane/upjet/v2/pkg/config"

const (
	itemAttachment = "vaultwarden_item_attachment"
	// attrFile is the path of a file the Terraform provider reads the
	// content of an attachment from.
	attrFile = "file"
)

// NoLocalFiles removes the arguments that make the Terraform provider read a
// file of its own filesystem.
//
// In Terraform such a path points to a file of the user who runs it. Here it
// would point into the provider's pod: anyone allowed to create an
// ItemAttachment could attach, and thereby read, any file the provider can
// read, e.g. the token of its service account. The content of an attachment
// is given through contentSecretRef or contentBase64SecretRef instead.
func NoLocalFiles() config.ResourceOption {
	return func(r *config.Resource) {
		if r.Name == itemAttachment {
			delete(r.TerraformResource.Schema, attrFile)
		}
	}
}
