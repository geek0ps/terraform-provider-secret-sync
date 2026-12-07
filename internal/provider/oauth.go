package provider

import (
	"context"
	"net/http"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

func oauthClient(ctx context.Context, creds *google.Credentials) *http.Client {
	client := oauth2.NewClient(ctx, creds.TokenSource)
	client.Timeout = httpClient.Timeout
	return client
}
