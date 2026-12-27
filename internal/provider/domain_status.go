// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

// The status is only available in data sources. deSEC re-checks every domain at
// least daily, so in the state of a resource it would show up as a change made
// outside of Terraform all the time.

var domainStatusAttrTypes = map[string]attr.Type{
	"checked":           types.StringType,
	"nameserver_status": types.StringType,
	"nameservers":       types.ListType{ElemType: types.StringType},
	"secure_since":      types.StringType,
	"security_status":   types.StringType,
}

func domainStatusSchema() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "How the parent zone delegates the domain, as of deSEC's most recent check. " +
			"deSEC checks every domain at least once a day, so a recent change may not be visible yet. " +
			"Domains that are registered with deSEC itself, such as those under `dedyn.io`, are always delegated " +
			"securely and therefore not checked.",
		Computed: true,
		Attributes: map[string]schema.Attribute{
			"checked": schema.StringAttribute{
				MarkdownDescription: "Timestamp of the most recent check. `null` if the domain has not been checked yet.",
				Computed:            true,
			},
			"nameserver_status": schema.StringAttribute{
				MarkdownDescription: "Which nameservers the domain is delegated to: `correctly_delegated` (those of deSEC), " +
					"`multi_provider` (those of deSEC and others), `other_provider` (only others), `not_delegated`, or " +
					"`error` if this could not be determined. `null` if the domain has not been checked yet.",
				Computed: true,
			},
			"nameservers": schema.ListAttribute{
				MarkdownDescription: "The nameservers the domain is delegated to. Empty if the domain has not been checked yet or is not delegated.",
				Computed:            true,
				ElementType:         types.StringType,
			},
			"secure_since": schema.StringAttribute{
				MarkdownDescription: "Timestamp since when the domain has been securely delegated to deSEC. `null` if it is not, " +
					"or if deSEC does not check it.",
				Computed: true,
			},
			"security_status": schema.StringAttribute{
				MarkdownDescription: "Whether the delegation is secured with DNSSEC: `secure`, `insecure` (no DS records in the " +
					"parent zone, or the parent zone is not signed), `misconfigured` (validation fails, so validating resolvers " +
					"can't resolve the domain, usually because of outdated DS records), or `error` if this could not be " +
					"determined. `null` if the domain has not been checked yet or is not delegated.",
				Computed: true,
			},
		},
	}
}

func domainStatusToObject(ctx context.Context, s *api.DomainStatus) (types.Object, diag.Diagnostics) {
	if s == nil {
		return types.ObjectNull(domainStatusAttrTypes), nil
	}

	nameservers := s.Nameservers
	if nameservers == nil {
		nameservers = []string{}
	}
	list, diags := types.ListValueFrom(ctx, types.StringType, nameservers)
	if diags.HasError() {
		return types.ObjectNull(domainStatusAttrTypes), diags
	}

	obj, objDiags := types.ObjectValue(domainStatusAttrTypes, map[string]attr.Value{
		"checked":           types.StringPointerValue(s.Checked),
		"nameserver_status": types.StringPointerValue(s.NameserverStatus),
		"nameservers":       list,
		"secure_since":      types.StringPointerValue(s.SecureSince),
		"security_status":   types.StringPointerValue(s.SecurityStatus),
	})
	diags.Append(objDiags...)
	return obj, diags
}
