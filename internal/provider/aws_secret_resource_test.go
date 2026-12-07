package provider

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	tftypes "github.com/hashicorp/terraform-plugin-framework/types"
)

func TestDeleteSecretInput(t *testing.T) {
	cases := []struct {
		name      string
		window    tftypes.Int64
		wantForce bool
		wantDays  int64
	}{
		{"default 30", tftypes.Int64Value(30), false, 30},
		{"custom 7", tftypes.Int64Value(7), false, 7},
		{"zero forces delete", tftypes.Int64Value(0), true, 0},
		{"state from v0.1.x (null) keeps a recovery window", tftypes.Int64Null(), false, 30},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := deleteSecretInput("prod/db", c.window)
			if aws.ToString(in.SecretId) != "prod/db" {
				t.Fatalf("SecretId = %q", aws.ToString(in.SecretId))
			}
			if got := aws.ToBool(in.ForceDeleteWithoutRecovery); got != c.wantForce {
				t.Fatalf("ForceDeleteWithoutRecovery = %v, want %v", got, c.wantForce)
			}
			if c.wantForce && in.RecoveryWindowInDays != nil {
				t.Fatal("RecoveryWindowInDays must not be set with ForceDeleteWithoutRecovery")
			}
			if !c.wantForce && aws.ToInt64(in.RecoveryWindowInDays) != c.wantDays {
				t.Fatalf("RecoveryWindowInDays = %d, want %d", aws.ToInt64(in.RecoveryWindowInDays), c.wantDays)
			}
		})
	}
}

func TestIsScheduledForDeletion(t *testing.T) {
	scheduled := &types.InvalidRequestException{Message: aws.String("You can't create this secret because a secret with this name is already scheduled for deletion.")}
	other := &types.InvalidRequestException{Message: aws.String("some other problem")}

	if !isScheduledForDeletion(fmt.Errorf("operation error: %w", scheduled)) {
		t.Fatal("wrapped scheduled-for-deletion error not detected")
	}
	if isScheduledForDeletion(other) {
		t.Fatal("unrelated InvalidRequestException treated as scheduled for deletion")
	}
	if isScheduledForDeletion(errors.New("scheduled for deletion")) {
		t.Fatal("plain error should not match")
	}
	if isScheduledForDeletion(nil) {
		t.Fatal("nil should not match")
	}
}

func TestRecoveryWindowValidator(t *testing.T) {
	for _, d := range []int64{0, 7, 15, 30} {
		resp := &validator.Int64Response{}
		recoveryWindowValidator{}.ValidateInt64(context.Background(), validator.Int64Request{Path: path.Root("recovery_window_in_days"), ConfigValue: tftypes.Int64Value(d)}, resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%d should be valid", d)
		}
	}
	for _, d := range []int64{-1, 1, 6, 31} {
		resp := &validator.Int64Response{}
		recoveryWindowValidator{}.ValidateInt64(context.Background(), validator.Int64Request{Path: path.Root("recovery_window_in_days"), ConfigValue: tftypes.Int64Value(d)}, resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("%d should be rejected", d)
		}
	}
}

func TestNameAndRegionRequireReplace(t *testing.T) {
	resp := &resource.SchemaResponse{}
	(&AWSSecretResource{}).Schema(context.Background(), resource.SchemaRequest{}, resp)
	for _, attr := range []string{"name", "region"} {
		a, ok := resp.Schema.Attributes[attr].(rschema.StringAttribute)
		if !ok || len(a.PlanModifiers) == 0 {
			t.Errorf("%s should have a RequiresReplace plan modifier", attr)
		}
	}
	if _, ok := resp.Schema.Attributes["recovery_window_in_days"]; !ok {
		t.Error("recovery_window_in_days missing from schema")
	}
}
