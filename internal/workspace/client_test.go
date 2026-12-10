// SPDX-License-Identifier: MPL-2.0

package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	directory "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/cloudidentity/v1"
	"google.golang.org/api/googleapi"
)

// serveErrors answers with each status in turn, then with body.
func serveErrors(t *testing.T, cfg Config, body string, failures ...string) (*Client, *int) {
	t.Helper()
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls <= len(failures) {
			var code int
			var reason string
			_, _ = fmt.Sscanf(failures[calls-1], "%d %s", &code, &reason)
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"message":"no","errors":[{"reason":%q}]}}`, code, reason)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	c, err := NewForTesting(context.Background(), cfg, s.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, &calls
}

func TestRetries(t *testing.T) {
	ctx := context.Background()
	get := func(c *Client) error { _, err := c.GetGroup(ctx, "g"); return err }
	insert := func(c *Client) error { _, err := c.CreateGroup(ctx, &directory.Group{}); return err }
	for name, tc := range map[string]struct {
		call     func(*Client) error
		failures []string
		calls    int
		ok       bool
	}{
		"read after 503":                      {get, []string{"503 backendError", "500 x"}, 3, true},
		"read after a 403 quota error":        {get, []string{"403 quotaExceeded"}, 2, true},
		"read without permission":             {get, []string{"403 forbidden"}, 1, false},
		"create after a quota error":          {insert, []string{"429 rateLimitExceeded"}, 2, true},
		"create that may have taken effect":   {insert, []string{"503 backendError"}, 1, false},
		"read that keeps failing stops":       {get, strings.Split(strings.Repeat("503 x,", 20), ","), 7, false},
		"missing object is not worth a retry": {get, []string{"404 notFound"}, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			c, calls := serveErrors(t, Config{}, `{"id":"g"}`, tc.failures...)
			err := tc.call(c)
			if (err == nil) != tc.ok || *calls != tc.calls {
				t.Errorf("got %d calls and error %v, want %d calls, ok=%t", *calls, err, tc.calls, tc.ok)
			}
		})
	}
}

func TestReadOnly(t *testing.T) {
	c, calls := serveErrors(t, Config{ReadOnly: true}, `{"policies":[]}`)
	ctx := context.Background()
	_, e1 := c.CreatePolicy(ctx, &cloudidentity.Policy{})
	e2 := c.DeleteGroup(ctx, "g")
	_, e3 := c.UpdateOrgUnit(ctx, "id:1", &directory.OrgUnit{})
	for _, err := range []error{e1, e2, e3} {
		if !errors.Is(err, ErrReadOnly) {
			t.Errorf("got %v", err)
		}
	}
	if *calls != 0 {
		t.Errorf("%d requests were sent", *calls)
	}
}

func TestDeleteOfAMissingObject(t *testing.T) {
	c, _ := serveErrors(t, Config{}, `{}`, "404 notFound")
	if err := c.DeleteGroup(context.Background(), "g"); err != nil {
		t.Error(err)
	}
}

func TestCreatePolicyOutcomes(t *testing.T) {
	for body, want := range map[string]string{
		`{"done":true,"error":{"code":3,"message":"bad rule"}}`: "bad rule",
		`{"done":false,"name":"operations/1"}`:                  "did not return its name",
		`{"done":true,"response":{"name":"policies/1"}}`:        "",
	} {
		c, _ := serveErrors(t, Config{Customer: "C1"}, body)
		name, err := c.CreatePolicy(context.Background(), &cloudidentity.Policy{})
		if want == "" {
			if err != nil || name != "policies/1" {
				t.Errorf("got %q, %v", name, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func TestTokenErrorsAreExplained(t *testing.T) {
	f := classify(fmt.Errorf("wrapped: %w", &oauth2.RetrieveError{ErrorCode: "unauthorized_client"}))
	if f.quota || f.transient || !strings.Contains(f.err.Error(), "Domain-wide delegation") {
		t.Errorf("got %+v", f)
	}
}

func TestRetryAfter(t *testing.T) {
	f := classify(&googleapi.Error{Code: 429, Header: http.Header{"Retry-After": {"7"}}})
	if !f.quota || f.after != 7*time.Second {
		t.Errorf("got %+v", f)
	}
}

func TestPacer(t *testing.T) {
	p := pacer{interval: 30 * time.Millisecond}
	start := time.Now()
	for range 4 {
		if err := p.wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 90*time.Millisecond {
		t.Errorf("four requests took only %s", d)
	}
}

func TestSettle(t *testing.T) {
	c, _ := serveErrors(t, Config{}, `{}`)
	answers := []bool{true, false, true, true, true}
	n := 0
	err := c.Settle(context.Background(), 3, func() (bool, error) { n++; return answers[n-1], nil })
	if err != nil || n != 5 {
		t.Errorf("got %v after %d reads", err, n)
	}
	if err := c.Settle(context.Background(), 1, func() (bool, error) { return false, nil }); !errors.Is(err, ErrNotSettled) {
		t.Errorf("got %v", err)
	}
}
