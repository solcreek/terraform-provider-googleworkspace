// SPDX-License-Identifier: MPL-2.0

// Package workspace wraps Google's official Go SDK for the APIs that configure
// Google Workspace. It owns retries, pacing and error messages.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	directory "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/cloudidentity/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/groupssettings/v1"
	"google.golang.org/api/option"
)

// MyCustomer is the alias of the customer the credentials belong to.
const MyCustomer = "my_customer"

// Config configures a Client.
type Config struct {
	Auth AuthConfig
	// Customer is a customer ID such as C01abc234, or MyCustomer.
	Customer string
	// ReadOnly requests read-only scopes and refuses every write.
	ReadOnly  bool
	UserAgent string
}

// Client calls the Google Workspace admin APIs.
type Client struct {
	customer string
	readOnly bool

	orgUnits *directory.Service
	groups   *directory.Service
	users    *directory.Service
	roles    *directory.Service
	settings *groupssettings.Service
	policies *cloudidentity.Service

	// The Policy API allows one request per second per customer, and Google
	// does not raise that limit (documented, read 2026-12-10).
	policyPace pacer

	customerMu sync.Mutex
	customerID string

	retries int
	wait    func(context.Context, time.Duration) error
}

// New returns a client. It does not call Google: a missing scope or role shows
// up at the first request of the API that needs it.
func New(ctx context.Context, cfg Config) (*Client, error) {
	return newClient(ctx, cfg, func(scope string) ([]option.ClientOption, error) {
		h, err := cfg.Auth.httpClient(ctx, scope)
		if err != nil {
			return nil, err
		}
		return []option.ClientOption{option.WithHTTPClient(h)}, nil
	})
}

// NewForTesting returns a client for an API served at endpoint, without
// authentication, pacing or waiting between retries.
func NewForTesting(ctx context.Context, cfg Config, endpoint string) (*Client, error) {
	c, err := newClient(ctx, cfg, func(string) ([]option.ClientOption, error) {
		return []option.ClientOption{option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(endpoint)}, nil
	})
	if err != nil {
		return nil, err
	}
	c.settings.BasePath = endpoint + "/groups/v1/groups/"
	c.wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	c.policyPace.interval = 0
	return c, nil
}

func newClient(ctx context.Context, cfg Config, options func(scope string) ([]option.ClientOption, error)) (*Client, error) {
	if cfg.Customer == "" {
		cfg.Customer = MyCustomer
	}
	c := &Client{
		customer:   cfg.Customer,
		readOnly:   cfg.ReadOnly,
		policyPace: pacer{interval: 1100 * time.Millisecond},
		retries:    6,
		wait:       sleep,
	}
	// SDK services must outlive the Configure RPC.
	ctx = context.WithoutCancel(ctx)

	scope := func(write, read string) string {
		if cfg.ReadOnly {
			return read
		}
		return write
	}
	opts := func(scope string) ([]option.ClientOption, error) {
		o, err := options(scope)
		if err != nil {
			return nil, err
		}
		return append(o, option.WithUserAgent(cfg.UserAgent)), nil
	}

	for _, d := range []struct {
		target **directory.Service
		scope  string
	}{
		{&c.orgUnits, scope(directory.AdminDirectoryOrgunitScope, directory.AdminDirectoryOrgunitReadonlyScope)},
		{&c.groups, scope(directory.AdminDirectoryGroupScope, directory.AdminDirectoryGroupReadonlyScope)},
		{&c.users, directory.AdminDirectoryUserReadonlyScope},
		{&c.roles, scope(directory.AdminDirectoryRolemanagementScope, directory.AdminDirectoryRolemanagementReadonlyScope)},
	} {
		o, err := opts(d.scope)
		if err != nil {
			return nil, err
		}
		if *d.target, err = directory.NewService(ctx, o...); err != nil {
			return nil, err
		}
	}

	// The Groups Settings API has no read-only scope.
	o, err := opts(groupssettings.AppsGroupsSettingsScope)
	if err != nil {
		return nil, err
	}
	if c.settings, err = groupssettings.NewService(ctx, o...); err != nil {
		return nil, err
	}

	o, err = opts(scope(cloudidentity.CloudIdentityPoliciesScope, cloudidentity.CloudIdentityPoliciesReadonlyScope))
	if err != nil {
		return nil, err
	}
	if c.policies, err = cloudidentity.NewService(ctx, o...); err != nil {
		return nil, err
	}
	return c, nil
}

// APIError is an error response from Google.
type APIError struct {
	Code    int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("Google answered HTTP %d", e.Code)
	if e.Reason != "" {
		s += " (" + e.Reason + ")"
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Code == http.StatusForbidden {
		s += "\n\nCheck that the API is enabled in the Google Cloud project, that the credentials carry the scope this API needs, " +
			"and that the acting user (`subject`) has an administrator role covering it. User credentials also need `quota_project`."
	}
	return s
}

// ErrReadOnly is returned for a write through a read-only client.
var ErrReadOnly = errors.New("the provider is configured with `read_only = true`, so it changes nothing")

// IsNotFound reports whether Google answered that the object does not exist.
func IsNotFound(err error) bool { return hasCode(err, http.StatusNotFound) }

// IsConflict reports whether Google answered that the object already exists.
func IsConflict(err error) bool { return hasCode(err, http.StatusConflict) }

// IsInvalid reports whether Google refused the request as invalid.
func IsInvalid(err error) bool { return hasCode(err, http.StatusBadRequest) }

func hasCode(err error, code int) bool {
	var e *APIError
	return errors.As(err, &e) && e.Code == code
}

type callKind int

const (
	// read and idempotent calls are repeated after any transient error.
	read callKind = iota
	idempotent
	// A create is repeated only when Google refused it for exceeding a quota:
	// after a 5xx or a network error it may have taken effect.
	create
)

// do runs fn with retries, and turns its error into one worth reading.
func do[T any](ctx context.Context, c *Client, kind callKind, fn func() (T, error)) (T, error) {
	var zero T
	if kind != read && c.readOnly {
		return zero, ErrReadOnly
	}
	for attempt := 0; ; attempt++ {
		out, err := fn()
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		f := classify(err)
		if (!f.quota && (!f.transient || kind == create)) || attempt >= c.retries {
			return zero, f.err
		}
		delay := time.Duration(1<<attempt)*time.Second + rand.N(time.Second)
		if err := c.wait(ctx, min(max(delay, f.after), time.Minute)); err != nil {
			return zero, err
		}
	}
}

type failure struct {
	err       error         // worded for the user
	quota     bool          // refused for exceeding a quota, so it had no effect
	transient bool          // may pass by itself, and may have had an effect
	after     time.Duration // how long Google asks to wait
}

func classify(err error) failure {
	var token *oauth2.RetrieveError
	if errors.As(err, &token) {
		return failure{err: tokenError(token)}
	}
	var g *googleapi.Error
	if !errors.As(err, &g) {
		// A network error, or one from the credentials. Only the former may pass.
		// The URL in it holds IDs but no credentials.
		var network net.Error
		var op *net.OpError
		transient := errors.As(err, &op) || (errors.As(err, &network) && network.Timeout()) ||
			errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		return failure{err: fmt.Errorf("request to Google failed: %w", err), transient: transient}
	}
	e := &APIError{Code: g.Code, Message: strings.TrimSpace(g.Message)}
	if len(g.Errors) > 0 {
		e.Reason = g.Errors[0].Reason
	}
	f := failure{err: e}
	switch e.Code {
	case http.StatusTooManyRequests:
		f.quota = true
	case http.StatusForbidden:
		for _, item := range g.Errors {
			switch item.Reason {
			case "quotaExceeded", "rateLimitExceeded", "userRateLimitExceeded":
				f.quota = true
			}
		}
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		f.transient = true
	}
	if s, convErr := strconv.Atoi(g.Header.Get("Retry-After")); convErr == nil && s > 0 {
		f.after = time.Duration(s) * time.Second
	}
	return f
}

func tokenError(e *oauth2.RetrieveError) error {
	s := "Google refused to issue an access token"
	if e.ErrorCode != "" {
		s += " (" + e.ErrorCode + ")"
	}
	if e.ErrorDescription != "" {
		s += ": " + e.ErrorDescription
	}
	if e.ErrorCode == "unauthorized_client" || e.ErrorCode == "access_denied" {
		s += "\n\nWith domain-wide delegation, authorize the service account's client ID for the scope of this API in the " +
			"Admin console (Security > Access and data control > API controls > Domain-wide delegation). With `read_only = true` " +
			"the provider asks for the read-only scopes, which are authorized separately."
	}
	return errors.New(s)
}

// ErrNotSettled is returned by Settle when Google's answers still do not show
// a change that it accepted.
var ErrNotSettled = errors.New("the API accepted the change but does not return it yet")

// Settle waits until check succeeds `times` times in a row. The Directory API
// is eventually consistent: right after a write, consecutive reads can
// disagree, and the next plan would show a change nobody made.
func (c *Client) Settle(ctx context.Context, times int, check func() (bool, error)) error {
	inARow := 0
	for attempt := range 40 {
		ok, err := check()
		switch {
		case err != nil && !IsNotFound(err):
			return err
		case err == nil && ok:
			if inARow++; inARow >= times {
				return nil
			}
		default:
			inARow = 0
		}
		if err := c.wait(ctx, min(time.Duration(attempt+1)*500*time.Millisecond, 5*time.Second)); err != nil {
			return err
		}
	}
	return ErrNotSettled
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// pacer spaces requests at least interval apart.
type pacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	at := p.next
	if at.Before(now) {
		at = now
	}
	p.next = at.Add(p.interval)
	p.mu.Unlock()
	if !at.After(now) {
		return ctx.Err()
	}
	return sleep(ctx, at.Sub(now))
}
