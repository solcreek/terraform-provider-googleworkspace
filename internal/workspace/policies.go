// SPDX-License-Identifier: MPL-2.0

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/api/cloudidentity/v1"
)

// GetPolicy reads a policy by its resource name, `policies/...`.
func (c *Client) GetPolicy(ctx context.Context, name string) (*cloudidentity.Policy, error) {
	return do(ctx, c, read, func() (*cloudidentity.Policy, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Get(name).Context(ctx).Do()
	})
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

// CreatePolicy creates a policy and returns its resource name.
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

// UpdatePolicy replaces the setting of a policy.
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
func (c *Client) DeletePolicy(ctx context.Context, name string) error {
	op, err := do(ctx, c, idempotent, func() (*cloudidentity.Operation, error) {
		if err := c.policyPace.wait(ctx); err != nil {
			return nil, err
		}
		return c.policies.Policies.Delete(name).Context(ctx).Do()
	})
	if IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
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
