// SPDX-License-Identifier: MPL-2.0

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/api/cloudidentity/v1"
)

// GetPolicy reads a policy by its resource name, `policies/...`. Its setting
// type, when known, tells a deleted policy from one that may not be read: see
// missingPolicy.
func (c *Client) GetPolicy(ctx context.Context, name, settingType string) (*cloudidentity.Policy, error) {
	p, err := do(ctx, c, read, func() (*cloudidentity.Policy, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Get(name).Context(ctx).Do()
	})
	if err != nil {
		return nil, c.missingPolicy(ctx, name, settingType, err)
	}
	return p, nil
}

// missingPolicy turns the error for a policy that does not exist into a 404.
// Google answers 403, "Permission denied on policy (or it might not exist)"
// (observed 2026-12-10). Being able to list the policies of its type, without
// finding it among them, settles which of the two it is.
func (c *Client) missingPolicy(ctx context.Context, name, settingType string, err error) error {
	if !hasCode(err, http.StatusForbidden) || settingType == "" {
		return err
	}
	policies, listErr := c.policiesOfType(ctx, settingType)
	if listErr != nil {
		return err
	}
	for _, p := range policies {
		if p.Name == name {
			return err
		}
	}
	return &APIError{Code: http.StatusNotFound, Message: name + " does not exist"}
}

func (c *Client) policiesOfType(ctx context.Context, settingType string) ([]*cloudidentity.Policy, error) {
	// The dots in the type match any character, hence the comparison below.
	policies, err := c.ListPolicies(ctx, fmt.Sprintf("setting.type.matches('^%s$')", settingType))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(policies, func(p *cloudidentity.Policy) bool {
		return p.Setting == nil || p.Setting.Type != settingType
	}), nil
}

// FindPolicy returns the administrator's policy for the same setting and target
// as p, or nil. There can be only one, except for rules and detectors.
func (c *Client) FindPolicy(ctx context.Context, p *cloudidentity.Policy) (*cloudidentity.Policy, error) {
	policies, err := c.policiesOfType(ctx, p.Setting.Type)
	if err != nil {
		return nil, err
	}
	for _, other := range policies {
		if q := other.PolicyQuery; other.Type == "ADMIN" && q != nil &&
			q.OrgUnit == p.PolicyQuery.OrgUnit && q.Group == p.PolicyQuery.Group {
			return other, nil
		}
	}
	return nil, nil
}

// ListPolicies lists the policies that match a CEL filter. An empty filter
// matches every policy of the customer.
func (c *Client) ListPolicies(ctx context.Context, filter string) ([]*cloudidentity.Policy, error) {
	if c.customer != MyCustomer {
		customer := fmt.Sprintf("customer == %q", "customers/"+c.customer)
		if filter == "" {
			filter = customer
		} else {
			filter = customer + " && (" + filter + ")"
		}
	}
	return pages(func(token string) ([]*cloudidentity.Policy, string, error) {
		page, err := c.policyPage(ctx, filter, token, 100)
		if err != nil {
			return nil, "", err
		}
		return page.Policies, page.NextPageToken, nil
	})
}

func (c *Client) policyPage(ctx context.Context, filter, token string, size int64) (*cloudidentity.ListPoliciesResponse, error) {
	return do(ctx, c, read, func() (*cloudidentity.ListPoliciesResponse, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		call := c.policies.Policies.List().PageSize(size).Context(ctx)
		if filter != "" {
			call.Filter(filter)
		}
		if token != "" {
			call.PageToken(token)
		}
		return call.Do()
	})
}

// policyCustomer returns `customers/C...`. A new policy has to name the real
// customer ID, which every policy in a list carries, so finding it out needs
// no scope beyond the one for policies.
func (c *Client) policyCustomer(ctx context.Context) (string, error) {
	if c.customer != MyCustomer {
		return "customers/" + c.customer, nil
	}
	c.customerMu.Lock()
	defer c.customerMu.Unlock()
	if c.customerID != "" {
		return c.customerID, nil
	}
	page, err := c.policyPage(ctx, "", "", 1)
	if err != nil {
		return "", fmt.Errorf("finding out the customer ID: %w", err)
	}
	if len(page.Policies) == 0 || !strings.HasPrefix(page.Policies[0].Customer, "customers/C") {
		return "", errors.New("cannot find out the customer ID; set `customer_id` in the provider configuration " +
			"(Admin console > Account > Account settings)")
	}
	c.customerID = page.Policies[0].Customer
	return c.customerID, nil
}

// CreatePolicy creates a policy and returns its resource name. For a setting
// that already has a policy on the same target, Google overwrites that one and
// returns its name (observed 2026-12-10): call FindPolicy first.
func (c *Client) CreatePolicy(ctx context.Context, p *cloudidentity.Policy) (string, error) {
	if c.readOnly {
		return "", ErrReadOnly
	}
	customer, err := c.policyCustomer(ctx)
	if err != nil {
		return "", err
	}
	p.Customer = customer
	op, err := do(ctx, c, create, func() (*cloudidentity.Operation, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Create(p).Context(ctx).Do()
	})
	if err != nil {
		return "", err
	}
	if err := operationError(op); err != nil {
		return "", err
	}
	var created cloudidentity.Policy
	if len(op.Response) > 0 {
		if err := json.Unmarshal(op.Response, &created); err != nil {
			return "", fmt.Errorf("unexpected response to the creation of a policy: %w", err)
		}
	}
	if created.Name == "" {
		// The v1 API has no method to poll the operation with.
		return "", errors.New("the API accepted the policy but did not return its name. Look it up with the " +
			"`googleworkspace_policies` data source and import it; applying again would create a second one")
	}
	return created.Name, nil
}

// UpdatePolicy replaces the whole value of a policy: fields left out of it are
// gone afterwards (observed 2026-12-10).
func (c *Client) UpdatePolicy(ctx context.Context, name string, p *cloudidentity.Policy) error {
	op, err := do(ctx, c, idempotent, func() (*cloudidentity.Operation, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Patch(name, p).Context(ctx).Do()
	})
	if err != nil {
		return err
	}
	return operationError(op)
}

// DeletePolicy deletes a policy.
func (c *Client) DeletePolicy(ctx context.Context, name, settingType string) error {
	op, err := do(ctx, c, idempotent, func() (*cloudidentity.Operation, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Delete(name).Context(ctx).Do()
	})
	if err != nil {
		return ignoreNotFound(none{}, c.missingPolicy(ctx, name, settingType, err))
	}
	return operationError(op)
}

func operationError(op *cloudidentity.Operation) error {
	if op == nil || op.Error == nil {
		return nil
	}
	return fmt.Errorf("the API rejected the policy (status %d): %s", op.Error.Code, op.Error.Message)
}

// pages collects every page of a list.
func pages[T any](next func(token string) ([]T, string, error)) ([]T, error) {
	var out []T
	seen := map[string]bool{}
	for token := ""; ; {
		items, following, err := next(token)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if following == "" {
			return out, nil
		}
		if seen[following] {
			return nil, errors.New("the API returned the same page token twice")
		}
		seen[following] = true
		token = following
	}
}
