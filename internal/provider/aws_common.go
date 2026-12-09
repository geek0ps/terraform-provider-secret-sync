package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

// awsConfig loads the AWS SDK default config chain (env vars, shared
// config/profile, SSO, IRSA, EKS Pod Identity, instance/task roles), with an
// optional region, named profile and role to assume on top. assume_role_arn
// is what makes cross-account syncs possible: read from one account, write
// to another, each with its own role.
func awsConfig(ctx context.Context, region, profile, assumeRoleARN string) (aws.Config, error) {
	opts := []func(*config.LoadOptions) error{}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("unable to load AWS config: %w", err)
	}
	if assumeRoleARN != "" {
		provider := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), assumeRoleARN, func(o *stscreds.AssumeRoleOptions) {
			o.RoleSessionName = "terraform-secret-sync"
		})
		cfg.Credentials = aws.NewCredentialsCache(provider)
	}
	return cfg, nil
}

// awsConnectionAttributes are shared by every AWS source and destination.
func awsConnectionAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"region": schema.StringAttribute{
			Optional:    true,
			Description: "AWS region. Falls back to the default AWS SDK config chain.",
		},
		"profile": schema.StringAttribute{
			Optional:    true,
			Description: "Named AWS profile. Falls back to the default AWS SDK config chain.",
		},
		"assume_role_arn": schema.StringAttribute{
			Optional:    true,
			Description: "IAM role to assume before calling AWS, e.g. to read from or write to another account.",
		},
	}
}

// callerAccount returns the account ID and partition of the current
// credentials, or empty strings if STS can't be reached.
func callerAccount(ctx context.Context, cfg aws.Config) (account, partition string) {
	out, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil || out.Account == nil || out.Arn == nil {
		return "", ""
	}
	partition = "aws"
	if parts := strings.SplitN(aws.ToString(out.Arn), ":", 3); len(parts) > 1 {
		partition = parts[1]
	}
	return aws.ToString(out.Account), partition
}
