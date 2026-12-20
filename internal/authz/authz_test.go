// SPDX-License-Identifier: Apache-2.0

package authz

import (
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func role(name string) model.Role {
	return model.Role{Name: name, IsSystem: true, Permissions: SystemPermissions(name)}
}

func TestDefaultRoleMatrix(t *testing.T) {
	owner := role(model.RoleOwner)
	admin := role(model.RoleAdmin)
	member := role(model.RoleMember)
	viewer := role(model.RoleViewer)

	for _, perm := range All() {
		if !Has(owner, perm) {
			t.Fatalf("owner missing %s", perm)
		}
	}
	cases := []struct {
		role model.Role
		perm string
		want bool
	}{
		{admin, CredentialCreateShared, true},
		{admin, MemberInvite, false},
		{admin, RoleManage, false},
		{admin, SpaceDelete, false},
		{member, CredentialCreatePrivate, true},
		{member, CredentialTestOwn, true},
		{member, CredentialCreateShared, false},
		{member, TargetDelete, false},
		{member, MemberInvite, false},
		{viewer, ProjectRead, true},
		{viewer, CredentialRead, true},
		{viewer, ProjectCreate, false},
		{viewer, CredentialTestOwn, false},
		{viewer, AuditRead, true},
	}
	for _, tc := range cases {
		if got := Has(tc.role, tc.perm); got != tc.want {
			t.Fatalf("%s Has(%s)=%v want %v", tc.role.Name, tc.perm, got, tc.want)
		}
	}
}

func TestCanGrantBlocksEscalation(t *testing.T) {
	owner := role(model.RoleOwner)
	admin := role(model.RoleAdmin)
	for _, perm := range []string{RoleManage, SpaceTransfer, SpaceDelete} {
		if _, ok := CanGrant(owner, []string{perm}); ok {
			t.Fatalf("custom role must not grant %s", perm)
		}
	}
	if _, ok := CanGrant(admin, []string{CredentialCreateShared}); !ok {
		t.Fatal("admin should grant credential.create_shared")
	}
	if denied, ok := CanGrant(admin, []string{ProjectRead, MemberInvite}); ok || denied != MemberInvite {
		t.Fatalf("admin escalation not blocked: denied=%s ok=%v", denied, ok)
	}
}

func TestNormalizeDropsUnknownPermissions(t *testing.T) {
	got := Normalize([]string{"project.read", "project.read", "root.everything", ""})
	if len(got) != 1 || got[0] != ProjectRead {
		t.Fatalf("normalize=%v", got)
	}
}
