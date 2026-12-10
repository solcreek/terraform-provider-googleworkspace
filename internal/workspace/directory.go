// SPDX-License-Identifier: MPL-2.0

package workspace

import (
	"context"
	"strconv"
	"strings"

	directory "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/groupssettings/v1"
)

type none = struct{}

// GetOrgUnit reads an organizational unit by ID (`id:...`) or by path.
func (c *Client) GetOrgUnit(ctx context.Context, idOrPath string) (*directory.OrgUnit, error) {
	if idOrPath == "/" {
		return c.rootOrgUnit(ctx)
	}
	return do(ctx, c, read, func() (*directory.OrgUnit, error) {
		return c.orgUnits.Orgunits.Get(c.customer, strings.TrimPrefix(idOrPath, "/")).Context(ctx).Do()
	})
}

// rootOrgUnit finds the root through a list: a get takes a path without its
// leading slash, which leaves nothing to name the root with.
func (c *Client) rootOrgUnit(ctx context.Context) (*directory.OrgUnit, error) {
	list, err := do(ctx, c, read, func() (*directory.OrgUnits, error) {
		return c.orgUnits.Orgunits.List(c.customer).Type("allIncludingParent").Context(ctx).Do()
	})
	if err != nil {
		return nil, err
	}
	for _, ou := range list.OrganizationUnits {
		if ou.OrgUnitPath == "/" {
			return ou, nil
		}
	}
	return nil, &APIError{Code: 404, Message: "the root organizational unit is not in the list Google returned"}
}

// CreateOrgUnit creates an organizational unit.
func (c *Client) CreateOrgUnit(ctx context.Context, ou *directory.OrgUnit) (*directory.OrgUnit, error) {
	return do(ctx, c, create, func() (*directory.OrgUnit, error) {
		return c.orgUnits.Orgunits.Insert(c.customer, ou).Context(ctx).Do()
	})
}

// UpdateOrgUnit changes the given fields of an organizational unit.
func (c *Client) UpdateOrgUnit(ctx context.Context, id string, ou *directory.OrgUnit) (*directory.OrgUnit, error) {
	return do(ctx, c, idempotent, func() (*directory.OrgUnit, error) {
		return c.orgUnits.Orgunits.Patch(c.customer, id, ou).Context(ctx).Do()
	})
}

// DeleteOrgUnit deletes an empty organizational unit.
func (c *Client) DeleteOrgUnit(ctx context.Context, id string) error {
	return ignoreNotFound(do(ctx, c, idempotent, func() (none, error) {
		return none{}, c.orgUnits.Orgunits.Delete(c.customer, id).Context(ctx).Do()
	}))
}

// GetGroup reads a group by ID or email address.
func (c *Client) GetGroup(ctx context.Context, key string) (*directory.Group, error) {
	return do(ctx, c, read, func() (*directory.Group, error) {
		return c.groups.Groups.Get(key).Context(ctx).Do()
	})
}

// CreateGroup creates a group.
func (c *Client) CreateGroup(ctx context.Context, g *directory.Group) (*directory.Group, error) {
	return do(ctx, c, create, func() (*directory.Group, error) {
		return c.groups.Groups.Insert(g).Context(ctx).Do()
	})
}

// UpdateGroup changes the given fields of a group.
func (c *Client) UpdateGroup(ctx context.Context, id string, g *directory.Group) (*directory.Group, error) {
	return do(ctx, c, idempotent, func() (*directory.Group, error) {
		return c.groups.Groups.Patch(id, g).Context(ctx).Do()
	})
}

// DeleteGroup deletes a group.
func (c *Client) DeleteGroup(ctx context.Context, id string) error {
	return ignoreNotFound(do(ctx, c, idempotent, func() (none, error) {
		return none{}, c.groups.Groups.Delete(id).Context(ctx).Do()
	}))
}

// GetMember reads a direct member of a group by ID or email address.
func (c *Client) GetMember(ctx context.Context, group, member string) (*directory.Member, error) {
	return do(ctx, c, read, func() (*directory.Member, error) {
		return c.groups.Members.Get(group, member).Context(ctx).Do()
	})
}

// CreateMember adds a member to a group.
func (c *Client) CreateMember(ctx context.Context, group string, m *directory.Member) (*directory.Member, error) {
	return do(ctx, c, create, func() (*directory.Member, error) {
		return c.groups.Members.Insert(group, m).Context(ctx).Do()
	})
}

// UpdateMember changes the given fields of a membership.
func (c *Client) UpdateMember(ctx context.Context, group, member string, m *directory.Member) (*directory.Member, error) {
	return do(ctx, c, idempotent, func() (*directory.Member, error) {
		return c.groups.Members.Patch(group, member, m).Context(ctx).Do()
	})
}

// DeleteMember removes a member from a group.
func (c *Client) DeleteMember(ctx context.Context, group, member string) error {
	return ignoreNotFound(do(ctx, c, idempotent, func() (none, error) {
		return none{}, c.groups.Members.Delete(group, member).Context(ctx).Do()
	}))
}

// GetGroupSettings reads the settings of the group with the given address.
func (c *Client) GetGroupSettings(ctx context.Context, email string) (*groupssettings.Groups, error) {
	return do(ctx, c, read, func() (*groupssettings.Groups, error) {
		return c.settings.Groups.Get(email).Context(ctx).Do()
	})
}

// UpdateGroupSettings changes the given settings of a group.
func (c *Client) UpdateGroupSettings(ctx context.Context, email string, s *groupssettings.Groups) (*groupssettings.Groups, error) {
	return do(ctx, c, idempotent, func() (*groupssettings.Groups, error) {
		return c.settings.Groups.Patch(email, s).Context(ctx).Do()
	})
}

// GetUser reads a user by ID or email address.
func (c *Client) GetUser(ctx context.Context, key string) (*directory.User, error) {
	return do(ctx, c, read, func() (*directory.User, error) {
		return c.users.Users.Get(key).Context(ctx).Do()
	})
}

// ListRoles lists the administrator roles, both Google's and custom ones.
func (c *Client) ListRoles(ctx context.Context) ([]*directory.Role, error) {
	return pages(func(token string) ([]*directory.Role, string, error) {
		page, err := do(ctx, c, read, func() (*directory.Roles, error) {
			call := c.roles.Roles.List(c.customer).MaxResults(100).Context(ctx)
			if token != "" {
				call.PageToken(token)
			}
			return call.Do()
		})
		if err != nil {
			return nil, "", err
		}
		return page.Items, page.NextPageToken, nil
	})
}

// ListRoleAssignments lists the direct assignments of a role.
func (c *Client) ListRoleAssignments(ctx context.Context, roleID int64) ([]*directory.RoleAssignment, error) {
	return pages(func(token string) ([]*directory.RoleAssignment, string, error) {
		page, err := do(ctx, c, read, func() (*directory.RoleAssignments, error) {
			call := c.roles.RoleAssignments.List(c.customer).RoleId(strconv.FormatInt(roleID, 10)).MaxResults(200).Context(ctx)
			if token != "" {
				call.PageToken(token)
			}
			return call.Do()
		})
		if err != nil {
			return nil, "", err
		}
		return page.Items, page.NextPageToken, nil
	})
}

// GetRoleAssignment reads a role assignment.
func (c *Client) GetRoleAssignment(ctx context.Context, id string) (*directory.RoleAssignment, error) {
	return do(ctx, c, read, func() (*directory.RoleAssignment, error) {
		return c.roles.RoleAssignments.Get(c.customer, id).Context(ctx).Do()
	})
}

// CreateRoleAssignment assigns a role.
func (c *Client) CreateRoleAssignment(ctx context.Context, a *directory.RoleAssignment) (*directory.RoleAssignment, error) {
	return do(ctx, c, create, func() (*directory.RoleAssignment, error) {
		return c.roles.RoleAssignments.Insert(c.customer, a).Context(ctx).Do()
	})
}

// DeleteRoleAssignment takes a role away.
func (c *Client) DeleteRoleAssignment(ctx context.Context, id string) error {
	return ignoreNotFound(do(ctx, c, idempotent, func() (none, error) {
		return none{}, c.roles.RoleAssignments.Delete(c.customer, id).Context(ctx).Do()
	}))
}

func ignoreNotFound(_ none, err error) error {
	if IsNotFound(err) {
		return nil
	}
	return err
}
