// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

// Ensure accountDataSource satisfies the datasource interface.
var _ datasource.DataSource = (*accountDataSource)(nil)

// newAccountDataSource creates a new accountDataSource.
func newAccountDataSource() datasource.DataSource {
	return &accountDataSource{}
}

// accountDataSource reads the deSEC account that the API token belongs to.
type accountDataSource struct {
	client *api.Client
}

// accountDataSourceModel describes the data source data model.
type accountDataSourceModel struct {
	ID                     types.String `tfsdk:"id"`
	Email                  types.String `tfsdk:"email"`
	Created                types.String `tfsdk:"created"`
	LimitDomains           types.Int64  `tfsdk:"limit_domains"`
	DomainsUnderManagement types.Int64  `tfsdk:"domains_under_management"`
	SecureDomains          types.Int64  `tfsdk:"secure_domains"`
	OutreachPreference     types.Bool   `tfsdk:"outreach_preference"`
}

func (d *accountDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (d *accountDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Retrieves information about the deSEC account that the API token belongs to, such as its domain limit.\n\n" +
			"The API token needs the `perm_manage_tokens` permission.\n\n" +
			"See the [deSEC API documentation](https://desec.readthedocs.io/en/latest/auth/account.html#retrieve-account-information) for details.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The ID of the account.",
				Computed:            true,
			},
			"email": schema.StringAttribute{
				MarkdownDescription: "The email address of the account.",
				Computed:            true,
			},
			"created": schema.StringAttribute{
				MarkdownDescription: "Timestamp of the registration in ISO 8601 format.",
				Computed:            true,
			},
			"limit_domains": schema.Int64Attribute{
				MarkdownDescription: "The maximum number of domains the account can create. Unless deSEC has set a limit for " +
					"the account explicitly, it grows with the number of securely delegated domains.",
				Computed: true,
			},
			"domains_under_management": schema.Int64Attribute{
				MarkdownDescription: "The number of domains the account can manage. This includes domains of other accounts that " +
					"it can access through tokens with a user override, so it can be higher than the number of domains that " +
					"count against `limit_domains`.",
				Computed: true,
			},
			"secure_domains": schema.Int64Attribute{
				MarkdownDescription: "The number of domains that are delegated to deSEC with DNSSEC enabled. Domains registered " +
					"with deSEC itself, such as those under `dedyn.io`, always count.",
				Computed: true,
			},
			"outreach_preference": schema.BoolAttribute{
				MarkdownDescription: "Whether deSEC may send emails about its developments.",
				Computed:            true,
			},
		},
	}
}

func (d *accountDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*api.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *api.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	d.client = client
}

func (d *accountDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	account, err := d.client.GetAccount(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error Reading Account",
			fmt.Sprintf("Unable to read the account. The API token needs the perm_manage_tokens permission: %s", err))
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &accountDataSourceModel{
		ID:                     types.StringValue(account.ID),
		Email:                  types.StringValue(account.Email),
		Created:                types.StringValue(account.Created),
		LimitDomains:           types.Int64Value(account.LimitDomains),
		DomainsUnderManagement: types.Int64Value(account.DomainsUnderManagement),
		SecureDomains:          types.Int64PointerValue(account.SecureDomains),
		OutreachPreference:     types.BoolValue(account.OutreachPreference),
	})...)
}
