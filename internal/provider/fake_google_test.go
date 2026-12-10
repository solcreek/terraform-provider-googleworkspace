// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

type object = map[string]any

const (
	fakeCustomer = "C01abc234"
	fakeRootOU   = "id:00root"
)

// fakeGoogle is an in-memory version of the Google APIs the provider calls. It
// follows Google's reference documentation as read on 2026-12-10. A comment
// says where its behavior was observed on the live API instead, or is assumed
// because the documentation is silent.
type fakeGoogle struct {
	*httptest.Server
	t *testing.T

	mu          sync.Mutex
	next        int
	orgUnits    map[string]object
	groups      map[string]object
	members     map[string]map[string]object // by group ID, then member ID
	settings    map[string]object            // by address
	assignments map[string]object
	policies    map[string]object
	writes      []string // method and path of every write

	// lag makes the next reads of a new object answer 404, like the
	// eventually consistent Directory API.
	lag     int
	lagging map[string]int
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	f := &fakeGoogle{
		t:           t,
		orgUnits:    map[string]object{fakeRootOU: {"orgUnitId": fakeRootOU, "orgUnitPath": "/", "name": "Example", "description": ""}},
		groups:      map[string]object{},
		members:     map[string]map[string]object{},
		settings:    map[string]object{},
		assignments: map[string]object{},
		policies: map[string]object{"policies/system1": {
			"name": "policies/system1", "customer": "customers/" + fakeCustomer, "type": "SYSTEM",
			"policyQuery": object{"orgUnit": "orgUnits/00root", "query": "entity.org_units.exists(...)", "sortOrder": 0.5},
			"setting":     object{"type": "settings/gmail.auto_forwarding", "value": object{"enableAutoForwarding": true}},
		}},
		lagging: map[string]int{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGoogle) mutate(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeGoogle) id(prefix string) string {
	f.next++
	return fmt.Sprintf("%s%04d", prefix, f.next)
}

type fakeError struct {
	code    int
	reason  string
	message string
}

func notFound(what string) *fakeError {
	return &fakeError{404, "notFound", "Resource Not Found: " + what}
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body object
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				f.t.Errorf("%s %s: invalid body: %v", r.Method, r.URL.Path, err)
			}
		}
	}
	out, ferr := f.route(r, body)
	w.Header().Set("Content-Type", "application/json")
	if ferr != nil {
		w.WriteHeader(ferr.code)
		out = object{"error": object{"code": ferr.code, "message": ferr.message,
			"errors": []object{{"reason": ferr.reason, "message": ferr.message}}}}
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		f.t.Error(err)
	}
}

func (f *fakeGoogle) route(r *http.Request, body object) (object, *fakeError) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if rest, ok := strings.CutPrefix(p, "admin/directory/v1/customer/my_customer/"); ok {
		kind, key, _ := strings.Cut(rest, "/")
		switch kind {
		case "orgunits":
			return f.serveOrgUnits(r, key, body)
		case "roles":
			return f.serveRoles(r)
		case "roleassignments":
			return f.serveAssignments(r, key, body)
		}
	}
	if rest, ok := strings.CutPrefix(p, "admin/directory/v1/groups"); ok {
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) >= 2 && parts[1] == "members" {
			return f.serveMembers(r, parts[0], strings.Join(parts[2:], "/"), body)
		}
		return f.serveGroups(r, parts[0], body)
	}
	if key, ok := strings.CutPrefix(p, "admin/directory/v1/users/"); ok {
		if key == "ada@example.com" || key == "100000000000000000001" {
			return object{"id": "100000000000000000001", "primaryEmail": "ada@example.com", "name": object{"fullName": "Ada Example"},
				"orgUnitPath": "/", "isAdmin": true}, nil
		}
		return nil, notFound("userKey")
	}
	if key, ok := strings.CutPrefix(p, "groups/v1/groups/"); ok {
		return f.serveSettings(r, key, body)
	}
	if strings.HasPrefix(p, "v1/policies") {
		return f.servePolicies(r, strings.TrimPrefix(p, "v1/"), body)
	}
	f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
	return nil, &fakeError{400, "badRequest", "unexpected request"}
}

// hidden reports whether a new object is still missing from reads.
func (f *fakeGoogle) hidden(r *http.Request, id string) bool {
	if r.Method != http.MethodGet || f.lagging[id] == 0 {
		return false
	}
	f.lagging[id]--
	return true
}

func (f *fakeGoogle) serveOrgUnits(r *http.Request, key string, body object) (object, *fakeError) {
	path := func(ou object) string {
		parent := f.orgUnits[ou["parentOrgUnitId"].(string)]["orgUnitPath"].(string)
		return strings.TrimSuffix(parent, "/") + "/" + ou["name"].(string)
	}
	place := func(ou object) *fakeError {
		if ou["parentOrgUnitPath"] == "/" {
			ou["parentOrgUnitId"] = fakeRootOU
		}
		if f.orgUnits[ou["parentOrgUnitId"].(string)] == nil {
			return &fakeError{400, "invalid", "Invalid Parent Orgunit Id"}
		}
		ou["orgUnitPath"] = path(ou)
		for id, other := range f.orgUnits {
			if id != ou["orgUnitId"] && other["orgUnitPath"] == ou["orgUnitPath"] {
				return &fakeError{409, "duplicate", "Organization Unit already exists"}
			}
		}
		return nil
	}
	if key == "" {
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("type") != "allIncludingParent" {
				f.t.Error("listing organizational units without the root")
			}
			return object{"organizationUnits": slices.Collect(maps.Values(f.orgUnits))}, nil
		}
		if err := place(body); err != nil {
			return nil, err
		}
		id := f.id("id:03ou")
		body["orgUnitId"] = id
		f.orgUnits[id] = body
		f.lagging[id] = f.lag
		return body, nil
	}
	ou := f.orgUnits[key]
	if ou == nil {
		for _, other := range f.orgUnits {
			if other["orgUnitPath"] == "/"+key {
				ou = other
			}
		}
	}
	if ou == nil || f.hidden(r, key) {
		return nil, notFound("orgUnit")
	}
	switch r.Method {
	case http.MethodPatch:
		updated := maps.Clone(ou)
		maps.Copy(updated, body)
		if err := place(updated); err != nil {
			return nil, err
		}
		f.orgUnits[key] = updated
		return updated, nil
	case http.MethodDelete:
		for _, other := range f.orgUnits {
			if other["parentOrgUnitId"] == key {
				return nil, &fakeError{400, "invalid", "Organization unit has children"}
			}
		}
		delete(f.orgUnits, key)
		return object{}, nil
	}
	return ou, nil
}

func (f *fakeGoogle) findGroup(key string) object {
	if g := f.groups[key]; g != nil {
		return g
	}
	for _, g := range f.groups {
		if g["email"] == key {
			return g
		}
	}
	return nil
}

func (f *fakeGoogle) serveGroups(r *http.Request, key string, body object) (object, *fakeError) {
	if r.Method == http.MethodPost {
		if f.findGroup(body["email"].(string)) != nil {
			return nil, &fakeError{409, "duplicate", "Entity already exists."}
		}
		id := f.id("03grp")
		body["id"] = id
		f.groups[id] = body
		f.members[id] = map[string]object{}
		f.lagging[id] = f.lag
		f.settings[body["email"].(string)] = object{
			"email": body["email"], "whoCanJoin": "CAN_REQUEST_TO_JOIN", "whoCanPostMessage": "ANYONE_CAN_POST",
			"whoCanViewGroup": "ALL_MEMBERS_CAN_VIEW", "whoCanViewMembership": "ALL_MEMBERS_CAN_VIEW",
			"allowExternalMembers": "false", "isArchived": "false", "archiveOnly": "false", "customFooterText": "",
			"messageModerationLevel": "MODERATE_NONE", "spamModerationLevel": "MODERATE", "replyTo": "REPLY_TO_IGNORE",
		}
		return body, nil
	}
	g := f.findGroup(key)
	if g == nil || f.hidden(r, key) {
		return nil, notFound("groupKey")
	}
	id := g["id"].(string)
	switch r.Method {
	case http.MethodPatch:
		old := g["email"].(string)
		maps.Copy(g, body)
		if s := f.settings[old]; g["email"] != old {
			delete(f.settings, old)
			s["email"] = g["email"]
			f.settings[g["email"].(string)] = s
		}
	case http.MethodDelete:
		delete(f.groups, id)
		delete(f.members, id)
		delete(f.settings, g["email"].(string))
		return object{}, nil
	}
	return g, nil
}

func (f *fakeGoogle) serveMembers(r *http.Request, group, key string, body object) (object, *fakeError) {
	g := f.findGroup(group)
	if g == nil {
		return nil, notFound("groupKey")
	}
	members := f.members[g["id"].(string)]
	var m object
	for id, other := range members {
		if id == key || other["email"] == key || (body != nil && other["email"] == body["email"]) {
			m = other
		}
	}
	if r.Method == http.MethodPost {
		kind := "USER"
		if m != nil {
			return nil, &fakeError{409, "duplicate", "Member already exists."}
		}
		if f.findGroup(body["email"].(string)) != nil {
			if body["role"] != "MEMBER" { // observed 2026-12-10
				return nil, &fakeError{400, "invalid", "Invalid Input: memberKey"}
			}
			kind = "GROUP"
		}
		if body["email"] == "alias@example.com" { // assumed: an alias is answered with the primary address
			body["email"] = "ada@example.com"
		}
		id := f.id("10000")
		body["id"], body["type"] = id, kind
		members[id] = body
		return body, nil
	}
	if m == nil {
		return nil, notFound("memberKey")
	}
	switch r.Method {
	case http.MethodPatch:
		maps.Copy(m, body)
	case http.MethodDelete:
		delete(members, m["id"].(string))
		return object{}, nil
	}
	return m, nil
}

func (f *fakeGoogle) serveSettings(r *http.Request, email string, body object) (object, *fakeError) {
	s := f.settings[email]
	if s == nil {
		return nil, notFound("groupUniqueId")
	}
	if r.Method == http.MethodPatch {
		maps.Copy(s, body)
		if body["archiveOnly"] == "true" { // documented side effect
			s["whoCanPostMessage"] = "NONE_CAN_POST"
		}
	}
	return s, nil
}

func (f *fakeGoogle) serveRoles(r *http.Request) (object, *fakeError) {
	if r.URL.Query().Get("pageToken") == "" {
		return object{"nextPageToken": "2", "items": []object{
			{"roleId": "2", "roleName": "_SEED_ADMIN_ROLE", "isSystemRole": true, "isSuperAdminRole": true}}}, nil
	}
	return object{"items": []object{{"roleId": "1", "roleName": "_GROUPS_ADMIN_ROLE", "isSystemRole": true}}}, nil
}

func (f *fakeGoogle) serveAssignments(r *http.Request, key string, body object) (object, *fakeError) {
	if key == "" {
		if r.Method == http.MethodGet {
			items := []object{}
			for _, a := range f.assignments {
				if a["roleId"] == r.URL.Query().Get("roleId") {
					items = append(items, a)
				}
			}
			return object{"items": items}, nil
		}
		if strings.HasPrefix(fmt.Sprint(body["orgUnitId"]), "id:") {
			return nil, &fakeError{400, "invalid", "Invalid orgUnitId"}
		}
		id := f.id("77")
		body["roleAssignmentId"], body["assigneeType"] = id, "user"
		f.assignments[id] = body
		return body, nil
	}
	a := f.assignments[key]
	if a == nil {
		return nil, notFound("roleAssignment")
	}
	if r.Method == http.MethodDelete {
		delete(f.assignments, key)
		return object{}, nil
	}
	return a, nil
}

func (f *fakeGoogle) servePolicies(r *http.Request, name string, body object) (object, *fakeError) {
	done := func(p object) (object, *fakeError) { return object{"done": true, "response": p}, nil }
	if name == "policies" {
		if r.Method == http.MethodGet {
			filter := r.URL.Query().Get("filter")
			names := slices.Sorted(maps.Keys(f.policies))
			items := []object{}
			for _, n := range names {
				t := f.policies[n]["setting"].(object)["type"].(string)
				if filter == "" || strings.Contains(filter, t) {
					items = append(items, f.policies[n])
				}
			}
			return object{"policies": items}, nil
		}
		if body["customer"] != "customers/"+fakeCustomer {
			return nil, &fakeError{400, "invalid", fmt.Sprintf("invalid customer %v", body["customer"])}
		}
		if !strings.HasPrefix(body["policyQuery"].(object)["orgUnit"].(string), "orgUnits/0") {
			return nil, &fakeError{400, "invalid", "invalid org unit"}
		}
		name = f.id("policies/ak")
		// Observed 2026-12-10: a second policy for the same setting and target
		// overwrites the first, and gets its name.
		for n, other := range f.policies {
			a, b := other["policyQuery"].(object), body["policyQuery"].(object)
			t := body["setting"].(object)["type"]
			if other["type"] == "ADMIN" && other["setting"].(object)["type"] == t && !repeatable(t.(string)) &&
				a["orgUnit"] == b["orgUnit"] && a["group"] == b["group"] {
				name = n
			}
		}
		body["name"], body["type"] = name, "ADMIN"
		body["setting"].(object)["value"].(object)["createTime"] = "2026-12-10T00:00:00Z" // observed on rules, 2026-12-10: server fields sit next to ours
		f.policies[name] = body
		return done(body)
	}
	p := f.policies[name]
	if p == nil {
		// Observed 2026-12-10: not a 404.
		return nil, &fakeError{403, "", "Error(7001): Permission denied on policy (or it might not exist)."}
	}
	switch r.Method {
	case http.MethodPatch:
		value := body["setting"].(object)["value"].(object)
		current := p["setting"].(object)["value"].(object)
		value["createTime"] = current["createTime"]
		p["setting"].(object)["value"] = value
		return done(p)
	case http.MethodDelete:
		delete(f.policies, name)
		return done(object{})
	}
	return p, nil
}
