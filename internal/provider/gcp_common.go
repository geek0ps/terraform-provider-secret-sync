package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/oauth2/google"
)

// GCP Secret Manager is called over its REST API with an OAuth2 client from
// Application Default Credentials, which keeps the provider free of the
// heavier gRPC client libraries. gcpBaseURL is a variable so tests can point
// it at a local server.
var gcpBaseURL = "https://secretmanager.googleapis.com/v1/"

// gcpHTTPClient is overridable in tests.
var gcpHTTPClient = func(ctx context.Context, credentialsJSON string) (*http.Client, error) {
	const scope = "https://www.googleapis.com/auth/cloud-platform"
	if credentialsJSON != "" {
		creds, err := google.CredentialsFromJSON(ctx, []byte(credentialsJSON), scope)
		if err != nil {
			return nil, fmt.Errorf("invalid GCP credentials JSON: %w", err)
		}
		return oauthClient(ctx, creds), nil
	}
	creds, err := google.FindDefaultCredentials(ctx, scope)
	if err != nil {
		return nil, fmt.Errorf("unable to find GCP Application Default Credentials: %w", err)
	}
	return oauthClient(ctx, creds), nil
}

func gcpClient(ctx context.Context, credentialsJSON string) (*http.Client, error) {
	return gcpHTTPClient(ctx, credentialsJSON)
}

// errGCPNotFound and errGCPConflict let callers branch on 404 / 409.
type gcpStatusError struct {
	Status int
	Msg    string
}

func (e *gcpStatusError) Error() string { return e.Msg }

func isGCPStatus(err error, status int) bool {
	se, ok := err.(*gcpStatusError)
	return ok && se.Status == status
}

// gcpDo calls path (relative to gcpBaseURL) and decodes the JSON response
// into out, if out is not nil.
func gcpDo(ctx context.Context, client *http.Client, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, gcpBaseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return &gcpStatusError{Status: resp.StatusCode, Msg: fmt.Sprintf("GCP Secret Manager %s %s: %s: %s",
			method, path, resp.Status, strings.TrimSpace(string(data)))}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("unable to parse GCP response: %w", err)
		}
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
