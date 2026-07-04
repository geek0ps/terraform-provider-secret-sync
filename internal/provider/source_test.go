package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestResolveFields_LiteralAndTemplate(t *testing.T) {
	fields := map[string]fieldSourceModel{
		"username": {Literal: types.StringValue("kafka-user")},
		"password": {Literal: types.StringValue("kafka-pass")},
		"jaas": {
			Template: types.StringValue(
				`org.apache.kafka.common.security.scram.ScramLoginModule required username="${username}" password="${password}";`,
			),
		},
	}

	got, err := resolveFields(context.Background(), fields)
	if err != nil {
		t.Fatalf("resolveFields returned error: %v", err)
	}

	want := `{"jaas":"org.apache.kafka.common.security.scram.ScramLoginModule required username=\"kafka-user\" password=\"kafka-pass\";","password":"kafka-pass","username":"kafka-user"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestResolveFields_TemplateMissingReference(t *testing.T) {
	fields := map[string]fieldSourceModel{
		"greeting": {Template: types.StringValue("hello ${missing}")},
	}

	_, err := resolveFields(context.Background(), fields)
	if err == nil {
		t.Fatal("expected an error for an unresolved template reference, got nil")
	}
}

func TestResolveFields_TemplateCannotReferenceAnotherTemplate(t *testing.T) {
	fields := map[string]fieldSourceModel{
		"a": {Template: types.StringValue("literal-a")},
		"b": {Template: types.StringValue("${a}")},
	}

	_, err := resolveFields(context.Background(), fields)
	if err == nil {
		t.Fatal("expected an error since templates cannot reference other templates, got nil")
	}
}

func TestResolveFields_ExactlyOneModeRequired(t *testing.T) {
	fields := map[string]fieldSourceModel{
		"bad": {
			Literal:  types.StringValue("a"),
			Template: types.StringValue("b"),
		},
	}

	_, err := resolveFields(context.Background(), fields)
	if err == nil {
		t.Fatal("expected an error when a field sets more than one mode, got nil")
	}
}

func TestRenderFieldTemplate(t *testing.T) {
	resolved := map[string]string{"name": "world"}

	got, err := renderFieldTemplate("hello ${name}!", resolved)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "hello world!" {
		t.Errorf("got %q, want %q", got, "hello world!")
	}
}
