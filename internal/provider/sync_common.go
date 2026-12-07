package provider

import (
	"context"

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
	// push writes value (the resolved source) to the destination.
	push(ctx context.Context, m *M, value string, isCreate bool) error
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
	if err := t.push(ctx, &m, value, true); err != nil {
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
	if err := t.push(ctx, &m, value, false); err != nil {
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
	if err := rehash(ctx, PM(&m)); err != nil {
		resp.Diagnostics.AddError("Unable to resolve source", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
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

func rehash(ctx context.Context, m syncModel) error {
	hash, err := hashSource(ctx, m.source())
	if err != nil {
		return err
	}
	m.setHash(hash)
	return nil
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
