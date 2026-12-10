// SPDX-License-Identifier: MPL-2.0

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/impersonate"
)

const requestTimeout = 60 * time.Second

// AuthConfig selects how the provider authenticates. With every field empty
// it uses Application Default Credentials.
type AuthConfig struct {
	CredentialsFile           string
	AccessToken               string
	ImpersonateServiceAccount string
	// Subject is the Workspace user a service account acts as, through
	// domain-wide delegation.
	Subject string
	// QuotaProject is sent as X-Goog-User-Project. User credentials need it.
	QuotaProject string
}

// Validate rejects combinations in which one setting would silently be ignored.
func (a AuthConfig) Validate() error {
	if a.AccessToken != "" && (a.CredentialsFile != "" || a.ImpersonateServiceAccount != "" || a.Subject != "") {
		return errors.New("access_token cannot be combined with credentials_file, impersonate_service_account or subject")
	}
	if a.CredentialsFile != "" && a.ImpersonateServiceAccount != "" {
		return errors.New("credentials_file and impersonate_service_account cannot be combined; " +
			"impersonation uses Application Default Credentials as its source")
	}
	if a.Subject != "" && a.CredentialsFile == "" && a.ImpersonateServiceAccount == "" {
		return errors.New("subject requires credentials_file or impersonate_service_account: " +
			"plain Application Default Credentials cannot act as a Workspace user")
	}
	return nil
}

// httpClient returns a client whose tokens carry only the given scope.
//
// Domain-wide delegation refuses a token request when any one of its scopes
// is not authorized, so each API gets its own token: a configuration that only
// manages groups then needs only the group scope authorized.
func (a AuthConfig) httpClient(ctx context.Context, scope string) (*http.Client, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	// The context of the Configure RPC ends before the first resource RPC, and
	// tokens are refreshed later than that.
	ctx = context.WithValue(context.WithoutCancel(ctx), oauth2.HTTPClient, &http.Client{Timeout: requestTimeout})

	var ts oauth2.TokenSource
	switch {
	case a.AccessToken != "":
		ts = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: a.AccessToken})

	case a.CredentialsFile != "":
		data, err := os.ReadFile(a.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("cannot read credentials_file: %w", err)
		}
		var kind struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &kind) != nil || kind.Type != "service_account" {
			return nil, errors.New("credentials_file must contain a service account key; " +
				"use Application Default Credentials for other credential types")
		}
		cfg, err := google.JWTConfigFromJSON(data, scope)
		if err != nil {
			return nil, errors.New("credentials_file holds an invalid service account key")
		}
		// The key file names the server that receives the signed assertion.
		if cfg.TokenURL != "https://oauth2.googleapis.com/token" && cfg.TokenURL != "https://accounts.google.com/o/oauth2/token" {
			return nil, errors.New("credentials_file names an unexpected token_uri")
		}
		cfg.Subject = a.Subject
		ts = cfg.TokenSource(ctx)

	case a.ImpersonateServiceAccount != "":
		var err error
		ts, err = impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
			TargetPrincipal: a.ImpersonateServiceAccount,
			Scopes:          []string{scope},
			Subject:         a.Subject,
		})
		if err != nil {
			return nil, fmt.Errorf("cannot impersonate %s: %w", a.ImpersonateServiceAccount, err)
		}

	default:
		creds, err := google.FindDefaultCredentials(ctx, scope)
		if err != nil {
			return nil, errors.New("no Application Default Credentials found; run `gcloud auth application-default login` " +
				"or configure impersonate_service_account, credentials_file or access_token")
		}
		ts = creds.TokenSource
	}

	base := http.DefaultTransport
	if a.QuotaProject != "" {
		base = quotaProjectTransport{project: a.QuotaProject, base: base}
	}
	return &http.Client{
		Transport: &oauth2.Transport{Source: oauth2.ReuseTokenSource(nil, ts), Base: base},
		Timeout:   requestTimeout,
	}, nil
}

type quotaProjectTransport struct {
	project string
	base    http.RoundTripper
}

func (t quotaProjectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-Goog-User-Project", t.project)
	return t.base.RoundTrip(req)
}
