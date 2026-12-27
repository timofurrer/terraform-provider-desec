// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"codeberg.org/miekg/dns"
	"codeberg.org/miekg/dns/dnsutil"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

var _ resource.Resource = (*recordsResource)(nil)
var _ resource.ResourceWithImportState = (*recordsResource)(nil)
var _ resource.ResourceWithValidateConfig = (*recordsResource)(nil)

var autoManagedRRTypes = map[uint16]bool{
	dns.TypeSOA:        true,
	dns.TypeRRSIG:      true,
	dns.TypeNSEC:       true,
	dns.TypeNSEC3:      true,
	dns.TypeNSEC3PARAM: true,
	dns.TypeCDNSKEY:    true,
	dns.TypeCDS:        true,
}

var recordsRRsetObjectType = types.ObjectType{
	AttrTypes: map[string]attr.Type{
		"subname": subnameStringType{},
		"type":    types.StringType,
		"ttl":     types.Int64Type,
		"rdata":   types.SetType{ElemType: types.StringType},
	},
}

func newRecordsResource() resource.Resource {
	return &recordsResource{}
}

type recordsResource struct {
	client *api.Client
}

type recordsResourceModel struct {
	Domain    types.String `tfsdk:"domain"`
	Exclusive types.Bool   `tfsdk:"exclusive"`
	Zonefile  types.String `tfsdk:"zonefile"`
	RRsets    types.Set    `tfsdk:"rrsets"`
}

type recordsRRsetModel struct {
	Subname subnameStringValue `tfsdk:"subname"`
	Type    types.String       `tfsdk:"type"`
	TTL     types.Int64        `tfsdk:"ttl"`
	RData   types.Set          `tfsdk:"rdata"`
}

func (r *recordsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_records"
}

func (r *recordsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a set of deSEC DNS RRsets via the bulk RRset API.\n\n" +
			"RRsets can be specified in one of two ways (mutually exclusive):\n\n" +
			"- **Mode A (`zonefile`)**: Provide a BIND-format zone file string. The `rrsets` attribute is computed.\n" +
			"- **Mode B (`rrsets`)**: Provide a structured set of RRset objects. The `zonefile` attribute is computed.\n\n" +
			"This resource **co-exists** with `desec_rrset` resources. Only the RRsets explicitly declared " +
			"are owned and managed; other RRsets in the domain are not touched.\n\n" +
			"The following record types are silently ignored in a `zonefile` because deSEC manages them automatically: " +
			"`SOA`, `RRSIG`, `NSEC`, `NSEC3`, `NSEC3PARAM`, `CDNSKEY`, `CDS`, and apex `NS` records. " +
			"To publish `CDNSKEY` or `CDS` records in addition to those of deSEC (e.g. for a multi-signer setup), declare them in `rrsets`.\n\n" +
			"~> **Note:** `DNSKEY` records in a `zonefile` are not ignored, but published in addition to the keys of deSEC. " +
			"Remove them from zone files exported from another DNS provider, unless you want to keep these keys.",

		Attributes: map[string]schema.Attribute{
			"domain": schema.StringAttribute{
				MarkdownDescription: "The domain name to manage RRsets for. Changing this forces a new resource.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"exclusive": schema.BoolAttribute{
				MarkdownDescription: "When `true`, only the declared RRsets may exist on the domain " +
					"(excluding automatically managed types such as SOA, RRSIG, NSEC*, CDNSKEY, CDS, " +
					"and apex NS, unless they are declared in `rrsets`). Any other RRsets found on the domain are deleted.\n\n" +
					"When `false` (the default), this resource co-exists with other records on the domain " +
					"and only manages the RRsets explicitly declared in the configuration.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
			},
			"zonefile": schema.StringAttribute{
				MarkdownDescription: "Zone file content in RFC 1035 / BIND format.\n\n" +
					"Mutually exclusive with `rrsets`. When set, the `rrsets` attribute is computed from the " +
					"parsed zone file. When `rrsets` is set instead, this attribute is computed as a canonical " +
					"reconstruction of the live RRsets.\n\n" +
					"Format and ordering differences (comments, whitespace, record ordering) are suppressed: " +
					"a plan will only show a diff when the set of RRsets or their values actually change.",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.String{
					recordsZonefileModifier{},
				},
			},
			"rrsets": schema.SetNestedAttribute{
				MarkdownDescription: "Structured set of RRset objects.\n\n" +
					"Mutually exclusive with `zonefile`. When set, the `zonefile` attribute is computed. " +
					"When `zonefile` is set instead, this attribute is computed from the parsed zone file.\n\n" +
					"Each element represents one RRset (a unique `(subname, type)` pair).",
				Optional: true,
				Computed: true,
				PlanModifiers: []planmodifier.Set{
					recordsSetModifier{},
				},
				// The nested attributes are required, but declared as optional and
				// checked in ValidateConfig: the framework mistakes the attributes
				// of an element that is unknown as a whole for missing ones.
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"subname": schema.StringAttribute{
							CustomType:          subnameStringType{},
							MarkdownDescription: "Required. The subdomain component. Use `\"\"` or `\"@\"` for the zone apex.",
							Optional:            true,
						},
						"type": schema.StringAttribute{
							MarkdownDescription: "Required. The DNS record type (e.g. `A`, `AAAA`, `MX`, `TXT`). Must be uppercase.",
							Optional:            true,
							Validators: []validator.String{
								stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Z][A-Z0-9]*$`), "must be an uppercase DNS record type (e.g. A, AAAA, MX, TXT)"),
							},
						},
						"ttl": schema.Int64Attribute{
							MarkdownDescription: "Required. Time-to-live in seconds. Must be at least the domain's `minimum_ttl`, and at most 86400 (one day).",
							Optional:            true,
							Validators: []validator.Int64{
								int64validator.AtLeast(1),
								int64validator.AtMost(maxTTL),
							},
						},
						"rdata": schema.SetAttribute{
							MarkdownDescription: "Required. RDATA values in presentation format.",
							Optional:            true,
							ElementType:         types.StringType,
						},
					},
				},
			},
		},
	}
}

func (r *recordsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var data recordsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if data.Zonefile.IsUnknown() || data.RRsets.IsUnknown() {
		return
	}

	zonefileSet := !data.Zonefile.IsNull()
	recordsSet := !data.RRsets.IsNull()

	if zonefileSet && recordsSet {
		resp.Diagnostics.AddAttributeError(
			path.Root("zonefile"),
			"Conflicting Configuration",
			"Only one of \"zonefile\" or \"rrsets\" may be specified, not both.",
		)
		return
	}

	if !zonefileSet && !recordsSet {
		resp.Diagnostics.AddError(
			"Missing Configuration",
			"Exactly one of \"zonefile\" or \"rrsets\" must be specified.",
		)
		return
	}

	if zonefileSet {
		validateZonefileTTLs(data, resp)
	}

	if recordsSet {
		models, diags := knownRecordsRRsets(ctx, data.RRsets)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		type rrKey struct{ subname, rrtype string }
		seen := make(map[rrKey]bool, len(models))
		for _, m := range models {
			if m.Subname.IsUnknown() || m.Type.IsUnknown() {
				continue
			}
			subname := m.Subname.ValueString()
			if subname == "@" {
				subname = ""
			}
			k := rrKey{subname, m.Type.ValueString()}
			if seen[k] {
				resp.Diagnostics.AddAttributeError(
					path.Root("rrsets"),
					"Duplicate RRset",
					fmt.Sprintf("Multiple entries with subname %q and type %q. Each (subname, type) pair must be unique.", m.Subname.ValueString(), m.Type.ValueString()),
				)
				return
			}
			seen[k] = true
		}
	}
}

// knownRecordsRRsets returns the elements of rrsets that are not unknown as a
// whole, and reports missing attributes of these elements.
func knownRecordsRRsets(ctx context.Context, set types.Set) ([]recordsRRsetModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	var objects []types.Object
	diags.Append(set.ElementsAs(ctx, &objects, false)...)

	var models []recordsRRsetModel
	for _, obj := range objects {
		if obj.IsUnknown() {
			continue
		}
		if obj.IsNull() {
			diags.AddAttributeError(path.Root("rrsets"), "Invalid RRset", "An element of \"rrsets\" must not be null.")
			continue
		}
		for _, name := range []string{"subname", "type", "ttl", "rdata"} {
			if obj.Attributes()[name].IsNull() {
				diags.AddAttributeError(path.Root("rrsets"), "Missing Configuration for Required Attribute",
					fmt.Sprintf("The attribute %q of an element of \"rrsets\" is required, but not set: %s", name, obj))
			}
		}
		var m recordsRRsetModel
		diags.Append(obj.As(ctx, &m, basetypes.ObjectAsOptions{})...)
		models = append(models, m)
	}
	return models, diags
}

func (r *recordsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*api.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *api.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	r.client = client
}

// ---- CRUD ----

func (r *recordsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data recordsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domain := data.Domain.ValueString()

	rrsets, diags := r.resolveRRsets(ctx, data, domain)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	entries := rrsetsToPutEntries(rrsets)

	if data.Exclusive.ValueBool() {
		allRRsets, err := r.client.ListRRsets(ctx, domain, api.ListRRsetsOptions{SkipCache: true})
		if err != nil && !api.IsNotFound(err) {
			resp.Diagnostics.AddError("Error Listing RRsets",
				fmt.Sprintf("Unable to list RRsets for domain %q: %s", domain, err))
			return
		}
		entries = append(entries, deletionEntriesForExtras(allRRsets, rrsets, nil)...)
	}

	entries = deduplicateEntries(entries)

	returned, err := r.client.BulkPutRRsets(ctx, domain, entries)
	if err != nil {
		resp.Diagnostics.AddError("Error Creating RRsets",
			fmt.Sprintf("Unable to create RRsets for domain %q: %s", domain, err))
		return
	}

	sortRRsets(returned)
	returned = reconcileRRsets(rrsets, returned)
	resp.Diagnostics.Append(r.setStateAfterWrite(ctx, &data, domain, returned)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *recordsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data recordsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domain := data.Domain.ValueString()

	allRRsets, err := r.client.ListRRsets(ctx, domain, api.ListRRsetsOptions{})
	if err != nil {
		if api.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error Reading RRsets",
			fmt.Sprintf("Unable to list RRsets for domain %q: %s", domain, err))
		return
	}

	var managed []api.RRset
	var stateRRsets []api.RRset

	importCase := data.RRsets.IsNull() || data.RRsets.IsUnknown() || len(data.RRsets.Elements()) == 0
	if !importCase {
		var diags diag.Diagnostics
		stateRRsets, diags = recordsSetToAPIRRsets(ctx, data.RRsets)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	owned := rrsetKeys(stateRRsets)
	for _, rs := range allRRsets {
		all := importCase || data.Exclusive.ValueBool()
		if owned[keyOf(rs)] || (all && !isIgnoredByDefault(rs)) {
			managed = append(managed, rs)
		}
	}

	sortRRsets(managed)
	managed = reconcileRRsets(stateRRsets, managed)

	recordsSet, diags := apiRRsetsToSet(ctx, managed)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.RRsets = recordsSet
	data.Zonefile = types.StringValue(rrsetToZonefile(domain, managed))

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *recordsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan recordsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state recordsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	domain := plan.Domain.ValueString()

	newRRsets, diags := r.resolveRRsets(ctx, plan, domain)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	entries := rrsetsToPutEntries(newRRsets)

	if plan.Exclusive.ValueBool() {
		stateRRsets, diags := recordsSetToAPIRRsets(ctx, state.RRsets)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		allRRsets, err := r.client.ListRRsets(ctx, domain, api.ListRRsetsOptions{SkipCache: true})
		if err != nil && !api.IsNotFound(err) {
			resp.Diagnostics.AddError("Error Listing RRsets",
				fmt.Sprintf("Unable to list RRsets for domain %q: %s", domain, err))
			return
		}
		entries = append(entries, deletionEntriesForExtras(allRRsets, newRRsets, stateRRsets)...)
	}

	entries = deduplicateEntries(entries)

	returned, err := r.client.BulkPutRRsets(ctx, domain, entries)
	if err != nil {
		resp.Diagnostics.AddError("Error Updating RRsets",
			fmt.Sprintf("Unable to update RRsets for domain %q: %s", domain, err))
		return
	}

	sortRRsets(returned)
	returned = reconcileRRsets(newRRsets, returned)
	resp.Diagnostics.Append(r.setStateAfterWrite(ctx, &plan, domain, returned)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *recordsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data recordsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	stateRRsets, diags := recordsSetToAPIRRsets(ctx, data.RRsets)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(stateRRsets) == 0 {
		return
	}

	entries := deletionEntriesForExtras(stateRRsets, nil, stateRRsets)
	if len(entries) == 0 {
		return
	}

	if _, err := r.client.BulkPutRRsets(ctx, data.Domain.ValueString(), entries); err != nil {
		if api.IsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Error Deleting RRsets",
			fmt.Sprintf("Unable to delete RRsets for domain %q: %s", data.Domain.ValueString(), err))
	}
}

func (r *recordsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), req.ID)...)
}

// ---- Helpers ----

func (r *recordsResource) resolveRRsets(ctx context.Context, data recordsResourceModel, domain string) ([]api.RRset, diag.Diagnostics) {
	if !data.Zonefile.IsNull() && !data.Zonefile.IsUnknown() {
		rrsets, err := parseZonefile(data.Zonefile.ValueString(), domain)
		if err != nil {
			var diags diag.Diagnostics
			diags.AddError("Invalid Zone File", fmt.Sprintf("Unable to parse zone file: %s", err))
			return nil, diags
		}
		return rrsets, nil
	}

	if !data.RRsets.IsNull() && !data.RRsets.IsUnknown() {
		return recordsSetToAPIRRsets(ctx, data.RRsets)
	}

	var diags diag.Diagnostics
	diags.AddError("Missing Configuration", "Either \"zonefile\" or \"rrsets\" must be specified.")
	return nil, diags
}

func (r *recordsResource) setStateAfterWrite(ctx context.Context, data *recordsResourceModel, domain string, returned []api.RRset) diag.Diagnostics {
	recordsSet, diags := apiRRsetsToSet(ctx, returned)
	if diags.HasError() {
		return diags
	}

	isZonefileMode := !data.Zonefile.IsNull() && !data.Zonefile.IsUnknown() && data.Zonefile.ValueString() != ""

	if isZonefileMode {
		data.RRsets = recordsSet
	} else {
		data.RRsets = recordsSet
		data.Zonefile = types.StringValue(rrsetToZonefile(domain, returned))
	}

	return diags
}

func isApexNS(subname, rrtype string) bool {
	return subname == "" && rrtype == "NS"
}

// validateZonefileTTLs reports RRsets whose TTL is too high for deSEC. Syntax
// errors are left to the apply, which reports them.
func validateZonefileTTLs(data recordsResourceModel, resp *resource.ValidateConfigResponse) {
	// The domain is unknown if it refers to a resource. A placeholder does the
	// job then, except for fully qualified names, which are skipped.
	domain := "domain.invalid"
	if !data.Domain.IsUnknown() {
		domain = data.Domain.ValueString()
	}
	rrsets, err := parseZonefile(data.Zonefile.ValueString(), domain)
	if err != nil {
		return
	}
	for _, rs := range rrsets {
		if rs.TTL > maxTTL {
			resp.Diagnostics.AddAttributeError(path.Root("zonefile"), "Invalid TTL",
				fmt.Sprintf("The TTL of the %s RRset with subname %q is %d, but deSEC accepts at most %d (one day).",
					rs.Type, rs.Subname, rs.TTL, maxTTL))
		}
	}
}

func parseZonefile(zonefile, domain string) ([]api.RRset, error) {
	origin := dnsutil.Fqdn(domain)
	zp := dns.NewZoneParser(strings.NewReader(zonefile), origin, "")

	type key struct{ subname, rrtype string }
	type group struct {
		ttl     int
		records []string
	}
	groups := map[key]*group{}

	for rr, ok := zp.Next(); ok; rr, ok = zp.Next() {
		rrtype := dns.RRToType(rr)
		if autoManagedRRTypes[rrtype] {
			continue
		}

		subname, inDomain := extractSubname(rr.Header().Name, origin)
		if !inDomain {
			continue
		}

		rrtypeStr := dns.TypeToString[rrtype]
		if isApexNS(subname, rrtypeStr) {
			continue
		}

		parts := strings.SplitN(rr.String(), "\t", 5)
		if len(parts) < 5 {
			continue
		}
		rdata := parts[4]

		k := key{subname, rrtypeStr}
		if groups[k] == nil {
			groups[k] = &group{ttl: int(rr.Header().TTL)}
		}
		groups[k].records = append(groups[k].records, rdata)
	}
	if err := zp.Err(); err != nil {
		return nil, fmt.Errorf("parsing zone file: %w", err)
	}

	result := make([]api.RRset, 0, len(groups))
	for k, g := range groups {
		recs := make([]string, len(g.records))
		copy(recs, g.records)
		sort.Strings(recs)
		result = append(result, api.RRset{
			Subname: k.subname,
			Type:    k.rrtype,
			TTL:     g.ttl,
			Records: recs,
		})
	}
	sortRRsets(result)
	return result, nil
}

func extractSubname(fqdn, origin string) (string, bool) {
	if fqdn == origin {
		return "", true
	}
	suffix := "." + origin
	if before, ok := strings.CutSuffix(fqdn, suffix); ok {
		return before, true
	}
	return "", false
}

func rrsetToZonefile(domain string, rrsets []api.RRset) string {
	sorted := make([]api.RRset, len(rrsets))
	copy(sorted, rrsets)
	sortRRsets(sorted)

	var sb strings.Builder
	for _, rs := range sorted {
		var owner string
		if rs.Subname == "" {
			owner = dnsutil.Fqdn(domain)
		} else {
			owner = rs.Subname + "." + dnsutil.Fqdn(domain)
		}
		recs := make([]string, len(rs.Records))
		copy(recs, rs.Records)
		sort.Strings(recs)
		for _, rec := range recs {
			fmt.Fprintf(&sb, "%s\t%d\tIN\t%s\t%s\n", owner, rs.TTL, rs.Type, rec)
		}
	}
	return sb.String()
}

func sortRRsets(rrsets []api.RRset) {
	sort.Slice(rrsets, func(i, j int) bool {
		if rrsets[i].Subname != rrsets[j].Subname {
			return rrsets[i].Subname < rrsets[j].Subname
		}
		return rrsets[i].Type < rrsets[j].Type
	})
}

func rrsetSetsEqual(a, b []api.RRset) bool {
	if len(a) != len(b) {
		return false
	}

	type rrKey struct{ subname, rrtype string }
	type rrVal struct {
		ttl     int
		records string
	}

	toMap := func(rrsets []api.RRset) map[rrKey]rrVal {
		m := make(map[rrKey]rrVal, len(rrsets))
		for _, rs := range rrsets {
			recs := make([]string, len(rs.Records))
			for i, rec := range rs.Records {
				recs[i] = canonicalRecord(rs.Type, rec)
			}
			sort.Strings(recs)
			m[rrKey{rs.Subname, rs.Type}] = rrVal{rs.TTL, strings.Join(recs, "\x00")}
		}
		return m
	}

	ma, mb := toMap(a), toMap(b)
	if len(ma) != len(mb) {
		return false
	}
	for k, va := range ma {
		vb, ok := mb[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}

// reconcileRRsets replaces the records of each RRset in actual with the
// records of the matching RRset in prior when both are equivalent (see
// reconcileRecords). This keeps the user's representation in state when
// deSEC returns a differently formatted but equivalent value, e.g. a long
// TXT string split into multiple character-strings.
func reconcileRRsets(prior, actual []api.RRset) []api.RRset {
	type rrKey struct{ subname, rrtype string }
	priorRecs := make(map[rrKey][]string, len(prior))
	for _, rs := range prior {
		priorRecs[rrKey{rs.Subname, rs.Type}] = rs.Records
	}

	out := make([]api.RRset, len(actual))
	for i, rs := range actual {
		if p, ok := priorRecs[rrKey{rs.Subname, rs.Type}]; ok {
			rs.Records = reconcileRecords(rs.Type, p, rs.Records)
		}
		out[i] = rs
	}
	return out
}

func rrsetsToPutEntries(rrsets []api.RRset) []api.BulkPutRRsetEntry {
	entries := make([]api.BulkPutRRsetEntry, len(rrsets))
	for i, rs := range rrsets {
		entries[i] = api.BulkPutRRsetEntry{
			Subname: rs.Subname,
			Type:    rs.Type,
			TTL:     rs.TTL,
			Records: rs.Records,
		}
	}
	return entries
}

// deletionEntriesForExtras returns the entries that delete everything that is
// not configured. RRsets that are ignored by default are only deleted if they
// were in the prior state, i.e. if they have been declared before. The apex NS
// RRset is never deleted, because the domain would stop working.
func deletionEntriesForExtras(allRRsets, configured, prior []api.RRset) []api.BulkPutRRsetEntry {
	wanted, owned := rrsetKeys(configured), rrsetKeys(prior)

	var entries []api.BulkPutRRsetEntry
	for _, rs := range allRRsets {
		k := keyOf(rs)
		if wanted[k] || isApexNS(rs.Subname, rs.Type) || (isIgnoredByDefault(rs) && !owned[k]) {
			continue
		}
		entries = append(entries, api.BulkPutRRsetEntry{
			Subname: rs.Subname,
			Type:    rs.Type,
			TTL:     rs.TTL,
			Records: []string{},
		})
	}
	return entries
}

// recordsKey identifies an RRset within a domain.
type recordsKey struct{ subname, rrtype string }

func keyOf(rs api.RRset) recordsKey {
	return recordsKey{rs.Subname, rs.Type}
}

func rrsetKeys(rrsets []api.RRset) map[recordsKey]bool {
	keys := make(map[recordsKey]bool, len(rrsets))
	for _, rs := range rrsets {
		keys[keyOf(rs)] = true
	}
	return keys
}

// isIgnoredByDefault reports whether an RRset is only managed if it is declared
// in rrsets. deSEC generates these RRsets, but lets users replace the apex NS
// RRset and publish additional CDS and CDNSKEY records.
func isIgnoredByDefault(rs api.RRset) bool {
	return autoManagedRRTypes[dns.StringToType[rs.Type]] || isApexNS(rs.Subname, rs.Type)
}

func deduplicateEntries(entries []api.BulkPutRRsetEntry) []api.BulkPutRRsetEntry {
	type rrKey struct{ subname, rrtype string }
	seen := make(map[rrKey]bool, len(entries))
	deduped := make([]api.BulkPutRRsetEntry, 0, len(entries))
	for _, e := range entries {
		k := rrKey{e.Subname, e.Type}
		if seen[k] {
			continue
		}
		seen[k] = true
		deduped = append(deduped, e)
	}
	return deduped
}

func apiRRsetsToSet(ctx context.Context, rrsets []api.RRset) (types.Set, diag.Diagnostics) {
	objs := make([]attr.Value, len(rrsets))
	for i, rs := range rrsets {
		recs := make([]string, len(rs.Records))
		copy(recs, rs.Records)
		sort.Strings(recs)

		recsSet, diags := types.SetValueFrom(ctx, types.StringType, recs)
		if diags.HasError() {
			return types.SetNull(recordsRRsetObjectType), diags
		}

		obj, diags := types.ObjectValue(recordsRRsetObjectType.AttrTypes, map[string]attr.Value{
			"subname": subnameStringValue{StringValue: types.StringValue(rs.Subname)},
			"type":    types.StringValue(rs.Type),
			"ttl":     types.Int64Value(int64(rs.TTL)),
			"rdata":   recsSet,
		})
		if diags.HasError() {
			return types.SetNull(recordsRRsetObjectType), diags
		}
		objs[i] = obj
	}

	return types.SetValue(recordsRRsetObjectType, objs)
}

func recordsSetToAPIRRsets(ctx context.Context, set types.Set) ([]api.RRset, diag.Diagnostics) {
	var diags diag.Diagnostics

	// Unknown values would be taken for zero values, e.g. an unknown subname for the apex.
	value, err := set.ToTerraformValue(ctx)
	if err != nil {
		diags.AddError("Invalid RRsets", fmt.Sprintf("Unable to convert the RRsets: %s", err))
		return nil, diags
	}
	if !value.IsFullyKnown() {
		diags.AddError("Unknown RRsets", "The RRsets contain values that are not known yet.")
		return nil, diags
	}

	var models []recordsRRsetModel
	diags.Append(set.ElementsAs(ctx, &models, false)...)
	if diags.HasError() {
		return nil, diags
	}

	rrsets := make([]api.RRset, len(models))
	for i, m := range models {
		var recs []string
		diags = m.RData.ElementsAs(ctx, &recs, false)
		if diags.HasError() {
			return nil, diags
		}
		subname := m.Subname.ValueString()
		if subname == "@" {
			subname = ""
		}
		rrsets[i] = api.RRset{
			Subname: subname,
			Type:    m.Type.ValueString(),
			TTL:     int(m.TTL.ValueInt64()),
			Records: recs,
		}
	}
	return rrsets, nil
}

// ---- Plan modifiers ----

type recordsZonefileModifier struct{}

func (recordsZonefileModifier) Description(_ context.Context) string {
	return "Handles semantic equality for the zonefile attribute across both input and computed modes."
}

func (m recordsZonefileModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (recordsZonefileModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}

	var stateData recordsResourceModel
	if diags := req.State.Get(ctx, &stateData); diags.HasError() {
		return
	}
	if stateData.RRsets.IsNull() || stateData.RRsets.IsUnknown() {
		return
	}

	stateRRsets, diags := recordsSetToAPIRRsets(ctx, stateData.RRsets)
	if diags.HasError() {
		return
	}

	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() {
		if req.ConfigValue.Equal(req.StateValue) {
			return
		}
		newRRsets, err := parseZonefile(req.ConfigValue.ValueString(), stateData.Domain.ValueString())
		if err != nil {
			return
		}
		if rrsetSetsEqual(newRRsets, stateRRsets) {
			resp.PlanValue = req.StateValue
		}
		return
	}

	if !resp.PlanValue.IsUnknown() {
		return
	}

	var planData recordsResourceModel
	if diags := req.Plan.Get(ctx, &planData); diags.HasError() {
		return
	}
	if planData.RRsets.IsNull() || planData.RRsets.IsUnknown() {
		return
	}

	newRRsets, diags := recordsSetToAPIRRsets(ctx, planData.RRsets)
	if diags.HasError() {
		return
	}

	if rrsetSetsEqual(newRRsets, stateRRsets) {
		resp.PlanValue = req.StateValue
	}
}

type recordsSetModifier struct{}

func (recordsSetModifier) Description(_ context.Context) string {
	return "Handles semantic equality for the rrsets attribute across both input and computed modes."
}

func (m recordsSetModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (recordsSetModifier) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}

	if !resp.PlanValue.IsUnknown() {
		return
	}

	var stateData recordsResourceModel
	if diags := req.State.Get(ctx, &stateData); diags.HasError() {
		return
	}
	if stateData.RRsets.IsNull() || stateData.RRsets.IsUnknown() {
		return
	}
	if stateData.Domain.IsNull() || stateData.Domain.IsUnknown() {
		return
	}

	stateRRsets, diags := recordsSetToAPIRRsets(ctx, stateData.RRsets)
	if diags.HasError() {
		return
	}

	var planData recordsResourceModel
	if diags := req.Plan.Get(ctx, &planData); diags.HasError() {
		return
	}

	if !planData.Zonefile.IsNull() && !planData.Zonefile.IsUnknown() {
		newRRsets, err := parseZonefile(planData.Zonefile.ValueString(), stateData.Domain.ValueString())
		if err != nil {
			return
		}
		if rrsetSetsEqual(newRRsets, stateRRsets) {
			resp.PlanValue = req.StateValue
		}
	}
}
