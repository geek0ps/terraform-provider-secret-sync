package provider

import (
	"context"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

// Every destination resource works the same way: Create/Update resolve the
// source and push it, Read only re-hashes the source (push-only, no drift
// detection on the destination), Delete removes the destination secret.
// syncModel and the helpers below hold that shared flow; each resource only
// implements push and remove.

type syncModel interface {
	source() *secretSourceModel
	setHash(string)
}

type syncTarget[M any] interface {
	// push writes value (the resolved source) to the destination. prior is
	// the state before this change, or nil when creating.
	push(ctx context.Context, m *M, prior *M, value string) error
	remove(ctx context.Context, m *M) error
}

func syncCreate[M any, PM interface {
	*M
	syncModel
}](ctx context.Context, t syncTarget[M], req resource.CreateRequest, resp *resource.CreateResponse, what string) {
	var m M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	value, err := resolveSource(ctx, PM(&m).source())
	if err != nil {
		resp.Diagnostics.AddError("Unable to resolve source", err.Error())
		return
	}
	if err := t.push(ctx, &m, nil, value); err != nil {
		resp.Diagnostics.AddError("Unable to create "+what, err.Error())
		return
	}
	PM(&m).setHash(sha256Hex([]byte(value)))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func syncUpdate[M any, PM interface {
	*M
	syncModel
}](ctx context.Context, t syncTarget[M], req resource.UpdateRequest, resp *resource.UpdateResponse, what string) {
	var m, prior M
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	value, err := resolveSource(ctx, PM(&m).source())
	if err != nil {
		resp.Diagnostics.AddError("Unable to resolve source", err.Error())
		return
	}
	if err := t.push(ctx, &m, &prior, value); err != nil {
		resp.Diagnostics.AddError("Unable to update "+what, err.Error())
		return
	}
	PM(&m).setHash(sha256Hex([]byte(value)))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func syncRead[M any, PM interface {
	*M
	syncModel
}](ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m M
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if hash, ok := refreshSourceHash(ctx, PM(&m).source(), &resp.Diagnostics); ok {
		PM(&m).setHash(hash)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// refreshSourceHash resolves the source during Read so a changed upstream
// value shows up in the plan. If the source can't be read (for example a
// plan-only CI job without source credentials), Read keeps the last known
// hash and warns instead of failing: the plan then can't see upstream
// changes, but everything else still plans. Create and Update always need
// the source and still fail loudly.
func refreshSourceHash(ctx context.Context, source *secretSourceModel, diags *diag.Diagnostics) (string, bool) {
	hash, err := hashSource(ctx, source)
	if err != nil {
		diags.AddWarning("Source not read: upstream changes not checked",
			"The source could not be read, so this plan can't tell whether the secret changed upstream. "+
				"The last synced value is assumed. Apply still reads the source and fails if it can't.\n\n"+err.Error())
		return "", false
	}
	return hash, true
}

func syncDelete[M any](ctx context.Context, t syncTarget[M], req resource.DeleteRequest, resp *resource.DeleteResponse, what string) {
	var m M
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := t.remove(ctx, &m); err != nil {
		resp.Diagnostics.AddError("Unable to delete "+what, err.Error())
	}
}

// Common schema pieces.

func idAttribute(desc string) rschema.Attribute {
	return rschema.StringAttribute{
		Computed:      true,
		Description:   desc,
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
}

func sourceHashAttribute() rschema.Attribute {
	return rschema.StringAttribute{
		Computed:    true,
		Description: "Hash of the resolved source value, used to detect upstream changes. Never the value itself.",
	}
}

func replaceString(desc string, required bool) rschema.Attribute {
	return rschema.StringAttribute{
		Required:      required,
		Optional:      !required,
		Description:   desc,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

func stringMap(ctx context.Context, m tftypes.Map) map[string]string {
	out := map[string]string{}
	if m.IsNull() || m.IsUnknown() {
		return out
	}
	_ = m.ElementsAs(ctx, &out, false)
	return out
}

// removedKeys returns the keys of before that are not in after, sorted.
func removedKeys(before, after map[string]string) []string {
	var out []string
	for k := range before {
		if _, ok := after[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
